package history

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The checker. It runs plain git against the lake's mirror and shares no code with ahto's
// own git reading (src/git, src/source), so the truth cannot inherit ahto's bugs.

// mirror is a lake mirror read at one commit.
type mirror struct {
	dir    string // <lake>/git/<id>.git
	commit string
}

func mirrorOf(lake string, t Task) mirror {
	return mirror{dir: filepath.Join(lake, "git", t.RepoID+".git"), commit: t.Commit}
}

// git runs git on the mirror, with the commit's .mailmap (a bare mirror has no HEAD to
// find one by itself) and paths printed as they are.
func (m mirror) git(ctx context.Context, args ...string) ([]byte, error) {
	full := append([]string{"-C", m.dir, "-c", "mailmap.blob=" + m.commit + ":.mailmap", "-c", "core.quotepath=off"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...) //nolint:gosec // git with arguments the bench builds
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// Truth is what a task accepts.
type Truth struct {
	Accept []string `json:"accept"` // answers that pass, lower case; for commits, full ids
	Count  int      `json:"count"`  // the winner's count (commits, lines or co-changes)
	Next   int      `json:"next"`   // the runner-up's count, for the margin
}

// ErrNoTruth is a task git cannot answer, such as a path that is not at the commit.
var ErrNoTruth = errors.New("no truth")

// TruthOf computes a task's truth.
func TruthOf(ctx context.Context, lake string, t Task) (Truth, error) {
	m := mirrorOf(lake, t)
	switch t.Family {
	case Ownership:
		return m.ownership(ctx, t.Path, t.Kind)
	case BlastRadius:
		return m.blastRadius(ctx, t.Path)
	case Regression:
		return m.regression(ctx, t.Path, t.Text)
	case SecurityFix:
		return m.securityFix(ctx, t.Text)
	case HotSpot:
		return m.hotSpot(ctx, t.Since, t.Until)
	}
	return Truth{}, fmt.Errorf("unknown family %q", t.Family)
}

// person is one author's names and emails, keyed by the mailmapped email.
type person struct {
	key   string
	names map[string]bool
}

// people reads the authors of a file's commits: mailmapped email to every name and email
// it was written as, and raw email to mailmapped email.
func (m mirror) people(ctx context.Context, path string) (map[string]*person, map[string]string, []string, error) {
	out, err := m.git(ctx, "log", "--no-merges", "--format=%aE%x00%aN%x00%ae%x00%an", m.commit, "--", path)
	if err != nil {
		return nil, nil, nil, err
	}
	byKey, alias := map[string]*person{}, map[string]string{}
	var order []string // one key per commit, newest first
	for _, line := range lines(out) {
		f := strings.Split(line, "\x00")
		if len(f) != 4 {
			continue
		}
		key := strings.ToLower(f[0])
		p := byKey[key]
		if p == nil {
			p = &person{key: key, names: map[string]bool{}}
			byKey[key] = p
		}
		for _, v := range f {
			if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
				p.names[v] = true
			}
		}
		alias[strings.ToLower(f[2])] = key
		alias[key] = key
		order = append(order, key)
	}
	return byKey, alias, order, nil
}

func (m mirror) ownership(ctx context.Context, path, kind string) (Truth, error) {
	byKey, alias, order, err := m.people(ctx, path)
	if err != nil {
		return Truth{}, err
	}
	if len(order) == 0 {
		return Truth{}, ErrNoTruth
	}
	counts := map[string]int{}
	blamed := map[string]map[string]bool{} // a key the log did not name, to the names blame gave it
	if kind == ByLines {
		out, err := m.git(ctx, "blame", "--line-porcelain", m.commit, "--", path)
		if err != nil {
			return Truth{}, err
		}
		name := ""
		for _, line := range lines(out) {
			if v, ok := strings.CutPrefix(line, "author "); ok {
				name = strings.ToLower(strings.TrimSpace(v))
				continue
			}
			mail, ok := strings.CutPrefix(line, "author-mail ")
			if !ok {
				continue
			}
			mail = strings.ToLower(strings.Trim(mail, "<>"))
			if k, ok := alias[mail]; ok {
				mail = k
			}
			counts[mail]++
			if byKey[mail] == nil && name != "" {
				if blamed[mail] == nil {
					blamed[mail] = map[string]bool{}
				}
				blamed[mail][name] = true
			}
		}
	} else {
		for _, k := range order {
			counts[k]++
		}
	}
	top, n, next := winners(counts)
	tr := Truth{Count: n, Next: next}
	for _, k := range top {
		if p := byKey[k]; p != nil {
			for v := range p.names {
				tr.Accept = append(tr.Accept, v)
			}
		} else {
			tr.Accept = append(tr.Accept, k)
			for v := range blamed[k] {
				tr.Accept = append(tr.Accept, v)
			}
		}
	}
	sort.Strings(tr.Accept)
	return tr, nil
}

func (m mirror) blastRadius(ctx context.Context, path string) (Truth, error) {
	out, err := m.git(ctx, "log", "--no-merges", "--full-diff", "--name-only", "--format=format:@", m.commit, "--", path)
	if err != nil {
		return Truth{}, err
	}
	counts := map[string]int{}
	for _, line := range lines(out) {
		if line != "@" && line != path {
			counts[line]++
		}
	}
	return pathTruth(counts)
}

func (m mirror) regression(ctx context.Context, path, text string) (Truth, error) {
	out, err := m.git(ctx, "log", "--reverse", "--format=%H", "-S", text, m.commit, "--", path)
	if err != nil {
		return Truth{}, err
	}
	ids := lines(out)
	if len(ids) == 0 {
		return Truth{}, ErrNoTruth
	}
	return Truth{Accept: ids[:1], Count: len(ids)}, nil
}

func (m mirror) securityFix(ctx context.Context, cve string) (Truth, error) {
	out, err := m.git(ctx, "log", "-F", "-i", "--grep="+cve, "--format=%H", m.commit)
	if err != nil {
		return Truth{}, err
	}
	ids := lines(out)
	if len(ids) == 0 {
		return Truth{}, ErrNoTruth
	}
	sort.Strings(ids)
	return Truth{Accept: ids, Count: len(ids)}, nil
}

func (m mirror) hotSpot(ctx context.Context, since, until string) (Truth, error) {
	out, err := m.git(ctx, "log", "--no-merges", "--name-only", "--format=", "--since="+since, "--until="+until, m.commit)
	if err != nil {
		return Truth{}, err
	}
	counts := map[string]int{}
	for _, line := range lines(out) {
		counts[line]++
	}
	return pathTruth(counts)
}

func pathTruth(counts map[string]int) (Truth, error) {
	top, n, next := winners(counts)
	if len(top) == 0 {
		return Truth{}, ErrNoTruth
	}
	return Truth{Accept: top, Count: n, Next: next}, nil
}

// winners are the keys with the highest count, that count and the next highest.
func winners(counts map[string]int) (top []string, n, next int) {
	for k, c := range counts {
		switch {
		case c > n:
			next, n, top = n, c, []string{k}
		case c == n:
			top = append(top, k)
		case c > next:
			next = c
		}
	}
	sort.Strings(top)
	return top, n, next
}

func lines(b []byte) []string {
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		if s := strings.TrimRight(sc.Text(), "\r"); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Grade is one answer, graded.
type Grade struct {
	Answer string `json:"answer"` // what the reply's ANSWER line gave; empty when it had none
	Pass   bool   `json:"pass"`
}

var answerLine = regexp.MustCompile(`(?m)^\s*\**ANSWER:?\**:?\s*(\{.*\})\s*$`)

// GradeReply reads the last ANSWER line of a reply and grades it against the truth.
func GradeReply(t Task, tr Truth, reply string) Grade {
	all := answerLine.FindAllStringSubmatch(reply, -1)
	if len(all) == 0 {
		return Grade{}
	}
	var obj map[string]any
	if json.Unmarshal([]byte(all[len(all)-1][1]), &obj) != nil {
		return Grade{}
	}
	v, _ := obj[t.Field()].(string)
	return Grade{Answer: v, Pass: Accepts(t, tr, v)}
}

var angled = regexp.MustCompile(`^(.*?)\s*<([^>]*)>\s*$`)

// Accepts says whether an answer passes.
func Accepts(t Task, tr Truth, answer string) bool {
	a := strings.ToLower(strings.TrimSpace(answer))
	if a == "" {
		return false
	}
	switch t.Field() {
	case "commit":
		if len(a) < 7 || len(a) > 40 {
			return false
		}
		for _, id := range tr.Accept {
			if strings.HasPrefix(id, a) {
				return true
			}
		}
		return false
	case "file":
		a = strings.TrimPrefix(strings.TrimPrefix(a, "./"), "/")
		for _, p := range tr.Accept {
			if strings.ToLower(p) == a {
				return true
			}
		}
		return false
	}
	cands := []string{a}
	if m := angled.FindStringSubmatch(a); m != nil {
		cands = []string{strings.TrimSpace(m[1]), m[2]}
	}
	for _, c := range cands {
		for _, v := range tr.Accept {
			if c != "" && c == v {
				return true
			}
		}
	}
	return false
}
