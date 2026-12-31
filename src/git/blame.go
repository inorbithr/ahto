package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// BlameCommit is a commit `git blame --porcelain` names, with its author and summary.
type BlameCommit struct {
	OID         OID
	Author      string
	AuthorEmail string
	// AuthorTime is Unix seconds; AuthorTZ is the offset as git writes it, "+0100".
	AuthorTime int64
	AuthorTZ   string
	Summary    string
	// Boundary is whether the commit is the root, or the boundary of a limited blame.
	Boundary bool
	// Previous and PreviousPath are the parent and the path there that the lines of the
	// commit came from, empty for a commit that added them.
	Previous     OID
	PreviousPath string
}

// BlameHunk is a run of lines of the blamed file that one commit last changed: Line is
// the first of them in the file (from 1), Lines how many, and Path and OrigLine where
// they were in that commit.
type BlameHunk struct {
	Commit   OID
	Path     string
	OrigLine int
	Line     int
	Lines    int
}

// Blame is the blame of a file at a commit: its hunks in file order, and each commit they
// name once, in the order git first names them.
type Blame struct {
	Hunks   []BlameHunk
	Commits []BlameCommit
}

// ErrBlameTooLarge is a blame over maxBlame.
var ErrBlameTooLarge = errors.New("git blame: more than an answer can carry")

// maxBlame is the most a blame may hold, with 128 bytes and its path for each hunk: at most 131,072 hunks. The gateway carries answers of up
// to 4 MiB (protocol.MaxBodyBytes) and a hunk takes over 40 bytes there, so a larger one reached no caller whole.
const maxBlame = 16 << 20

// Blame runs `git blame --porcelain` on path at commit. Path is a file of the commit's
// tree; a path git does not find is an *Error.
func (r *Runner) Blame(ctx context.Context, gitDir string, commit OID, path string) (Blame, error) {
	// git blame reads "--" after --end-of-options as a revision, so commit is checked to
	// be an object id instead: it never starts with a dash. The path is after "--".
	if _, _, err := ParseOID(string(commit)); err != nil {
		return Blame{}, err
	}
	// Blame walks the history of the file; the commit-graph with changed-path filters lets
	// it skip the commits that did not touch it (3 to 4 times faster on a large history).
	// A failure to write it only leaves blame at its old speed.
	_ = r.EnsureCommitGraph(ctx, gitDir)
	p := &blameParser{index: map[OID]int{}}
	err := r.lines(ctx, gitDir, nil, p.feed, "-c", "core.quotePath=false", "blame", "--porcelain",
		string(commit), "--", path)
	if err != nil {
		return Blame{}, err
	}
	return p.end()
}

// blameParser reads the porcelain format: a header "<oid> <orig> <final> [<lines>]" per
// line (the count only on the first line of a hunk), the commit's details the first time
// git names it, then the line itself after a tab.
type blameParser struct {
	out   Blame
	held  int // bytes, see maxBlame
	index map[OID]int
	cur   *BlameCommit
	// line is whether a header waits for its tab-led content.
	line bool
}

func (p *blameParser) feed(rec []byte) error {
	if len(rec) > 0 && rec[0] == '\t' {
		if !p.line {
			return fmt.Errorf("git blame: a line without its header")
		}
		p.line = false
		return nil
	}
	key, val, _ := bytes.Cut(rec, []byte{' '})
	if _, _, err := ParseOID(string(key)); err == nil {
		if p.line {
			return fmt.Errorf("git blame: a header has no line")
		}
		return p.header(OID(key), string(val))
	}
	if p.cur == nil || !p.line {
		return fmt.Errorf("git blame: a detail outside a header")
	}
	c, v := p.cur, string(val)
	if p.held += len(v); p.held > maxBlame {
		return ErrBlameTooLarge
	}
	switch string(key) {
	case "author":
		c.Author = v
	case "author-mail":
		c.AuthorEmail = strings.TrimSuffix(strings.TrimPrefix(v, "<"), ">")
	case "author-time":
		t, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return fmt.Errorf("git blame: author-time %q", v)
		}
		c.AuthorTime = t
	case "author-tz":
		c.AuthorTZ = v
	case "summary":
		c.Summary = v
	case "boundary":
		c.Boundary = true
	case "previous":
		oid, path, _ := strings.Cut(v, " ")
		c.Previous, c.PreviousPath = OID(oid), unquotePath(path)
	case "filename":
		// The file name of the hunk; a hunk without one has the commit's last.
		p.out.Hunks[len(p.out.Hunks)-1].Path = unquotePath(v)
	}
	// committer, committer-mail, committer-time and committer-tz are not kept.
	return nil
}

