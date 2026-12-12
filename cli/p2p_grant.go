package cli

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/invite"
	ucli "github.com/urfave/cli/v3"
)

// Grants (atlas/rfc/0008, "Built: the psk wrapped to the joiner's node"). A network with a
// pre-shared key cannot send the key over its own connections, because a node needs the key
// before its first byte. So the key travels by hand, as the invite does, but sealed to one
// node: `join` makes an X25519 key beside the node key and prints its public half, and
// `admit <peer id> --grant <that key>` prints a grant, the psk sealed to it by X25519 ECDH,
// HKDF and AES-GCM and signed by the CA. `join --grant` checks the CA's signature, that the
// grant names this node, and opens it. A grant opens on that node only.

const (
	grantVersion = 2
	// grantDomain separates the CA's signature over a grant from its other signatures.
	grantDomain = "ahto/p2p-grant/v2\n"
	// grantSealDomain separates the key that seals a psk from every other use of a shared secret.
	grantSealDomain = "ahto/p2p-grant-psk/v2\n"
	pskLen          = 32
)

// pskGrant is what `ahto p2p admit --grant` prints, base64url JSON.
type pskGrant struct {
	V       int    `json:"v"`
	Network string `json:"network"`
	Peer    string `json:"peer"`    // the node the psk is sealed to
	Index   uint64 `json:"index"`   // the index of the admit entry this grant follows
	Hash    string `json:"hash"`    // the hash of that entry
	Expires int64  `json:"expires"` // unix seconds; the grant opens before this time only
	Eph     []byte `json:"eph"`     // the admin's one-time X25519 public key
	Sealed  []byte `json:"sealed"`  // nonce then ciphertext of the psk
	Sig     []byte `json:"sig,omitempty"`
}

// grantBinding is what ties a grant to one admit entry and one deadline.
type grantBinding struct {
	Index   uint64
	Hash    string
	Expires time.Time
}

func (b grantBinding) text() string {
	return fmt.Sprintf("%d\n%s\n%d", b.Index, b.Hash, b.Expires.Unix())
}

// signed is the text the CA signs: the domain, then the grant without its signature.
func (g pskGrant) signed() ([]byte, error) {
	g.Sig = nil
	b, err := json.Marshal(g)
	if err != nil {
		return nil, err
	}
	return append([]byte(grantDomain), b...), nil
}

// grantAAD is what the AES-GCM tag covers beside the ciphertext: the network, the peer and the
// admit entry and deadline, so a changed index, hash or expiry stops the seal opening.
func grantAAD(network, peerID string, b grantBinding) []byte {
	return []byte(network + "\n" + peerID + "\n" + b.text())
}

// gcmSeal seals plain under key k (nonce, then ciphertext). The one AES-GCM path a psk is sealed with.
func gcmSeal(k, aad, plain []byte) ([]byte, error) {
	blk, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	_, _ = rand.Read(nonce) // crypto/rand.Read never fails
	return gcm.Seal(nonce, nonce, plain, aad), nil
}

// gcmOpen opens what gcmSeal made.
func gcmOpen(k, aad, sealed []byte) ([]byte, error) {
	blk, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil || len(sealed) < gcm.NonceSize() {
		return nil, errors.New("short")
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], aad)
}

// grantSealKey derives the sealing key from the ECDH secret. The two public keys are the salt and
// the network and peer the info, so a grant cannot be moved to another network or node.
func grantSealKey(shared, eph, nodePub []byte, network, peerID string, b grantBinding) ([]byte, error) {
	return hkdf.Key(sha256.New, shared, append(append([]byte{}, eph...), nodePub...), grantSealDomain+network+"\n"+peerID+"\n"+b.text(), 32)
}

