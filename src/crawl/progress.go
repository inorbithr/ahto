package crawl

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/git"
)

// The stages of a crawl and of the steps after it, in order (Progress.Stage).
const (
	StageDiscover = "discover" // list the remote's refs and select
	StageFetch    = "fetch"    // git fetch into the mirror; Detail is git's own progress line
	StageKeep     = "keep"     // keep the tips in the mirror
	StageList     = "list"     // list the objects the tips bring; Done counts them
	StageRead     = "read"     // read the new commits, trees and tags; Done of Total
	StageDiff     = "diff"     // diff each new commit against its first parent; Done of Total commits
	StageBlobs    = "blobs"    // read the new blobs and file versions; Done of Total
	StageWrite    = "write"    // write the snapshot, ref updates and run rows
	StagePublish  = "publish"  // publish the manifest
	StageDerive   = "derive"   // derive the read models (syncer.Refresh)
	StageParse    = "parse"    // parse the new files (syncer.Refresh); Done of Total
)

// Progress is one report of a running crawl, for a live display. A report with a new
// Stage starts that stage; the ones after it with the same Stage are its progress.
type Progress struct {
	// Input is the crawl's input as given, without credentials.
	Input string `json:"input"`
	Stage string `json:"stage"`
	// Done of Total; Total is 0 when not known (git's fetch, the listing).
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
	// Detail says what is happening in words: the refs selected, git's progress line,
	// the counts so far.
	Detail string `json:"detail,omitempty"`
	// Newest is the commit the remote's default branch is at, from StageFetch on: only a crawl that
	// has something to fetch gets there.
	Newest git.OID `json:"newest,omitempty"`
}

// progressEvery is how often a stage reports its progress at most.
const progressEvery = 100 * time.Millisecond

// reporter sends Progress to Options.Progress, a stage's progress at most every
// progressEvery. Its zero value, and one without a func, reports nothing.
type reporter struct {
	fn    func(Progress)
	input string
	stage string
	last  time.Time
	// newest is Progress.Newest.
	newest git.OID
}

func newReporter(fn func(Progress), input string) *reporter {
	return &reporter{fn: fn, input: git.Redact(input)}
}

// start starts a stage and reports it at once.
func (r *reporter) start(stage string, total int64, detail string) {
	if r == nil || r.fn == nil {
		return
	}
	r.stage, r.last = stage, time.Now()
	r.fn(Progress{Input: r.input, Stage: stage, Total: total, Detail: detail, Newest: r.newest})
}

// due reports whether the current stage may report again; it is false without a func,
// so a caller builds a Detail only when it is sent.
func (r *reporter) due() bool {
	return r != nil && r.fn != nil && time.Since(r.last) >= progressEvery
}

// tick reports the current stage's progress, at most every progressEvery unless force.
func (r *reporter) tick(done, total int64, detail string, force bool) {
	if r == nil || r.fn == nil || (!force && time.Since(r.last) < progressEvery) {
		return
	}
	r.last = time.Now()
	r.fn(Progress{Input: r.input, Stage: r.stage, Done: done, Total: total, Detail: detail, Newest: r.newest})
}

// fetchLine is the git.WithProgress func of the fetch stage: each progress line of git,
// with its "(done/total)" as Done and Total, throttled like tick but never a line that
// ends a step ("..., done.").
func (r *reporter) fetchLine() func(string) {
	if r == nil || r.fn == nil {
		return nil
	}
	return func(line string) {
		done, total := gitCounts(line)
		r.tick(done, total, line, strings.HasSuffix(line, ", done."))
	}
}

// gitCounts reads "(450/1000)" from a git progress line; 0, 0 when it has none.
func gitCounts(line string) (done, total int64) {
	open := strings.LastIndexByte(line, '(')
	if open < 0 {
		return 0, 0
	}
	rest := line[open+1:]
	end := strings.IndexByte(rest, ')')
	if end < 0 {
		return 0, 0
	}
	a, b, ok := strings.Cut(rest[:end], "/")
	if !ok {
		return 0, 0
	}
	d, err1 := strconv.ParseInt(a, 10, 64)
	t, err2 := strconv.ParseInt(b, 10, 64)
	if err1 != nil || err2 != nil {
		return 0, 0
	}
	return d, t
}

// refList names the selected refs and commits, the first few in full.
func refList(sel Selected) string {
	const show = 4
	names := make([]string, 0, len(sel.Refs)+len(sel.Commits))
	for _, r := range sel.Refs {
		names = append(names, r.Name)
	}
	for _, c := range sel.Commits {
		names = append(names, string(c)[:min(12, len(c))])
	}
	if len(names) == 0 {
		return "nothing selected"
	}
	head := names[:min(show, len(names))]
	s := fmt.Sprintf("%d selected: %s", len(names), strings.Join(head, ", "))
	if more := len(names) - len(head); more > 0 {
		s += fmt.Sprintf(" and %d more", more)
	}
	return s
}
