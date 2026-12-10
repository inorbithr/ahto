package history

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/inorbithr/ahto/src/git"
)

// Families of task.
const (
	Ownership   = "ownership"    // who wrote most of a file
	BlastRadius = "blast_radius" // which file changes most often with a file
	Regression  = "regression"   // which commit first added a line
	SecurityFix = "security_fix" // which commit names a CVE
	HotSpot     = "hot_spot"     // which file changed most in a window
	Lookup      = "lookup"       // Study 0009's first test: one fact a grep or a git log finds
	Cross       = "cross_repo"   // a question that needs two or more repositories (RFC 0031, 2026-12-01)
	Fix         = "fix"          // a real upstream bug fix: the agent edits the clone, the fix commit's tests grade it (fix.go)
	// Hard and HeldOut are in hard.go.
)

// Families in report order.
var Families = []string{Ownership, BlastRadius, Regression, SecurityFix, HotSpot, Lookup, Cross, Hard, HeldOut, Fix}

// Kinds of ownership task.
const (
	ByCommits = "commits" // most non-merge commits that change the file
	ByLines   = "lines"   // most lines of the file at the commit, by blame
)

// Kinds of cross_repo task: people are told apart by author email after each repository's
// .mailmap, and only people who authored a non-merge commit in every repository count.
const (
	SharedTop    = "shared_top"    // who authored the most commits in all the repositories together
	SharedPeople = "shared_people" // how many people authored commits in every one of them
)

// CrossKinds in report order.
var CrossKinds = []string{SharedTop, SharedPeople}

// RepoAt is one more repository of a task that needs several, at its own pin.
type RepoAt struct {
	Repo   string `json:"repo"`
	RepoID string `json:"repo_id"`
	Commit string `json:"commit"`
	Date   string `json:"date"`
	// NoMailmap says the pin has no .mailmap, so the prompt does not send an agent to read one.
	NoMailmap bool `json:"no_mailmap,omitempty"`
}

// Task is one question, pinned to a commit of one repository; a cross_repo task also names
// the others in With. Files written before With existed read as they did.
type Task struct {
	ID     string `json:"id"`
	Family string `json:"family"`
	Kind   string `json:"kind,omitempty"` // ownership: commits or lines; lookup: the question (lookup.go)

	Repo   string `json:"repo"`    // owner/name, as the prompt says it
	RepoID string `json:"repo_id"` // the lake's id: the mirror is git/<id>.git
	Commit string `json:"commit"`  // the pin
	Date   string `json:"date"`    // the pin's committer date, RFC 3339
	// NoMailmap: the pin has no .mailmap (cross_repo, as RepoAt.NoMailmap).
	NoMailmap bool `json:"no_mailmap,omitempty"`

	Path  string `json:"path,omitempty"`  // the file asked about (lookup: a file or a directory)
	Text  string `json:"text,omitempty"`  // regression: the line; security_fix: the CVE id; lookup: a name
	Since string `json:"since,omitempty"` // hot_spot: the window, committer dates, RFC 3339
	Until string `json:"until,omitempty"`
	Last  int    `json:"last,omitempty"` // lookup recent_hot: the last N non-merge commits
	Lang  string `json:"lang,omitempty"` // "rust" for a Rust repository, "python" for a Python fix task; empty is Go
	Line  int    `json:"line,omitempty"` // held_out line_author: the line number
	Max   int    `json:"max,omitempty"`  // hard co_change: commits that change more files than this do not count

	With []RepoAt `json:"with,omitempty"` // cross_repo: the other repositories, each at its pin

	// fix: Commit is the parent of the fix, Text is the whole prompt, Fix is the fix commit,
	// Tests are the files the fix commit adds or changes (copied in after the run), TestCmd
	// runs them from the repository root and exits non-zero when they fail.
	Fix      string   `json:"fix,omitempty"`
	Tests    []string `json:"tests,omitempty"`
	TestCmd  string   `json:"test_cmd,omitempty"`
	Category string   `json:"category,omitempty"` // one-file, multi-file or iterate
	// TestEnv names more bench variables the test command may see, on top of PATH and its
	// language's toolchain names (grader.go); the grader gets no other.
	TestEnv []string `json:"test_env,omitempty"`

	// FoldCase (shared_people): the question says two author emails that differ only in
	// letter case are one person, the rule the truth already applies (it lower-cases every
	// email, truth.go). The original wording leaves it unsaid.
	FoldCase bool `json:"fold_case,omitempty"`
	// Supersedes is the id of an earlier task this one replaces with new wording. The old
	// task and its runs stay in the files and in the report, marked superseded; a run
	// of every task skips the superseded one unless it is named in -only.
	Supersedes string `json:"supersedes,omitempty"`
}

