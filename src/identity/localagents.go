package identity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/inorbithr/ahto/src/filelock"
)

// LocalAgents is the list of agent credentials this node trusts as callers on its own machine,
// for reads. It is a file beside the node's other files (0600, owned by the user the gateway
// runs as), not an entry of the membership log: the log is replayed by every node of the
// network, so a grant in it would hold on every node, and a node's own trust in its own agent
// must hold on that node only (study 0115). Each line is `<name> <hex credential>`; a name
// holds one credential, so a replaced credential drops the old one.
//
// A missing list, or one that cannot be read, is not trusted: Has answers false. Has asks the
// file for its size, time and mode, and reads it again only when they changed.
type LocalAgents struct {
	path string
	cur  atomic.Pointer[agentList]
}

// fileKey is what says the list changed: size, modification time, inode and device (a rename
// gives a new inode), and the inode change time, so a credential of the same length written
// within one tick of a coarse clock is still seen.
type fileKey struct {
	size     int64
	mod      time.Time
	ino, dev uint64
	ctime    int64
}

func stampOf(fi fs.FileInfo) fileKey {
	ino, dev := fileID(fi)
	return fileKey{fi.Size(), fi.ModTime(), ino, dev, changed(fi)}
}

type agentList struct {
	key   fileKey
	creds map[string]struct{} // the raw credential bytes as keys
}

// OpenLocalAgents is the list kept at path. It reads nothing until asked.
func OpenLocalAgents(path string) *LocalAgents { return &LocalAgents{path: path} }

// Has reports whether cred is on the list. False for a nil list, a missing, unreadable, not
// private or foreign file. The caller has found cred in the log first, so a credential the
// log removed or revoked is never reached here.
func (l *LocalAgents) Has(cred []byte) bool {
	if l == nil || len(cred) == 0 {
		return false
	}
	fi, err := os.Lstat(l.path)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 || fi.Mode().Perm()&0o400 == 0 || !ownedByUs(fi) {
		l.cur.Store(nil)
		return false
	}
	c := l.cur.Load()
	if c == nil || c.key != stampOf(fi) {
		if c = l.load(fi); c == nil {
			return false
		}
	}
	_, ok := c.creds[string(cred)]
	return ok
}

func (l *LocalAgents) load(fi fs.FileInfo) *agentList {
	lines, err := readAgentLines(l.path)
	if err != nil {
		l.cur.Store(nil)
		return nil
	}
	c := &agentList{key: stampOf(fi), creds: map[string]struct{}{}}
	for _, ln := range lines {
		if b, err := hex.DecodeString(ln[1]); err == nil && len(b) > 0 {
			c.creds[string(b)] = struct{}{}
		}
	}
	l.cur.Store(c)
	return c
}

// readAgentLines is the `name cred` pairs of the file at path; a missing file is no pairs.
func readAgentLines(path string) ([][2]string, error) {
	b, err := os.ReadFile(path) //nolint:gosec // this node's own list
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out [][2]string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) == 2 {
			out = append(out, [2]string{f[0], f[1]})
		}
	}
	return out, sc.Err()
}

// SetLocalAgent makes cred the credential of the agent called name in the list at path,
// dropping the one it held. It runs where the node's files are (`ahto mcp-headers`, which
// signs in as the node's owner first); no call of the gateway reaches it. The list is
// written 0600 by a rename, under a lock.
func SetLocalAgent(ctx context.Context, path, name string, cred []byte) error {
	return editLocalAgents(ctx, path, func(lines [][2]string) [][2]string {
		out := lines[:0:0]
		for _, ln := range lines {
			if ln[0] != name {
				out = append(out, ln)
			}
		}
		return append(out, [2]string{name, hex.EncodeToString(cred)})
	})
}

// DropLocalAgent removes the agent called name from the list at path.
func DropLocalAgent(ctx context.Context, path, name string) error {
	return editLocalAgents(ctx, path, func(lines [][2]string) [][2]string {
		out := lines[:0:0]
		for _, ln := range lines {
			if ln[0] != name {
				out = append(out, ln)
			}
		}
		return out
	})
}

func editLocalAgents(ctx context.Context, path string, edit func([][2]string) [][2]string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("the node's own agent list cannot be kept: %w", err)
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // beside the list
	if err != nil {
		return fmt.Errorf("the node's own agent list cannot be kept: %w", err)
	}
	defer func() { _ = lock.Close() }()
	if err := filelock.Lock(ctx, lock, time.Minute); err != nil {
		return fmt.Errorf("the node's own agent list is busy: %w", err)
	}
	lines, err := readAgentLines(path)
	if err != nil {
		return fmt.Errorf("the node's own agent list cannot be read: %w", err)
	}
	var buf bytes.Buffer
	for _, ln := range edit(lines) {
		buf.WriteString(ln[0] + " " + ln[1] + "\n")
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("the node's own agent list cannot be written: %w", err)
	}
	tmp := f.Name()
	werr := f.Chmod(0o600)
	if werr == nil {
		_, werr = f.Write(buf.Bytes())
	}
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, path)
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("the node's own agent list cannot be written: %w", werr)
	}
	return nil
}
