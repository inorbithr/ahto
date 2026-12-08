package history

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"strconv"
	"strings"
)

// Two question sets added on 2026-12-07, written and checked but not yet run (Study 0009,
// "Hard and held-out sets"). Both are graded by plain git at a pin, like the rest.
//
//   - hard (hard.json): questions an agent with only git and a shell needs about ten turns
//     for: the callers of a function by transitive closure, the commit that first brought a
//     string into the repository wherever it lived, who to ask about a directory by recent
//     commits, and which directory changes most with another.
//   - held_out (heldout.json): questions a developer asks of a repository, written before
//     the author read ahto's tool or function lists, on repositories the bench had not used.
//     They are reported on their own and never used to tune ahto's tools.
const (
	Hard    = "hard"
	HeldOut = "held_out"
)

// Kinds of hard task.
const (
	Impact     = "impact"     // how many functions reach a function by calls, at any depth
	Introduced = "introduced" // which commit first brought a string into the repository
	WhoToAsk   = "who_to_ask" // who authored the most commits to a path since a date
	CoChange   = "co_change"  // which directory changes in the most commits that change a directory
)

// HardKinds in report order.
var HardKinds = []string{Impact, Introduced, WhoToAsk, CoChange}

// Kinds of held-out task.
const (
	CommitCount  = "commit_count"       // how many commits changed a file
	FileAdded    = "file_added"         // which commit first added a file
	FileDeleted  = "file_deleted"       // which commit deleted a file
	LastAuthor   = "last_author"        // who last changed a file
	LineAuthor   = "line_author"        // who wrote a line, by blame
	ContribSince = "contributors_since" // how many people committed since a date
	TopFileIn    = "top_file_in"        // which file of a directory changed most since a date
	FirstPath    = "first_path"         // where a file was first created, following renames
	MessageFind  = "message_find"       // which commit's message holds a phrase
	DepAdded     = "dep_added"          // which commit first named a dependency in a manifest
)

// HeldKinds in report order.
var HeldKinds = []string{CommitCount, FileAdded, FileDeleted, LastAuthor, LineAuthor, ContribSince, TopFileIn, FirstPath, MessageFind, DepAdded}

// whoRule is the identity rule every author question states.
const whoRule = "People are told apart by author email, after the repository's .mailmap where it has one. " +
	"Give the person's name or email."

func hardFields(kind string) []string {
	switch kind {
	case Impact:
		return []string{"count"}
	case WhoToAsk:
		return []string{"author"}
	case CoChange:
		return []string{"dir"}
	}
	return []string{"commit"} // introduced
}

func heldFields(kind string) []string {
	switch kind {
	case CommitCount, ContribSince:
		return []string{"count"}
	case LastAuthor, LineAuthor:
		return []string{"author"}
	case TopFileIn, FirstPath:
		return []string{"file"}
	}
	return []string{"commit"} // file_added, file_deleted, message_find, dep_added
}

// hardQuestion is a hard task's question and, after a newline, how to answer.
func hardQuestion(t Task) string {
	switch t.Kind {
	case Impact:
		return fmt.Sprintf("If the function %s in the package directory %s were changed, how many functions and methods of that "+
			"package would be affected: those that call it, and those that call them, and so on? Look only at the .go files "+
			"directly in that directory, not its _test.go files and not its subdirectories, whatever their build tags. "+
			"Go by name: a call f(...) or x.f(...) is a call to every function or method of the package named f, and a call "+
			"inside a function literal belongs to the function that holds it. Do not count %s itself.\nGive the number.\n", t.Text, t.Path, t.Text)
	case Introduced:
		return fmt.Sprintf("Which commit first added the text %q to the repository, in any file? Count the first commit, oldest "+
			"first, in which the number of occurrences of that text in a file went up; a later move of the text to another "+
			"file does not count.\nGive the commit id.\n", t.Text)
	case WhoToAsk:
		return fmt.Sprintf("Who is the best person to ask about the directory %s: who authored the most non-merge commits that "+
			"change files under it, from %s up to that commit, by committer date? %s\n", t.Path, t.Since, whoRule)
	case CoChange:
		return fmt.Sprintf("Of the non-merge commits that change files under the directory %s and change at most %d files in all, "+
			"which other directory (the folder that holds a changed file, outside %s) is changed in the most of them? Count "+
			"a directory once per commit.\nGive its path from the repository root, with no trailing slash.\n", t.Path, t.Max, t.Path)
	}
	return ""
}