// makeGrant seals psk to the node peerID, whose X25519 public key is nodePub, for the admit entry
// and deadline in b, and signs the grant with the CA key.
func makeGrant(ca crypto.PrivKey, network string, peerID peer.ID, nodePub, psk []byte, b grantBinding) (string, error) {
	pub, err := ecdh.X25519().NewPublicKey(nodePub)
	if err != nil {
		return "", fmt.Errorf("p2p: the grant key is not an X25519 public key: %w", err)
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	shared, err := eph.ECDH(pub)
	if err != nil {
		return "", err
	}
	k, err := grantSealKey(shared, eph.PublicKey().Bytes(), nodePub, network, peerID.String(), b)
	if err != nil {
		return "", err
	}
	sealed, err := gcmSeal(k, grantAAD(network, peerID.String(), b), psk)
	if err != nil {
		return "", err
	}
	g := pskGrant{V: grantVersion, Network: network, Peer: peerID.String(), Index: b.Index, Hash: b.Hash, Expires: b.Expires.Unix(), Eph: eph.PublicKey().Bytes(), Sealed: sealed}
	msg, err := g.signed()
	if err != nil {
		return "", err
	}
	if g.Sig, err = ca.Sign(msg); err != nil {
		return "", err
	}
	out, err := json.Marshal(g)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(out), nil
}

// decodeGrant reads a grant without trusting it: openGrant checks it.
func decodeGrant(text string) (pskGrant, error) {
	var g pskGrant
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(text))
	if err == nil {
		err = json.Unmarshal(b, &g)
	}
	if err != nil {
		return g, fmt.Errorf("p2p: the grant does not read: %w", err)
	}
	if g.V != grantVersion {
		return g, fmt.Errorf("p2p: grant version %d; this ahto reads %d", g.V, grantVersion)
	}
	return g, nil
}

// openGrant checks a grant and opens it: the CA's signature (ca is the network's CA from this
// node's settings, never the grant's), the network, that it names this node, and the seal under
// this node's X25519 key. A grant sealed to another node gives the same error as a changed one.
func openGrant(g pskGrant, ca ed25519.PublicKey, network string, self peer.ID, x *ecdh.PrivateKey, now time.Time) ([]byte, error) {
	msg, err := g.signed()
	if err != nil {
		return nil, err
	}
	if !ed25519.Verify(ca, msg, g.Sig) {
		return nil, errors.New("p2p: the grant's signature does not verify; it was not made by this network's CA, or it changed; ask the admin for a new one")
	}
	if g.Network != network {
		return nil, fmt.Errorf("p2p: the grant is for network %s, not %s", g.Network, network)
	}
	if g.Peer != self.String() {
		return nil, fmt.Errorf("p2p: the grant is sealed to peer %s, and this node is %s; it opens on that node only", g.Peer, self)
	}
	if !now.Before(time.Unix(g.Expires, 0)) {
		return nil, fmt.Errorf("p2p: the grant expired at %s; ask the admin for a new one (admit the peer again with --grant)", time.Unix(g.Expires, 0).UTC().Format(time.RFC3339))
	}
	b := grantBinding{Index: g.Index, Hash: g.Hash, Expires: time.Unix(g.Expires, 0)}
	errBad := errors.New("p2p: the grant does not open with this node's grant key; the admin must seal it to the key `ahto p2p join` printed on this node")
	eph, err := ecdh.X25519().NewPublicKey(g.Eph)
	if err != nil {
		return nil, errBad
	}
	shared, err := x.ECDH(eph)
	if err != nil {
		return nil, errBad
	}
	k, err := grantSealKey(shared, g.Eph, x.PublicKey().Bytes(), g.Network, g.Peer, b)
	if err != nil {
		return nil, errBad
	}
	psk, err := gcmOpen(k, grantAAD(g.Network, g.Peer, b), g.Sealed)
	if err != nil || len(psk) != pskLen {
		return nil, errBad
	}
	return psk, nil
}

// grantKeyPath is where a node keeps its X25519 grant key: beside its node key.
func grantKeyPath(s p2p.Settings, n p2p.Network) string { return s.KeyPath(n) + ".x25519" }

