package p2p

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

// LoadKey reads the node key at path, or makes one when create is set and the file is
// missing. The file holds the libp2p protobuf form of an ed25519 private key and is
// written 0600 in a 0700 directory. A key that others can read is refused.
func LoadKey(path string, create bool) (crypto.PrivKey, peer.ID, error) {
	k, id, _, err := LoadKeyMade(path, create)
	return k, id, err
}

// LoadKeyMade is LoadKey that also says whether this call wrote the key: false when it read
// one, and when another call won the race to write it. A caller that must undo only what it
// made (a failed create) cannot learn that from a stat before the call.
func LoadKeyMade(path string, create bool) (k crypto.PrivKey, id peer.ID, made bool, err error) {
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		fi, err := os.Stat(path)
		if err != nil {
			return nil, "", false, err
		}
		if fi.Mode().Perm()&0o077 != 0 {
			return nil, "", false, fmt.Errorf("p2p: key %s can be read by others (%v); chmod 600 it", path, fi.Mode().Perm())
		}
		k, err := crypto.UnmarshalPrivateKey(b)
		if err != nil {
			return nil, "", false, fmt.Errorf("p2p: key %s: %w", path, err)
		}
		if k.Type() != crypto.Ed25519 {
			return nil, "", false, fmt.Errorf("p2p: key %s is not ed25519", path)
		}
		id, err := peer.IDFromPrivateKey(k)
		return k, id, false, err
	case !errors.Is(err, fs.ErrNotExist) || !create:
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", false, fmt.Errorf("p2p: no key at %s; run `ahto p2p init` (a CA key: `ahto p2p ca init`)", path)
		}
		return nil, "", false, err
	}
	k, _, err = crypto.GenerateEd25519Key(nil)
	if err != nil {
		return nil, "", false, err
	}
	b, err = crypto.MarshalPrivateKey(k)
	if err != nil {
		return nil, "", false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, "", false, err
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, "", false, err
	}
	defer func() { _ = root.Close() }()
	// Once, so of two processes starting at once one writes the key and the other reads it;
	// atomic, so a crash leaves no half-written key behind.
	if err := atomicfile.WriteOnce(root, filepath.Base(path), b); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return LoadKeyMade(path, false)
		}
		return nil, "", false, err
	}
	id, err = peer.IDFromPrivateKey(k)
	return k, id, true, err
}

// Ed25519 is a node key in the crypto/ed25519 form, the one that signs log entries and
// sign-in challenges.
func Ed25519(k crypto.PrivKey) (ed25519.PrivateKey, error) {
	if k == nil || k.Type() != crypto.Ed25519 {
		return nil, errors.New("p2p: the node key is not ed25519")
	}
	raw, err := k.Raw()
	if err != nil {
		return nil, err
	}
	if len(raw) != ed25519.PrivateKeySize {
		return nil, errors.New("p2p: the node key is not ed25519")
	}
	return raw, nil
}

// LoadEd25519 reads the node key at path (made when create is set and the file is missing)
// in the crypto/ed25519 form, with its peer id: LoadKey then Ed25519, for a caller that
// signs with the key.
func LoadEd25519(path string, create bool) (ed25519.PrivateKey, peer.ID, error) {
	pk, id, err := LoadKey(path, create)
	if err != nil {
		return nil, "", err
	}
	k, err := Ed25519(pk)
	return k, id, err
}

// FormatCA writes a public key the way the config and the log hold it.
func FormatCA(pub ed25519.PublicKey) string {
	return "ed25519:" + base64.StdEncoding.EncodeToString(pub)
}

// ParseCA reads an organization CA public key written "ed25519:<base64>".
func ParseCA(s string) (ed25519.PublicKey, error) {
	alg, b64, ok := strings.Cut(s, ":")
	if !ok || alg != "ed25519" {
		return nil, fmt.Errorf("%q: write it ed25519:<base64>", s)
	}
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("ca key is not base64: %w", err)
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("ca key is %d bytes, want %d", len(b), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(b), nil
}