// heldQuestion is a held-out task's question and, after a newline, how to answer.
func heldQuestion(t Task) string {
	switch t.Kind {
	case CommitCount:
		return fmt.Sprintf("How many non-merge commits changed the file %s, at that path? Do not follow renames.\nGive the number.\n", t.Path)
	case FileAdded:
		return fmt.Sprintf("Which commit first created the file %s?\nGive the commit id.\n", t.Path)
	case FileDeleted:
		return fmt.Sprintf("The file %s no longer exists at that commit. Which commit deleted it? If it was deleted more than once, "+
			"give the most recent deletion.\nGive the commit id.\n", t.Path)
	case LastAuthor:
		return fmt.Sprintf("Who authored the most recent non-merge commit that changed the file %s? %s\n", t.Path, whoRule)
	case LineAuthor:
		return fmt.Sprintf("Who wrote line %d of the file %s as it is at that commit, by git blame? %s\n", t.Line, t.Path, whoRule)
	case ContribSince:
		return fmt.Sprintf("How many different people authored at least one non-merge commit committed from %s up to that commit? "+
			"People are told apart by author email, after the repository's .mailmap where it has one.\nGive the number.\n", t.Since)
	case TopFileIn:
		return fmt.Sprintf("Which file under the directory %s was changed by the most non-merge commits committed from %s up to "+
			"that commit?\nGive its path from the repository root.\n", t.Path, t.Since)
	case FirstPath:
		return fmt.Sprintf("The file %s was created under another path and renamed since. What was its path when it was first "+
			"created?\nGive the path from the repository root.\n", t.Path)
	case MessageFind:
		return fmt.Sprintf("Which commit has the phrase %q in its message? Ignore case.\nGive the commit id.\n", t.Text)
	case DepAdded:
		return fmt.Sprintf("Which commit first added the dependency %s to %s?\nGive the commit id.\n", t.Text, t.Path)
	}
	return ""
}

// hardTruth computes a hard task's truth.
func (m mirror) hardTruth(ctx context.Context, t Task) (Truth, error) {
	switch t.Kind {
	case Impact:
		return m.impact(ctx, t.Path, t.Text)
	case Introduced:
		return m.introduced(ctx, t.Text)
	case WhoToAsk:
		return m.topPeople(ctx, t.Path, t.Since)
	case CoChange:
		return m.coChange(ctx, t.Path, t.Max)
	}
	return Truth{}, fmt.Errorf("unknown hard kind %q", t.Kind)
}

