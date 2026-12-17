package identity

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"

	"github.com/inorbithr/ahto/src/forge"
)

// The sealed store of the provider sign-in (atlas/rfc/0059, D12): the providers' tokens, kept
// on the authority's own disk, and the subject key that keys the hash a link carries. One file,
// AES-256-GCM under a key HKDF-SHA-256 derives from the seed of the node's delegated key; the
// file is mode 0600 and written by rename, so a stop in the middle leaves the old one.
//
// The subject key is random, not derived: a derived key would change when the delegated key
// does, no hash in the log would match, and one account would link to a second person. It is
// versioned, so a deliberate rotation can tell old hashes from new, and it is re-sealed, never
// remade, when the seed changes (Reseal).

const (
	sealLabel   = "ahto/sso/seal/v1"
	sealMagic   = "ahto-sso-seal-v1\n"
	sealFile    = "sso.sealed"
	subjectTag  = "ahto/sso/subject/v1\n"
	subjectVer  = 1
	subjectSize = 32
)

// errSecretMissing is a store that cannot give the subject key while the log holds links: a
// sign-in then would make a second person of an account that has one.
var errSecretMissing = errors.New("the subject key is missing while the log holds links")

// storeData is what the sealed file holds.
type storeData struct {
	// Subject is the HMAC key by version, base64 in JSON.
	Subject map[int][]byte `json:"subject,omitempty"`
	// Tokens is the providers' tokens by person and provider.
	Tokens map[string]tokenRow `json:"tokens,omitempty"`
}

// tokenRow is one person's token at one provider, as Check needs it later.
type tokenRow struct {
	Token string `json:"token"`
	Label string `json:"label,omitempty"`
	At    int64  `json:"at"`
}

// sealedStore is the file and what is in it.
type sealedStore struct {
	mu   sync.Mutex
	root *os.Root
	key  [32]byte
	data storeData
}

// openSealed opens the store in root under the key the seed derives. A file that does not
// open (another seed, a damaged file) is an error: nothing is dropped and nothing is made over it.
func openSealed(root *os.Root, seed []byte) (*sealedStore, error) {
	k, err := sealKey(seed)
	if err != nil {
		return nil, err
	}
	st := &sealedStore{root: root, key: k}
	b, err := root.ReadFile(sealFile)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return st, nil
	case err != nil:
		return nil, err
	}
	plain, err := unseal(k, b)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(plain, &st.data); err != nil {
		return nil, errors.New("the sealed store does not parse")
	}
	return st, nil
}

// sealKey is the sealing key of seed: HKDF-SHA-256 under the label of D12.
func sealKey(seed []byte) ([32]byte, error) {
	if len(seed) < 32 {
		return [32]byte{}, errors.New("no seed to seal the provider store under")
	}
	b, err := hkdf.Key(sha256.New, seed, nil, sealLabel, 32)
	if err != nil {
		return [32]byte{}, err
	}
	return [32]byte(b), nil
}

func gcm(key [32]byte) cipher.AEAD {
	c, _ := aes.NewCipher(key[:]) // a 32-byte key never fails
	a, _ := cipher.NewGCM(c)
	return a
}

func seal(key [32]byte, plain []byte) []byte {
	a := gcm(key)
	nonce := make([]byte, a.NonceSize())
	_, _ = rand.Read(nonce)
	out := append([]byte(sealMagic), nonce...)
	return a.Seal(out, nonce, plain, []byte(sealMagic))
}

func unseal(key [32]byte, b []byte) ([]byte, error) {
	a := gcm(key)
	if !bytes.HasPrefix(b, []byte(sealMagic)) || len(b) < len(sealMagic)+a.NonceSize() {
		return nil, errors.New("the sealed store is not one")
	}
	b = b[len(sealMagic):]
	plain, err := a.Open(nil, b[:a.NonceSize()], b[a.NonceSize():], []byte(sealMagic))
	if err != nil {
		return nil, errors.New("the sealed store does not open under this node's key")
	}
	return plain, nil
}

// save writes the store through a temporary file and a rename. The caller holds mu.
func (st *sealedStore) save() error {
	plain, err := json.Marshal(st.data)
	if err != nil {
		return err
	}
	return st.write(st.key, plain)
}

func (st *sealedStore) write(key [32]byte, plain []byte) error {
	const tmp = sealFile + ".tmp"
	f, err := st.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, bytes.NewReader(seal(key, plain)))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = st.root.Remove(tmp)
		return err
	}
	return st.root.Rename(tmp, sealFile)
}

// subjectKey is the current version of the subject key. With create false a missing key is
// errSecretMissing; with true one is made and kept (only while the log holds no link).
func (st *sealedStore) subjectKey(create bool) (byte, []byte, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if k := st.data.Subject[subjectVer]; len(k) == subjectSize {
		return subjectVer, k, nil
	}
	if !create {
		return 0, nil, errSecretMissing
	}
	k := make([]byte, subjectSize)
	_, _ = rand.Read(k)
	if st.data.Subject == nil {
		st.data.Subject = map[int][]byte{}
	}
	st.data.Subject[subjectVer] = k
	if err := st.save(); err != nil {
		delete(st.data.Subject, subjectVer)
		return 0, nil, err
	}
	return subjectVer, k, nil
}

// subjectHash is the 33 bytes a KindLink carries: the key version, then HMAC-SHA-256 of the
// network, the provider and the provider's own subject under that version's key. The raw
// subject is never written anywhere.
func subjectHash(version byte, key []byte, network, provider, subject string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(subjectTag))
	m.Write([]byte(network))
	m.Write([]byte("\n" + provider + "\n" + subject))
	return m.Sum([]byte{version})
}

func tokenKey(person, provider string) string { return person + "\x00" + provider }

// putToken keeps the provider's token of a person, for the hourly check.
func (st *sealedStore) putToken(person, provider string, tok forge.Secret, label string, at int64) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.data.Tokens == nil {
		st.data.Tokens = map[string]tokenRow{}
	}
	st.data.Tokens[tokenKey(person, provider)] = tokenRow{Token: tok.Reveal(), Label: label, At: at}
	return st.save()
}

// token is the kept token of a person at a provider.
func (st *sealedStore) token(person, provider string) (forge.Secret, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	r, ok := st.data.Tokens[tokenKey(person, provider)]
	return forge.Secret(r.Token), ok
}

// dropToken forgets the token of a person at a provider.
func (st *sealedStore) dropToken(person, provider string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, ok := st.data.Tokens[tokenKey(person, provider)]; !ok {
		return nil
	}
	delete(st.data.Tokens, tokenKey(person, provider))
	return st.save()
}

// reseal writes the store again under the key a new seed derives and reads it back before it
// answers; the subject keys go over unchanged, so every hash in the log still matches. The old
// seed is dropped by the caller only after this returned nil.
func (st *sealedStore) reseal(seed []byte) error {
	k, err := sealKey(seed)
	if err != nil {
		return err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	plain, err := json.Marshal(st.data)
	if err != nil {
		return err
	}
	if err := st.write(k, plain); err != nil {
		return err
	}
	back, err := st.root.ReadFile(sealFile)
	if err != nil {
		return err
	}
	if got, err := unseal(k, back); err != nil || !bytes.Equal(got, plain) {
		return errors.New("the resealed store did not read back")
	}
	st.key = k
	return nil
}
