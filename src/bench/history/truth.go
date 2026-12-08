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
	"slices"
	"sort"
	"strconv"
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
	return m.gitIn(ctx, "", args...)
}

// gitIn is git with stdin, such as the object names cat-file --batch reads.
func (m mirror) gitIn(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	full := append([]string{"-C", m.dir, "-c", "mailmap.blob=" + m.commit + ":.mailmap", "-c", "core.quotepath=off"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...) //nolint:gosec // git with arguments the bench builds
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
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
	// Also is what each of a task's other fields accepts (Task.Fields after the first).
	Also map[string][]string `json:"also,omitempty"`
}

// accepts is what one field of the answer accepts.
func (tr Truth) accepts(t Task, field string) []string {
	if field == t.Field() {
		return tr.Accept
	}
	return tr.Also[field]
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
	case Lookup:
		return m.lookup(ctx, t)
	case Cross:
		return crossTruth(ctx, lake, t)
	case Hard:
		return m.hardTruth(ctx, t)
	case HeldOut:
		return m.heldTruth(ctx, t)
	case Fix:
		return Truth{}, nil // graded by running the fix commit's tests (fix.go)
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
	return m.peopleArgs(ctx, path)
}

// peopleArgs is people with more git log arguments, such as --since=.
func (m mirror) peopleArgs(ctx context.Context, path string, extra ...string) (map[string]*person, map[string]string, []string, error) {
	args := append([]string{"log", "--no-merges", "--format=%aE%x00%aN%x00%ae%x00%an"}, extra...)
	args = append(args, m.commit)
	if path != "" { // no path: the whole history
		args = append(args, "--", path)
	}
	out, err := m.git(ctx, args...)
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
	return peopleTruth(byKey, blamed, counts), nil
}

// peopleTruth accepts the names and emails of the people with the highest count: those the
// log named (byKey) and, for a key it did not name, the names blame gave it.
func peopleTruth(byKey map[string]*person, blamed map[string]map[string]bool, counts map[string]int) Truth {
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
	return tr
}

// crossTruth reads every repository of a cross_repo task with plain git, each at its own
// pin and with its own .mailmap, and keeps the people who authored a non-merge commit in all
// of them: the same mailmapped email in each.
func crossTruth(ctx context.Context, lake string, t Task) (Truth, error) {
	total := map[string]int{}      // shared email to commits in every repository
	seen := map[string]int{}       // email to the repositories it authored in
	names := map[string][]string{} // email to every name and email it wrote as
	pins := t.Pins()
	for _, p := range pins {
		m := mirrorOf(lake, Task{RepoID: p.RepoID, Commit: p.Commit})
		byKey, _, order, err := m.people(ctx, "")
		if err != nil {
			return Truth{}, fmt.Errorf("%s: %w", p.Repo, err)
		}
		for _, k := range order {
			total[k]++
		}
		for k, per := range byKey {
			seen[k]++
			for v := range per.names {
				names[k] = append(names[k], v)
			}
		}
	}
	shared := map[string]int{}
	for k, n := range seen {
		if n == len(pins) {
			shared[k] = total[k]
		}
	}
	if len(shared) == 0 {
		return Truth{}, ErrNoTruth
	}
	if t.Kind == SharedPeople {
		return Truth{Accept: []string{strconv.Itoa(len(shared))}, Count: len(shared)}, nil
	}
	top, n, next := winners(shared)
	tr := Truth{Count: n, Next: next}
	for _, k := range top {
		tr.Accept = append(tr.Accept, names[k]...)
	}
	sort.Strings(tr.Accept)
	tr.Accept = slices.Compact(tr.Accept)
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

// GradeReply reads the last ANSWER line of a reply and grades every field of it against
// the truth: a task with two fields passes when both do.
func GradeReply(t Task, tr Truth, reply string) Grade {
	all := answerLine.FindAllStringSubmatch(reply, -1)
	if len(all) == 0 {
		return Grade{}
	}
	var obj map[string]any
	if json.Unmarshal([]byte(all[len(all)-1][1]), &obj) != nil {
		return Grade{}
	}
	g := Grade{Pass: true}
	var got []string
	for _, f := range t.Fields() {
		v := answerValue(obj[f])
		got = append(got, v)
		g.Pass = g.Pass && acceptsField(f, tr.accepts(t, f), v)
	}
	g.Answer = strings.Join(got, "; ")
	return g
}

// answerValue is an answer field as text: a model may write a number as a JSON number.
func answerValue(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

var angled = regexp.MustCompile(`^(.*?)\s*<([^>]*)>\s*$`)

// Accepts says whether an answer to the task's first field passes.
func Accepts(t Task, tr Truth, answer string) bool {
	return acceptsField(t.Field(), tr.Accept, answer)
}

// number is an answer that is one whole number, digit groups allowed ("1,204", "52 lines").
var number = regexp.MustCompile(`^\D*?(\d[\d,_]*)\D*$`)

// acceptsField says whether an answer to one field passes.
func acceptsField(field string, accept []string, answer string) bool {
	a := strings.ToLower(strings.TrimSpace(answer))
	if a == "" {
		return false
	}
	switch field {
	case "commit":
		if len(a) < 7 || len(a) > 40 {
			return false
		}
		for _, id := range accept {
			if strings.HasPrefix(id, a) {
				return true
			}
		}
		return false
	case "dir": // a directory: no leading ./ or / and no trailing /
		a = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(a, "./"), "/"), "/")
		for _, p := range accept {
			if strings.ToLower(p) == a {
				return true
			}
		}
		return false
	case "file":
		a = strings.TrimPrefix(strings.TrimPrefix(a, "./"), "/")
		for _, p := range accept {
			if strings.ToLower(p) == a {
				return true
			}
		}
		return false
	case "count", "line", "files", "lines":
		m := number.FindStringSubmatch(a)
		if m == nil {
			return false
		}
		n, err := strconv.Atoi(strings.NewReplacer(",", "", "_", "").Replace(m[1]))
		return err == nil && slices.Contains(accept, strconv.Itoa(n))
	case "version":
		return slices.Contains(accept, strings.TrimPrefix(a, "v"))
	}
	cands := []string{a}
	if m := angled.FindStringSubmatch(a); m != nil {
		cands = []string{strings.TrimSpace(m[1]), m[2]}
	}
	for _, c := range cands {
		for _, v := range accept {
			if c != "" && c == v {
				return true
			}
		}
	}
	return false
}