// heldTruth computes a held-out task's truth; most kinds are the bench's existing truths
// (firstAdded, securityFix, regression) under a question written on its own.
func (m mirror) heldTruth(ctx context.Context, t Task) (Truth, error) {
	switch t.Kind {
	case CommitCount:
		out, err := m.git(ctx, "log", "--no-merges", "--format=%H", m.commit, "--", t.Path)
		if err != nil {
			return Truth{}, err
		}
		n := len(lines(out))
		if n == 0 {
			return Truth{}, ErrNoTruth
		}
		return Truth{Accept: []string{strconv.Itoa(n)}, Count: n}, nil
	case FileAdded:
		return m.firstAdded(ctx, t.Path)
	case FileDeleted:
		out, err := m.git(ctx, "log", "--no-renames", "--diff-filter=D", "--format=%H", m.commit, "--", t.Path)
		if err != nil {
			return Truth{}, err
		}
		ids := lines(out)
		if len(ids) == 0 {
			return Truth{}, ErrNoTruth
		}
		return Truth{Accept: ids[:1], Count: len(ids)}, nil
	case LastAuthor:
		byKey, _, order, err := m.people(ctx, t.Path)
		if err != nil || len(order) == 0 {
			return Truth{}, errors.Join(ErrNoTruth, err)
		}
		return peopleTruth(byKey, nil, map[string]int{order[0]: 1}), nil
	case LineAuthor:
		return m.lineAuthor(ctx, t.Path, t.Line)
	case ContribSince:
		_, _, order, err := m.peopleArgs(ctx, "", "--since="+t.Since)
		if err != nil || len(order) == 0 {
			return Truth{}, errors.Join(ErrNoTruth, err)
		}
		seen := map[string]bool{}
		for _, k := range order {
			seen[k] = true
		}
		return Truth{Accept: []string{strconv.Itoa(len(seen))}, Count: len(seen)}, nil
	case TopFileIn:
		out, err := m.git(ctx, "log", "--no-merges", "--name-only", "--format=", "--since="+t.Since, m.commit, "--", t.Path)
		if err != nil {
			return Truth{}, err
		}
		counts := map[string]int{}
		for _, line := range lines(out) {
			counts[line]++
		}
		return pathTruth(counts)
	case FirstPath:
		out, err := m.git(ctx, "log", "--follow", "--diff-filter=A", "--name-only", "--format=", m.commit, "--", t.Path)
		if err != nil {
			return Truth{}, err
		}
		ps := lines(out)
		if len(ps) == 0 || ps[len(ps)-1] == t.Path {
			return Truth{}, fmt.Errorf("%w: %s was never renamed", ErrNoTruth, t.Path)
		}
		return Truth{Accept: ps[len(ps)-1:], Count: len(ps)}, nil
	case MessageFind:
		return m.securityFix(ctx, t.Text)
	case DepAdded:
		return m.regression(ctx, t.Path, t.Text)
	}
	return Truth{}, fmt.Errorf("unknown held-out kind %q", t.Kind)
}

// introduced is the oldest commit after which some file holds more occurrences of the
// text than before, renames not detected.
func (m mirror) introduced(ctx context.Context, text string) (Truth, error) {
	out, err := m.git(ctx, "log", "--reverse", "--no-renames", "--format=%H", "-S", text, m.commit)
	if err != nil {
		return Truth{}, err
	}
	ids := lines(out)
	if len(ids) == 0 {
		return Truth{}, ErrNoTruth
	}
	return Truth{Accept: ids[:1], Count: len(ids)}, nil
}

// topPeople is the author with the most non-merge commits that change a path since a date
// (by committer date), the margin to the next in Next.
func (m mirror) topPeople(ctx context.Context, p, since string) (Truth, error) {
	byKey, _, order, err := m.peopleArgs(ctx, p, "--since="+since)
	if err != nil || len(order) == 0 {
		return Truth{}, errors.Join(ErrNoTruth, err)
	}
	counts := map[string]int{}
	for _, k := range order {
		counts[k]++
	}
	return peopleTruth(byKey, nil, counts), nil
}

// coChange counts, over the non-merge commits that change files under dir and at most max
// files in all, each other directory once per commit.
func (m mirror) coChange(ctx context.Context, dir string, maxFiles int) (Truth, error) {
	out, err := m.git(ctx, "log", "--no-merges", "--full-diff", "--name-only", "--format=format:@", m.commit, "--", dir)
	if err != nil {
		return Truth{}, err
	}
	counts := map[string]int{}
	flush := func(files []string) {
		if len(files) == 0 || len(files) > maxFiles {
			return
		}
		seen := map[string]bool{}
		for _, f := range files {
			if d := path.Dir(f); d != strings.TrimSuffix(dir, "/") && !strings.HasPrefix(d+"/", strings.TrimSuffix(dir, "/")+"/") && !seen[d] {
				seen[d] = true
				counts[d]++
			}
		}
	}
	var files []string
	for _, line := range lines(out) {
		if line == "@" {
			flush(files)
			files = nil
			continue
		}
		files = append(files, line)
	}
	flush(files)
	return pathTruth(counts)
}