// loadGrantKey reads the node's X25519 key, or with create makes it (mode 0600, never replaced).
func loadGrantKey(path string, create bool) (*ecdh.PrivateKey, error) {
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if fi, err := os.Stat(path); err != nil {
			return nil, err
		} else if fi.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("p2p: key %s can be read by others (%v); chmod 600 it", path, fi.Mode().Perm())
		}
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(b)))
		if err != nil {
			return nil, fmt.Errorf("p2p: grant key %s: %w", path, err)
		}
		return ecdh.X25519().NewPrivateKey(raw)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	case !create:
		return nil, fmt.Errorf("p2p: no grant key at %s; this node joined before grants, or the key was removed", path)
	}
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err := f.WriteString(base64.RawURLEncoding.EncodeToString(k.Bytes()) + "\n"); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return k, f.Close()
}

// checkGrantLog checks a grant against the node's own copy of the membership log. A log that has
// not yet reached the grant's admit entry (a node that has only the genesis) cannot say, and the
// check passes; a log that has must hold that admit entry, with that hash, for this peer, and the
// peer must be a live member, not revoked or expired since.
func checkGrantLog(g pskGrant, l *p2p.Log, now time.Time) error {
	if l == nil || l.Len() <= g.Index {
		return nil
	}
	es := l.Since(g.Index)
	e := es[0]
	hash := ""
	if len(es) > 1 {
		hash = es[1].Prev
	} else {
		_, hash = l.Head()
	}
	if e.Action != p2p.ActAdmit || e.Peer != g.Peer || hash != g.Hash {
		return fmt.Errorf("p2p: the grant follows entry %d, and this node's membership log does not hold that admit for %s; ask the admin for a new grant", g.Index, g.Peer)
	}
	id, err := peer.Decode(g.Peer)
	if err != nil {
		return err
	}
	if m, ok := l.Member(id); !ok || !m.Live(now) {
		return fmt.Errorf("p2p: %s is revoked or expired in this node's membership log; the grant is refused", g.Peer)
	}
	return nil
}

// grantTTL is how long a grant opens: the invite's by default, and no longer.
func grantTTL(cmd *ucli.Command) (time.Duration, error) {
	ttl := cmd.Duration("grant-ttl")
	if ttl <= 0 || ttl > invite.MaxTTL {
		return 0, fmt.Errorf("p2p: --grant-ttl %s: give more than 0 and at most %s", ttl, invite.MaxTTL)
	}
	return ttl, nil
}

// AdmitGrant is the core of `admit --grant`, for the gateway too: it seals the network's psk to the
// node whose grant key (base64url, as `join` printed it) is pubText, for the admit entry added,
// valid for ttl from now. It prints nothing; it returns the grant text.
func AdmitGrant(ca crypto.PrivKey, s p2p.Settings, n p2p.Network, added p2p.Entry, hash, pubText string, ttl time.Duration, now time.Time) (string, error) {
	pub, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(pubText))
	if err != nil {
		return "", fmt.Errorf("p2p: the grant key does not read: %w", err)
	}
	id, err := peer.Decode(added.Peer)
	if err != nil {
		return "", err
	}
	psk, err := loadGrantPSK(s, n)
	if err != nil {
		return "", err
	}
	return makeGrant(ca, n.ID, id, pub, psk, grantBinding{Index: added.Index, Hash: hash, Expires: now.Add(ttl).UTC().Truncate(time.Second)})
}

func loadGrantPSK(s p2p.Settings, n p2p.Network) ([]byte, error) {
	if n.PSKFile == "" {
		return nil, fmt.Errorf("p2p: network %s has no psk_file, so there is no key to grant", n.ID)
	}
	return p2p.LoadPSK(s.PSKPath(n))
}

// grantHook is `admit --grant`: grantHookFor with the flags, and the text the command prints.
func grantHook(cmd *ucli.Command) signHook {
	pubText := strings.TrimSpace(cmd.String("grant"))
	if pubText == "" {
		return nil
	}
	ttl, ttlErr := grantTTL(cmd)
	var grant string
	hook := grantHookFor(pubText, ttl, &grant)
	return func(ca crypto.PrivKey, s p2p.Settings, n p2p.Network, id peer.ID) (func(added p2p.Entry, hash string) (string, error), error) {
		if ttlErr != nil {
			return nil, ttlErr
		}
		after, err := hook(ca, s, n, id)
		if err != nil {
			return nil, err
		}
		return func(added p2p.Entry, hash string) (string, error) {
			if _, err := after(added, hash); err != nil {
				return "", err
			}
			return fmt.Sprintf("\ngrant: %s\nSend the grant to the node (it opens on that node only, within %s). There: ahto p2p join --grant <grant>\n", grant, ttl), nil
		}, nil
	}
}

