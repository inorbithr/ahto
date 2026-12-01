package history

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Families of task.
const (
	Ownership   = "ownership"    // who wrote most of a file
	BlastRadius = "blast_radius" // which file changes most often with a file
	Regression  = "regression"   // which commit first added a line
	SecurityFix = "security_fix" // which commit names a CVE
	HotSpot     = "hot_spot"     // which file changed most in a window
	Lookup      = "lookup"       // Study 0009's first test: one fact a grep or a git log finds
)

// Families in report order.
var Families = []string{Ownership, BlastRadius, Regression, SecurityFix, HotSpot, Lookup}

// Kinds of ownership task.
const (
	ByCommits = "commits" // most non-merge commits that change the file
	ByLines   = "lines"   // most lines of the file at the commit, by blame
)

// Task is one question, pinned to a commit of one repository.
type Task struct {
	ID     string `json:"id"`
	Family string `json:"family"`
	Kind   string `json:"kind,omitempty"` // ownership: commits or lines; lookup: the question (lookup.go)

	Repo   string `json:"repo"`    // owner/name, as the prompt says it
	RepoID string `json:"repo_id"` // the lake's id: the mirror is git/<id>.git
	Commit string `json:"commit"`  // the pin
	Date   string `json:"date"`    // the pin's committer date, RFC 3339

	Path  string `json:"path,omitempty"`  // the file asked about (lookup: a file or a directory)
	Text  string `json:"text,omitempty"`  // regression: the line; security_fix: the CVE id; lookup: a name
	Since string `json:"since,omitempty"` // hot_spot: the window, committer dates, RFC 3339
	Until string `json:"until,omitempty"`
	Last  int    `json:"last,omitempty"` // lookup recent_hot: the last N non-merge commits
}

// Field is the answer's JSON field for the task's family: the first of Fields.
func (t Task) Field() string { return t.Fields()[0] }

// Fields are the answer's JSON fields; a lookup task may ask for two.
func (t Task) Fields() []string {
	if t.Family == Lookup {
		return lookupFields(t.Kind)
	}
	return []string{t.field()}
}

func (t Task) field() string {
	switch t.Family {
	case Ownership:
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
	}
	return ""
}

// Prompt is what every arm is asked, word for word: the pin, the Question, and how to answer.
func (t Task) Prompt() string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Repository: %s. Answer as of commit %s (committed %s): count nothing newer than that commit.\n\n", t.Repo, t.Commit, t.Date)
	b.WriteString(t.Question())
	switch t.Family {
	case Ownership:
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

// LoadTasks reads tasks from a file, or the embedded sets when path is empty.
func LoadTasks(path string) ([]Task, error) {
	raws := [][]byte{embedded, embeddedLookup}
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
	}
	return ts, nil
}

// selectTasks keeps the tasks whose id or family is in only; empty keeps all.
func selectTasks(ts []Task, only []string) []Task {
	if len(only) == 0 {
		return ts
	}
	keep := map[string]bool{}
	for _, o := range only {
		keep[o] = true
	}
	var out []Task
	for _, t := range ts {
		if keep[t.ID] || keep[t.Family] {
			out = append(out, t)
		}
	}
	return out
}