// SupersededBy maps each superseded task id to the task that replaces it.
func SupersededBy(ts []Task) map[string]string {
	m := map[string]string{}
	for _, t := range ts {
		if t.Supersedes != "" {
			m[t.Supersedes] = t.ID
		}
	}
	return m
}

// Pins are every repository of the task, the first being Repo itself.
func (t Task) Pins() []RepoAt {
	return append([]RepoAt{{Repo: t.Repo, RepoID: t.RepoID, Commit: t.Commit, Date: t.Date, NoMailmap: t.NoMailmap}}, t.With...)
}

// Short is the name a repository's clone goes by in a cross_repo task's folder: the last
// part of owner/name.
func (r RepoAt) Short() string { return path.Base(r.Repo) }

func (t Task) repoNames() string {
	var names []string
	for _, p := range t.Pins() {
		names = append(names, p.Repo)
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// Field is the answer's JSON field for the task's family: the first of Fields.
func (t Task) Field() string { return t.Fields()[0] }

// Fields are the answer's JSON fields; a lookup task may ask for two.
func (t Task) Fields() []string {
	if t.Family == Lookup {
		return lookupFields(t.Kind)
	}
	if t.Family == Cross && t.Kind == SharedPeople {
		return []string{"count"}
	}
	switch t.Family {
	case Hard:
		return hardFields(t.Kind)
	case HeldOut:
		return heldFields(t.Kind)
	}
	return []string{t.field()}
}

func (t Task) field() string {
	switch t.Family {
	case Ownership, Cross:
		return "author"
	case BlastRadius, HotSpot:
		return "file"
	default:
		return "commit"
	}
}

// Question is the task's question in one plain sentence: what the prompt asks and what
// the site shows next to each task's results.
func (t Task) Question() string {
	switch t.Family {
	case Ownership:
		if t.Kind == ByLines {
			return fmt.Sprintf("Who is the author of the most lines of the file %s as it is at that commit, by git blame?", t.Path)
		}
		return fmt.Sprintf("Who authored the most non-merge commits that change the file %s?", t.Path)
	case BlastRadius:
		return fmt.Sprintf("Of the non-merge commits that change the file %s, which other file is changed in the most of them?", t.Path)
	case Regression:
		return fmt.Sprintf("Which commit first added the line \u201c%s\u201d to the file %s?", t.Text, t.Path)
	case SecurityFix:
		return fmt.Sprintf("Which commit fixed %s?", t.Text)
	case HotSpot:
		return fmt.Sprintf("Which file was changed by the most non-merge commits committed from %s up to %s?", t.Since, t.Until)
	case Lookup:
		q, _, _ := strings.Cut(lookupQuestion(t), "\n")
		return q
	case Hard, HeldOut:
		q, _, _ := strings.Cut(t.setQuestion(), "\n")
		return q
	case Fix:
		q, _, _ := strings.Cut(t.Text, "\n")
		return q
	case Cross:
		if t.Kind == SharedPeople {
			q := fmt.Sprintf("How many people authored at least one non-merge commit in each of the repositories %s?", t.repoNames())
			if t.FoldCase {
				q += " Count two author emails that differ only in letter case as the same person."
			}
			return q
		}
		return fmt.Sprintf("Of the people who authored at least one non-merge commit in each of the repositories %s, who authored the most non-merge commits in all of them together?", t.repoNames())
	}
	return ""
}

// setQuestion is the hard or held-out question, then a newline and how to answer.
func (t Task) setQuestion() string {
	if t.Family == Hard {
		return hardQuestion(t)
	}
	return heldQuestion(t)
}

// Prompt is what every arm is asked, word for word: the pin, the Question, and how to answer.
func (t Task) Prompt() string {
	if t.Family == Fix {
		return t.Text
	}
	var b strings.Builder
	if len(t.With) > 0 {
		b.WriteString("Repositories:")
		for _, p := range t.Pins() {
			_, _ = fmt.Fprintf(&b, "\n- %s, as of commit %s (committed %s); a clone, if you have one, is the folder %s", p.Repo, p.Commit, p.Date, p.Short())
			if p.NoMailmap {
				b.WriteString("; it has no .mailmap")
			}
		}
		b.WriteString("\nCount nothing newer than each commit. Tell people apart by author email, after a repository's own .mailmap where it has one.\n\n")
	} else {
		_, _ = fmt.Fprintf(&b, "Repository: %s. Answer as of commit %s (committed %s): count nothing newer than that commit.\n\n", t.Repo, t.Commit, t.Date)
	}
	b.WriteString(t.Question())
	switch t.Family {
	case Ownership, Cross:
		if t.Family == Cross && t.Kind == SharedPeople {
			b.WriteString("\nGive the number.\n")
			break
		}
		b.WriteString("\nGive the author's name or email.\n")
	case BlastRadius, HotSpot:
		b.WriteString("\nGive its path from the repository root.\n")
	case Regression:
		// The line again on its own, exactly, since a line of code reads badly inside quotes.
		_, _ = fmt.Fprintf(&b, "\nThe line, exactly as it is in the file:\n\n    %s\n\nGive the commit id.\n", t.Text)
	case SecurityFix:
		_, _ = fmt.Fprintf(&b, " Any commit in that history whose message names %s counts.\nGive the commit id.\n", t.Text)
	case Lookup:
		_, rest, _ := strings.Cut(lookupQuestion(t), "\n")
		b.WriteString("\n" + rest)
	case Hard, HeldOut:
		_, rest, _ := strings.Cut(t.setQuestion(), "\n")
		b.WriteString("\n" + rest)
	}
	keys := make([]string, 0, len(t.Fields()))
	for _, f := range t.Fields() {
		keys = append(keys, fmt.Sprintf("%q: \"...\"", f))
	}
	_, _ = fmt.Fprintf(&b, "\nEnd your reply with one line and nothing after it:\nANSWER: {%s}\n", strings.Join(keys, ", "))
	return b.String()
}

// tasks.json is what make writes; lookup.json is picked by hand (lookup.go) and kept
// apart, so a new make does not drop it.
//
//go:embed tasks.json
var embedded []byte

//go:embed lookup.json
var embeddedLookup []byte

// cross.json is what make -cross writes: the questions that need several repositories.
//
//go:embed cross.json
var embeddedCross []byte

// hard.json and heldout.json are picked by hand (hard.go) and checked by `bench history check`.
//
//go:embed hard.json
var embeddedHard []byte

//go:embed heldout.json
var embeddedHeldOut []byte

// fix.json is picked by hand (fix.go): real upstream fixes graded by their tests.
//
//go:embed fix.json
var embeddedFix []byte

// LoadTasks reads tasks from a file, or the embedded sets when path is empty.
func LoadTasks(path string) ([]Task, error) {
	raws := [][]byte{embedded, embeddedLookup, embeddedCross, embeddedHard, embeddedHeldOut, embeddedFix}
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		raws = [][]byte{raw}
	}
	var ts []Task
	for _, raw := range raws {
		var part []Task
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&part); err != nil {
			return nil, fmt.Errorf("tasks: %w", err)
		}
		ts = append(ts, part...)
	}
	seen := map[string]bool{}
	for _, t := range ts {
		if t.ID == "" || seen[t.ID] {
			return nil, fmt.Errorf("tasks: empty or repeated id %q", t.ID)
		}
		seen[t.ID] = true
		if err := t.validate(); err != nil {
			return nil, fmt.Errorf("tasks: %s: %w", t.ID, err)
		}
	}
	return ts, nil
}