// grantHookFor is run by an admit (the command, and the gateway's AdmitMember) around the
// entry: before it is signed, so a missing psk or a bad key stops the admit, and after, when
// the entry's index and hash are known and the grant can be bound to them. The second step
// stores the grant text in *out.
func grantHookFor(pubText string, ttl time.Duration, out *string) signHook {
	return func(ca crypto.PrivKey, s p2p.Settings, n p2p.Network, id peer.ID) (func(added p2p.Entry, hash string) (string, error), error) {
		if ttl <= 0 || ttl > invite.MaxTTL {
			return nil, fmt.Errorf("p2p: the grant ttl %s: give more than 0 and at most %s", ttl, invite.MaxTTL)
		}
		if _, err := base64.RawURLEncoding.DecodeString(pubText); err != nil {
			return nil, fmt.Errorf("p2p: the grant key does not read: %w", err)
		}
		if _, err := loadGrantPSK(s, n); err != nil {
			return nil, err
		}
		return func(added p2p.Entry, hash string) (string, error) {
			text, err := AdmitGrant(ca, s, n, added, hash, pubText, ttl, time.Now())
			if err != nil {
				return "", err
			}
			*out = text
			return "", nil
		}, nil
	}
}

// JoinGrant is the core of `join --grant`, for the gateway too: it opens the grant for a network
// this node joined, checks it against the node's membership log, and writes the psk file. It
// prints nothing. It returns the network and the psk path.
func JoinGrant(s p2p.Settings, text string, now time.Time) (network, pskPath string, err error) {
	g, err := decodeGrant(text)
	if err != nil {
		return "", "", err
	}
	n, err := s.Network(g.Network)
	if err != nil {
		return "", "", fmt.Errorf("p2p: the grant is for network %s, which this node has not joined; run `ahto p2p join <invite>` first", g.Network)
	}
	if n.PSKFile == "" {
		return "", "", fmt.Errorf("p2p: network %s has no psk_file in this node's settings; join it with an invite for a psk network", n.ID)
	}
	ca, err := p2p.ParseCA(n.CA)
	if err != nil {
		return "", "", err
	}
	_, self, err := p2p.LoadKey(s.KeyPath(n), false)
	if err != nil {
		return "", "", err
	}
	x, err := loadGrantKey(grantKeyPath(s, n), false)
	if err != nil {
		return "", "", err
	}
	psk, err := openGrant(g, ca, n.ID, self, x, now)
	if err != nil {
		return "", "", err
	}
	l, err := openLog(s.LogPath(n), n)
	if err != nil {
		return "", "", err
	}
	if err := checkGrantLog(g, l, now); err != nil {
		return "", "", err
	}
	if err := writePSKFile(s.PSKPath(n), psk); err != nil {
		return "", "", err
	}
	return n.ID, s.PSKPath(n), nil
}

// finishJoin is the one implementation of `join --grant` and the gateway's FinishJoin: it
// reads the grant's network from the running settings or, for a network joined since the
// gateway started, from the saved file, then runs JoinGrant.
func finishJoin(ctx context.Context, text string) (network, pskPath string, err error) {
	g, err := decodeGrant(text)
	if err != nil {
		return "", "", err
	}
	return JoinGrant(settingsWithSaved(ctx, g.Network), text, time.Now())
}

// p2pJoinGrant is `join --grant`.
func p2pJoinGrant(ctx context.Context, cmd *ucli.Command) error {
	id, path, err := finishJoin(ctx, cmd.String("grant"))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, "network: %s\npsk: %s\n\nRestart ahto serve to start the network.\n", id, path)
	return err
}
