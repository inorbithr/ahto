package cli

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
)

// IdentitySettings are the settings of the command line's own sign-in (RFC 0014, ADR 0087).
type IdentitySettings struct {
	// OwnerKeyFile names an Ed25519 key file (the format of the node key, mode 0600) that
	// the owner bound to the node's owner as a credential. The command line signs in with
	// it instead of the node key (ownerSignIn), so a node key that was revoked locks
	// nobody out. Empty, the node key signs in. `ahto identity add-key --new-key <file>` makes the file.
	OwnerKeyFile string `yaml:"owner_key_file"`
}

// ownerKey is the key the command line signs in as the owner with, and the peer id of the
// gateway it signs for (the audience of its challenges, always the node's own): the key in
// identity.owner_key_file when that is set, else the node key.
func ownerKey(cfg Settings) (ed25519.PrivateKey, string, error) {
	k, self, err := nodeKey(cfg)
	if err != nil {
		return nil, "", errNoNodeKey
	}
	if cfg.Identity.OwnerKeyFile == "" {
		return k, self, nil
	}
	k, _, err = p2p.LoadEd25519(cfg.Identity.OwnerKeyFile, false)
	if err != nil {
		return nil, "", fmt.Errorf("identity.owner_key_file: %w", err)
	}
	return k, self, nil
}

// signInRefused says whether err is a gateway's refusal of a signature: UNAUTHENTICATED over
// gRPC, 401 over HTTP.
func signInRefused(err error) bool {
	var se *identity.StatusError
	if errors.As(err, &se) {
		return se.Status == 401
	}
	return status.Code(err) == codes.Unauthenticated
}

// explainedError is a refusal with the cause this machine found in the log; it unwraps to
// the gateway's own, single refusal (RFC 0047), which stays the same on the wire.
type explainedError struct {
	err   error
	cause string
}

func (e *explainedError) Error() string { return e.err.Error() + ": " + e.cause }
func (e *explainedError) Unwrap() error { return e.err }

// explainRefusal adds to a refused owner sign-in the cause the node's own copy of the
// membership log gives: the key k was revoked, at which entry and when. It is the command
// line's only; the gateway answers every refusal with one text so no caller learns which
// keys are enrolled. It returns err as it is when the log is not on this machine or holds
// no such revoke.
func explainRefusal(cfg Settings, k ed25519.PrivateKey, err error) error {
	if !signInRefused(err) {
		return err
	}
	n, nerr := cfg.P2P.Network("")
	if nerr != nil {
		return err
	}
	e, ok := keyRevoke(filepath.Join(cfg.P2P.AuthorityDir(n), "raft", "entries"), p2p.TagEd25519(k.Public().(ed25519.PublicKey)))
	if !ok {
		return err
	}
	which := "this node's key"
	if cfg.Identity.OwnerKeyFile != "" {
		which = "the key in identity.owner_key_file"
	}
	return &explainedError{err, fmt.Sprintf("%s was revoked at entry %d on %s; set identity.owner_key_file to another bound key (docs/identity.md#locked-out-of-the-cli)",
		which, e.Index, time.Unix(int64(e.Time), 0).UTC().Format(time.RFC3339))} //nolint:gosec // a log time
}

// keyRevoke is the revoke of the credential key in the log's entries file (the raw entries
// the gateway keeps beside its authority group, framed as the log file is). It reads the
// file only: it neither checks signatures nor takes the group's lock, since it only names a cause.
func keyRevoke(path string, key []byte) (p2p.EntryV2, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return p2p.EntryV2{}, false
	}
	for len(b) > 0 {
		var raw []byte
		if raw, b, err = p2p.NextFrame(b, 1<<24); err != nil {
			break
		}
		if e, err := p2p.ParseV2(raw); err == nil && e.Kind == p2p.KindRevokeCredential && bytes.Equal(e.F[0], key) {
			return e, true
		}
	}
	return p2p.EntryV2{}, false
}
