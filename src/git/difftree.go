package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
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

// Stat is the line count of one changed path, from `diff-tree --numstat`.
type Stat struct {
	Added, Deleted int64
	// Binary is a change git counts no lines for (it prints "-" for both).
	Binary bool
}

// NumStat counts the lines each path of commit adds and deletes against parent, or against
// the empty tree when parent is empty (a root commit): the pairs of DiffTree, so the paths
// are the paths of the changes rows. The map is keyed by path.
func (r *Runner) NumStat(ctx context.Context, gitDir string, commit, parent OID) (map[string]Stat, error) {
	args := []string{"diff-tree", "-r", "--no-commit-id", "-z", "--numstat", "--no-renames", "--no-ext-diff", "--no-textconv"}
	if parent == "" {
		args = append(args, "--root", string(commit))
	} else {
		args = append(args, string(parent), string(commit))
	}
	out := map[string]Stat{}
	err := r.records(ctx, gitDir, nil, 0, func(rec []byte) error {
		path, s, err := parseNumStat(rec)
		if err != nil {
			return err
		}
		out[path] = s
		return nil
	}, args...)
	return out, err
}

// parseNumStat reads one record of `--numstat -z` without renames: "<added>\t<deleted>\t<path>".
func parseNumStat(rec []byte) (string, Stat, error) {
	f := bytes.SplitN(rec, []byte{'\t'}, 3)
	if len(f) != 3 || len(f[2]) == 0 {
		return "", Stat{}, fmt.Errorf("git: diff-tree: unexpected numstat %q", rec)
	}
	if string(f[0]) == "-" && string(f[1]) == "-" {
		return string(f[2]), Stat{Binary: true}, nil
	}
	a, err1 := strconv.ParseInt(string(f[0]), 10, 64)
	d, err2 := strconv.ParseInt(string(f[1]), 10, 64)
	if err1 != nil || err2 != nil || a < 0 || d < 0 {
		return "", Stat{}, fmt.Errorf("git: diff-tree: unexpected numstat %q", rec)
	}
	return string(f[2]), Stat{Added: a, Deleted: d}, nil
}

// Patch is the unified diff of commit against parent, or against the empty tree when parent
// is empty (a root commit), as `git diff-tree -p` prints it, with no renames, no external
// diff and no text conversion, so the same commit always gives the same bytes. With path,
// only the changes at or under it. At most max bytes are read (RunCapped: git is stopped at
// the cap, never read to its end) and the text is cut at its last whole line; truncated says
// it was cut. max must be above 0.
func (r *Runner) Patch(ctx context.Context, gitDir string, commit, parent OID, path string, max int) (patch string, truncated bool, err error) {
	for _, o := range []OID{commit, parent} {
		if o == "" && o == parent {
			continue
		}
		if _, _, err := ParseOID(string(o)); err != nil {
			return "", false, fmt.Errorf("git: patch: %w", err)
		}
	}
	args := []string{"diff-tree", "-p", "-r", "--no-commit-id", "--no-renames", "--no-ext-diff", "--no-textconv"}
	if parent == "" {
		args = append(args, "--root", string(commit))
	} else {
		args = append(args, string(parent), string(commit))
	}
	if path != "" {
		args = append(args, "--", ":(literal)"+path)
	}
	out, truncated, err := r.RunCapped(ctx, gitDir, max, args...)
	if err != nil {
		return "", false, err
	}
	if truncated {
		out = out[:bytes.LastIndexByte(out, '\n')+1]
	}
	return string(out), truncated, nil
}
