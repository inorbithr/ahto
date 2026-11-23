package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
)

// DiffPair is one commit to diff: against Parent, or against the empty tree when Parent
// is empty (a root commit).
type DiffPair struct{ Commit, Parent OID }

// Change is one changed path of a commit, from the raw output of diff-tree.
type Change struct {
	Commit OID
	// Status is A, D, M or T; renames and copies are off.
	Status byte
	// OldMode and NewMode are "000000" on the absent side.
	OldMode, NewMode string
	// OldOID and NewOID are all zeros on the absent side.
	OldOID, NewOID OID
	// Path is the path as bytes. It is only valid during the call.
	Path []byte
}

// AbsentMode is the mode diff-tree prints for the side a path is not on.
const AbsentMode = "000000"

// DiffTree diffs each pair with one `git diff-tree --stdin` (atlas/rfc/0004, Changes): no
// renames, recursive, a root commit against the empty tree. fn gets each change in the
// order git prints them; a commit with no changes gets no call.
func (r *Runner) DiffTree(ctx context.Context, gitDir string, pairs []DiffPair, fn func(Change) error) error {
	if len(pairs) == 0 {
		return nil
	}
	var in strings.Builder
	for _, p := range pairs {
		in.WriteString(string(p.Commit))
		if p.Parent != "" {
			in.WriteString(" " + string(p.Parent))
		}
		in.WriteByte('\n')
	}
	p := &diffParser{fn: fn}
	if err := r.records(ctx, gitDir, strings.NewReader(in.String()), 0, p.feed,
		"diff-tree", "--stdin", "-r", "--root", "-z", "--raw", "--no-abbrev",
		"--no-renames", "--no-ext-diff", "--no-textconv"); err != nil {
		return err
	}
	return p.end()
}

// diffParser reads the NUL-terminated records of `diff-tree --stdin -z --raw`: a commit id
// as a header, then for each change ":<old mode> <new mode> <old oid> <new oid> <status>"
// and the path.
type diffParser struct {
	fn      func(Change) error
	commit  OID
	c       Change
	pending bool
}

func (p *diffParser) feed(rec []byte) error {
	if p.pending {
		p.pending = false
		p.c.Path = rec
		return p.fn(p.c)
	}
	if len(rec) > 0 && rec[0] == ':' {
		if p.commit == "" {
			return fmt.Errorf("git: diff-tree: change %q before a commit", rec)
		}
		f := bytes.Fields(rec[1:])
		if len(f) != 5 || len(f[4]) == 0 {
			return fmt.Errorf("git: diff-tree: unexpected change %q", rec)
		}
		p.c = Change{Commit: p.commit, OldMode: string(f[0]), NewMode: string(f[1]),
			OldOID: OID(f[2]), NewOID: OID(f[3]), Status: f[4][0]}
		p.pending = true
		return nil
	}
	if _, _, err := ParseOID(string(rec)); err != nil {
		return fmt.Errorf("git: diff-tree: unexpected record %q", rec)
	}
	p.commit = OID(rec)
	return nil
}

func (p *diffParser) end() error {
	if p.pending {
		return errors.New("git: diff-tree: a change has no path")
	}
	return nil
}
