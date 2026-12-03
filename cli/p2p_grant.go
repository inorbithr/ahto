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

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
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
	grantVersion = 1
	// grantDomain separates the CA's signature over a grant from its other signatures.
	grantDomain = "ahto/p2p-grant/v1\n"
	// grantSealDomain separates the key that seals a psk from every other use of a shared secret.
	grantSealDomain = "ahto/p2p-grant-psk/v1\n"
	pskLen          = 32
)

// pskGrant is what `ahto p2p admit --grant` prints, base64url JSON.
type pskGrant struct {
	V       int    `json:"v"`
	Network string `json:"network"`
	Peer    string `json:"peer"`   // the node the psk is sealed to
	Eph     []byte `json:"eph"`    // the admin's one-time X25519 public key
	Sealed  []byte `json:"sealed"` // nonce then ciphertext of the psk
	Sig     []byte `json:"sig,omitempty"`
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

// grantAAD is what the AES-GCM tag covers beside the ciphertext: the network and the peer.
func grantAAD(network, peerID string) []byte { return []byte(network + "\n" + peerID) }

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

// grantKey derives the sealing key from the ECDH secret. The two public keys are the salt and
// the network and peer the info, so a grant cannot be moved to another network or node.
func grantSealKey(shared, eph, nodePub []byte, network, peerID string) ([]byte, error) {
	return hkdf.Key(sha256.New, shared, append(append([]byte{}, eph...), nodePub...), grantSealDomain+network+"\n"+peerID, 32)
}

// makeGrant seals psk to the node peerID, whose X25519 public key is nodePub, and signs the
// grant with the CA key.
func makeGrant(ca crypto.PrivKey, network string, peerID peer.ID, nodePub, psk []byte) (string, error) {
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
	k, err := grantSealKey(shared, eph.PublicKey().Bytes(), nodePub, network, peerID.String())
	if err != nil {
		return "", err
	}
	sealed, err := gcmSeal(k, grantAAD(network, peerID.String()), psk)
	if err != nil {
		return "", err
	}
	g := pskGrant{V: grantVersion, Network: network, Peer: peerID.String(), Eph: eph.PublicKey().Bytes(), Sealed: sealed}
	msg, err := g.signed()
	if err != nil {
		return "", err
	}
	if g.Sig, err = ca.Sign(msg); err != nil {
		return "", err
	}
	b, err := json.Marshal(g)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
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
func openGrant(g pskGrant, ca ed25519.PublicKey, network string, self peer.ID, x *ecdh.PrivateKey) ([]byte, error) {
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
	errBad := errors.New("p2p: the grant does not open with this node's grant key; the admin must seal it to the key `ahto p2p join` printed on this node")
	eph, err := ecdh.X25519().NewPublicKey(g.Eph)
	if err != nil {
		return nil, errBad
	}
	shared, err := x.ECDH(eph)
	if err != nil {
		return nil, errBad
	}
	k, err := grantSealKey(shared, g.Eph, x.PublicKey().Bytes(), g.Network, g.Peer)
	if err != nil {
		return nil, errBad
	}
	psk, err := gcmOpen(k, grantAAD(g.Network, g.Peer), g.Sealed)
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

// grantHook is run by `admit --grant` before the entry is signed, so a missing psk or a
// bad key stops the admit. It returns the text the admit prints.
func grantHook(cmd *ucli.Command) signHook {
	pubText := strings.TrimSpace(cmd.String("grant"))
	if pubText == "" {
		return nil
	}
	return func(ca crypto.PrivKey, s p2p.Settings, n p2p.Network, id peer.ID) (string, error) {
		pub, err := base64.RawURLEncoding.DecodeString(pubText)
		if err != nil {
			return "", fmt.Errorf("p2p: --grant: the grant key does not read: %w", err)
		}
		if n.PSKFile == "" {
			return "", fmt.Errorf("p2p: network %s has no psk_file, so there is no key to grant", n.ID)
		}
		psk, err := p2p.LoadPSK(s.PSKPath(n))
		if err != nil {
			return "", err
		}
		text, err := makeGrant(ca, n.ID, id, pub, psk)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("\ngrant: %s\nSend the grant to the node (it opens on that node only). There: ahto p2p join --grant <grant>\n", text), nil
	}
}

// p2pJoinGrant is `join --grant`: it opens the grant for a network this node joined and
// writes the psk file.
func p2pJoinGrant(ctx context.Context, cmd *ucli.Command) error {
	g, err := decodeGrant(cmd.String("grant"))
	if err != nil {
		return err
	}
	cfg, _ := config.FromContext[Settings](ctx)
	s := cfg.P2P
	n, err := s.Network(g.Network)
	if err != nil {
		return fmt.Errorf("p2p: the grant is for network %s, which this node has not joined; run `ahto p2p join <invite>` first", g.Network)
	}
	if n.PSKFile == "" {
		return fmt.Errorf("p2p: network %s has no psk_file in this node's settings; join it with an invite for a psk network", n.ID)
	}
	ca, err := p2p.ParseCA(n.CA)
	if err != nil {
		return err
	}
	_, self, err := p2p.LoadKey(s.KeyPath(n), false)
	if err != nil {
		return err
	}
	x, err := loadGrantKey(grantKeyPath(s, n), false)
	if err != nil {
		return err
	}
	psk, err := openGrant(g, ca, n.ID, self, x)
	if err != nil {
		return err
	}
	if err := writePSKFile(s.PSKPath(n), psk); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, "network: %s\npsk: %s\n\nRestart ahto serve to start the network.\n", n.ID, s.PSKPath(n))
	return err
}