// validate checks the fields of a task that reach a command line or a path: the lake's
// mirror is git/<repo_id>.git, a fix task runs git on its two commits and copies its test
// files under a clone. A tasks file is a program (test_cmd runs in bash), but a wrong or
// hostile value must not become an option or leave the folder it is meant for.
func (t Task) validate() error {
	if t.RepoID != "" && (strings.ContainsAny(t.RepoID, `/\`) || t.RepoID == "." || t.RepoID == ".." || strings.HasPrefix(t.RepoID, "-")) {
		return fmt.Errorf("repo_id %q is not a plain name", t.RepoID)
	}
	if t.Family != Fix {
		return nil
	}
	for name, v := range map[string]string{"commit": t.Commit, "fix": t.Fix} {
		if _, _, err := git.ParseOID(v); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	for _, p := range t.Tests {
		if !fs.ValidPath(p) || p == "." {
			return fmt.Errorf("test file %q is not a path inside the repository", p)
		}
	}
	return nil
}

// selectTasks keeps the tasks whose id or family is in only; empty keeps all. A superseded
// task is kept only when only names its id: a new run asks the reworded question instead.
func selectTasks(ts []Task, only []string) []Task {
	keep := map[string]bool{}
	for _, o := range only {
		keep[o] = true
	}
	old := SupersededBy(ts)
	var out []Task
	for _, t := range ts {
		switch {
		case old[t.ID] != "" && !keep[t.ID]:
		case t.Family == Fix && !keep[t.ID] && !keep[Fix]: // needs toolchains and edits the clone: only when named
		case len(only) == 0 || keep[t.ID] || keep[t.Family]:
			out = append(out, t)
		}
	}
	return out
}