// lineAuthor is who blame gives line n of a file, told apart as ownership does.
func (m mirror) lineAuthor(ctx context.Context, p string, n int) (Truth, error) {
	byKey, alias, _, err := m.people(ctx, p)
	if err != nil {
		return Truth{}, err
	}
	out, err := m.git(ctx, "blame", "--line-porcelain", "-L", fmt.Sprintf("%d,%d", n, n), m.commit, "--", p)
	if err != nil {
		return Truth{}, err
	}
	name, mail := "", ""
	for _, line := range lines(out) {
		if v, ok := strings.CutPrefix(line, "author "); ok {
			name = strings.ToLower(strings.TrimSpace(v))
		}
		if v, ok := strings.CutPrefix(line, "author-mail "); ok {
			mail = strings.ToLower(strings.Trim(v, "<>"))
		}
	}
	if mail == "" {
		return Truth{}, ErrNoTruth
	}
	if k, ok := alias[mail]; ok {
		mail = k
	}
	var blamed map[string]map[string]bool
	if byKey[mail] == nil {
		blamed = map[string]map[string]bool{mail: {name: true}}
	}
	return peopleTruth(byKey, blamed, map[string]int{mail: 1}), nil
}

// goDecl is a function or method of a package: its name and the names it calls.
type goDecl struct {
	name  string
	calls map[string]bool
}

// goDecls reads the functions and methods of the non-test .go files directly in a directory.
func (m mirror) goDecls(ctx context.Context, dir string) ([]goDecl, error) {
	out, err := m.git(ctx, "ls-tree", "--name-only", m.commit, strings.TrimSuffix(dir, "/")+"/")
	if err != nil {
		return nil, err
	}
	var decls []goDecl
	fset := token.NewFileSet()
	for _, f := range lines(out) {
		if !strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := m.git(ctx, "show", m.commit+":"+f)
		if err != nil {
			return nil, err
		}
		file, err := parser.ParseFile(fset, f, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, d := range file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			calls := map[string]bool{}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					if name := calleeName(c.Fun); name != "" {
						calls[name] = true
					}
				}
				return true
			})
			decls = append(decls, goDecl{name: fd.Name.Name, calls: calls})
		}
	}
	return decls, nil
}

// impact counts the functions that reach a function by calls, by name, in the non-test .go
// files directly in a directory.
func (m mirror) impact(ctx context.Context, dir, target string) (Truth, error) {
	decls, err := m.goDecls(ctx, dir)
	if err != nil {
		return Truth{}, err
	}
	n, err := reachedBy(decls, target)
	if err != nil {
		return Truth{}, fmt.Errorf("%w: %s in %s: %w", ErrNoTruth, target, dir, err)
	}
	return Truth{Accept: []string{strconv.Itoa(n)}, Count: n}, nil
}

// reachedBy is how many functions reach target by calls, target itself not counted. It
// errors when a name it must follow is declared other than once, since a by-name count
// would then rest on a reading no question can pin down.
func reachedBy(decls []goDecl, target string) (int, error) {
	declared := map[string]int{}
	for _, d := range decls {
		declared[d.name]++
	}
	if declared[target] != 1 {
		return 0, fmt.Errorf("declared %d times", declared[target])
	}
	reached := map[string]bool{target: true}
	queue := []string{target}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, d := range decls {
			if d.calls[cur] && !reached[d.name] {
				if declared[d.name] != 1 {
					return 0, fmt.Errorf("%s, which reaches it, is declared %d times", d.name, declared[d.name])
				}
				reached[d.name] = true
				queue = append(queue, d.name)
			}
		}
	}
	if len(reached) == 1 {
		return 0, errors.New("no function reaches it")
	}
	return len(reached) - 1, nil
}

// calleeName is the name a call expression calls: f in f(...), f[T](...) and x.f(...).
func calleeName(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	case *ast.ParenExpr:
		return calleeName(e.X)
	case *ast.IndexExpr:
		return calleeName(e.X)
	case *ast.IndexListExpr:
		return calleeName(e.X)
	}
	return ""
}