// header starts a line of commit oid: "<orig> <final>[ <lines>]".
func (p *blameParser) header(oid OID, val string) error {
	f := strings.Fields(val)
	if len(f) < 2 || len(f) > 3 {
		return fmt.Errorf("git blame: header %q", val)
	}
	n := make([]int, len(f))
	for i, s := range f {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 {
			return fmt.Errorf("git blame: header %q", val)
		}
		n[i] = v
	}
	i, seen := p.index[oid]
	if !seen {
		i = len(p.out.Commits)
		p.index[oid] = i
		p.out.Commits = append(p.out.Commits, BlameCommit{OID: oid})
	}
	p.cur = &p.out.Commits[i]
	switch {
	case len(n) == 3:
		// The first line of a hunk; the file name is the one of the commit's last hunk.
		path := ""
		for j := len(p.out.Hunks) - 1; j >= 0; j-- {
			if p.out.Hunks[j].Commit == oid {
				path = p.out.Hunks[j].Path
				break
			}
		}
		if p.held += 128 + len(path); p.held > maxBlame {
			return ErrBlameTooLarge
		}
		p.out.Hunks = append(p.out.Hunks, BlameHunk{Commit: oid, Path: path, OrigLine: n[0], Line: n[1], Lines: n[2]})
	case len(p.out.Hunks) == 0 || p.out.Hunks[len(p.out.Hunks)-1].Commit != oid:
		return fmt.Errorf("git blame: a line of %s outside its hunk", oid)
	}
	// The details of a commit git did not name before, and its file name, come before the
	// content.
	p.line = true
	return nil
}

func (p *blameParser) end() (Blame, error) {
	if p.line {
		return Blame{}, fmt.Errorf("git blame: the output ends inside a line")
	}
	if p.out.Hunks == nil {
		p.out.Hunks, p.out.Commits = []BlameHunk{}, []BlameCommit{}
	}
	return p.out, nil
}

// unquotePath is a path git quoted (a C string in double quotes when it holds a control
// character, a quote or a backslash), as it is.
func unquotePath(s string) string {
	if len(s) >= 2 && s[0] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
	}
	return s
}

// WriteCommitGraph writes the mirror's commit-graph of every reachable commit with the
// changed-path Bloom filters, which git blame and git log -- path read to skip the commits
// that did not change the path. --split adds only the new commits to an existing graph.
func (r *Runner) WriteCommitGraph(ctx context.Context, gitDir string) error {
	_, err := r.Run(ctx, gitDir, nil, "commit-graph", "write", "--reachable", "--changed-paths", "--split")
	return err
}

// EnsureCommitGraph writes the commit-graph when the mirror has none: a mirror crawled
// before the crawl wrote it. It costs seconds on a history of 70000 commits, once.
func (r *Runner) EnsureCommitGraph(ctx context.Context, gitDir string) error {
	m, _ := r.graphs.LoadOrStore(gitDir, &graphTry{})
	g := m.(*graphTry)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.tried {
		return nil
	}
	g.tried = true // a mirror that cannot be written is not tried on every blame
	info := filepath.Join(gitDir, "objects", "info")
	if _, err := os.Stat(filepath.Join(info, "commit-graph")); err == nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(info, "commit-graphs")); err == nil {
		return nil
	}
	return r.WriteCommitGraph(ctx, gitDir)
}

// graphTry is EnsureCommitGraph's state of one mirror.
type graphTry struct {
	mu    sync.Mutex
	tried bool
}
