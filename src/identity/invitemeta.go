package identity

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
)

// invitePruneEvery is how often a running service sweeps the records of ended invites; a test shortens it.
var invitePruneEvery = time.Hour

const (
	// inviteMetaFile holds what this node keeps about an invite beside the membership log: the
	// sender's name, the invitee, the state of its code, the device that used it. The log is
	// permanent and replicated, so none of this can go in it (atlas/studies/0092); it sits in the
	// identity folder like the sessions. A record is dropped inviteGrace after its invite ends
	// (used, expired, revoked or burned) and when the person who used the invite is removed.
	inviteMetaFile = "invites.json"
	// codeDigits is the length of an invite's second factor; codeTries is how many wrong codes
	// burn the invite; codeRounds is the PBKDF2 cost of checking one.
	codeDigits = 6
	codeTries  = 5
	codeRounds = 20_000
	// inviteGrace is how long a record outlives its invite, so the sender still sees how it ended.
	inviteGrace = 7 * 24 * time.Hour
	// orphanWait is how long a record with no invite in the log is kept: the log write follows it at once.
	orphanWait = 10 * time.Minute
)

// inviteMeta is one invite's node-local record. The code is kept as a salted PBKDF2-SHA256
// hash, never as text: Hash is empty for an invite with no code, and once it is used or burned.
type inviteMeta struct {
	Name   string `json:"name,omitempty"`          // the sender's name, shown on the invite page
	IName  string `json:"invitee,omitempty"`       // who it is for, as the creator typed it
	IEmail string `json:"invitee_email,omitempty"` // shown to admins only
	Salt   string `json:"salt,omitempty"`          // hex
	Hash   string `json:"hash,omitempty"`          // hex
	Left   int    `json:"left,omitempty"`          // wrong codes left before the invite burns
	Burned bool   `json:"burned,omitempty"`        // too many wrong codes
	Client string `json:"client,omitempty"`        // what the person joined from
	Tried  bool   `json:"tried,omitempty"`         // a peek at a dead link was noted already
	TriedJ bool   `json:"tried_join,omitempty"`    // a join with a dead link was noted already
	At     int64  `json:"at,omitempty"`            // when the record was made, unix seconds
	End    int64  `json:"end,omitempty"`           // when the invite ended, unix seconds, once it has (an expiry is in the log)
	// Admit is set, in memory only, while the right code is being redeemed, so a burn cannot
	// slip between the check and the join.
	Admit bool `json:"-"`
}

// inviteMetas is the node's invite records, written whole to one file through an atomic
// rename on every change. Changes are rare: a made, used, burned or first-tried invite.
type inviteMetas struct {
	root *os.Root
	mu   sync.Mutex
	m    map[string]inviteMeta // by invite id, the hex SHA-256 of the token
}

// openInviteMetas reads the records in root. A missing file is none.
func openInviteMetas(root *os.Root) (*inviteMetas, error) {
	im := &inviteMetas{root: root, m: map[string]inviteMeta{}}
	b, err := root.ReadFile(inviteMetaFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, &im.m); err != nil {
			return nil, fmt.Errorf("identity: %s: %w", inviteMetaFile, err)
		}
	}
	return im, nil
}

// get is the record of invite id; the zero record for none. A nil store has none.
func (im *inviteMetas) get(id string) inviteMeta {
	if im == nil {
		return inviteMeta{}
	}
	im.mu.Lock()
	defer im.mu.Unlock()
	return im.m[id]
}

// update changes the record of id with f and writes the file; f says whether it changed one.
// The change is kept in memory only when the write succeeded.
func (im *inviteMetas) update(id string, f func(*inviteMeta) bool) error {
	return im.edit(func(m map[string]inviteMeta) bool {
		r := m[id]
		if !f(&r) {
			return false
		}
		m[id] = r
		return true
	})
}

// drop removes the records of ids.
func (im *inviteMetas) drop(ids ...string) error {
	return im.edit(func(m map[string]inviteMeta) bool {
		n := len(m)
		for _, id := range ids {
			delete(m, id)
		}
		return len(m) != n
	})
}

// edit gives f a copy of the records and, when f says it changed them, writes the copy and keeps it.
func (im *inviteMetas) edit(f func(map[string]inviteMeta) bool) error {
	if im == nil {
		return nil
	}
	im.mu.Lock()
	defer im.mu.Unlock()
	next := make(map[string]inviteMeta, len(im.m)+1)
	for k, v := range im.m {
		next[k] = v
	}
	if !f(next) {
		return nil
	}
	b, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := atomicfile.WriteIn(im.root, inviteMetaFile, b); err != nil {
		return err
	}
	im.m = next
	return nil
}

// ids is the ids of the records.
func (im *inviteMetas) ids() []string {
	if im == nil {
		return nil
	}
	im.mu.Lock()
	defer im.mu.Unlock()
	out := make([]string, 0, len(im.m))
	for k := range im.m {
		out = append(out, k)
	}
	return out
}

// newCode is a fresh code of codeDigits digits from crypto/rand, with the salt and hash to keep.
func newCode() (code string, salt, hash []byte, err error) {
	n, err := rand.Int(rand.Reader, new(big.Int).Exp(big.NewInt(10), big.NewInt(codeDigits), nil))
	if err != nil {
		return "", nil, nil, err
	}
	code = fmt.Sprintf("%0*d", codeDigits, n.Int64())
	salt = make([]byte, 16)
	if _, err = rand.Read(salt); err != nil {
		return "", nil, nil, err
	}
	hash, err = codeHash(code, salt)
	return code, salt, hash, err
}

func codeHash(code string, salt []byte) ([]byte, error) {
	return pbkdf2.Key(sha256.New, code, salt, codeRounds, sha256.Size)
}

// matches reports whether code is the one m keeps, in constant time.
func (m inviteMeta) matches(code string) bool {
	salt, err1 := hex.DecodeString(m.Salt)
	want, err2 := hex.DecodeString(m.Hash)
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got, err := codeHash(code, salt)
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}
