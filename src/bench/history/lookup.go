package history

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The lookup family is Study 0009's first test: eight kinds of question a grep or a git log
// answers in a step or two, asked of golang/go (Go) and tokio-rs/tokio (Rust). Its tasks are picked
// by hand (lookup.json), each with one clear answer at its pin, and checked with plain git
// like every other family.

// Kinds of lookup task, in Study 0009's order (T1 to T8).
const (
	Definition  = "definition"   // T1: the file and line that define a function
	RecentHot   = "recent_hot"   // T2: the file most of the last N commits change
	DirAuthor   = "dir_author"   // T3: who wrote most commits under a directory
	Methods     = "methods"      // T4: how many exported methods a type has
	FirstAdded  = "first_added"  // T5: the commit that first added a file
	PackageSize = "package_size" // T6: how many source files and lines a directory holds
	CallSites   = "call_sites"   // T7: how many times a function is called
	Requires    = "requires"     // T8: a go.mod's or Cargo.toml's direct requirements and one version
)

// Rust is a lookup task's Lang for a Rust repository; an empty Lang is Go.
const Rust = "rust"

// lang is what a lookup task's language changes: its source files, the keyword that starts
// a function, and the grep pattern of a free function's line.
type lang struct {
	rust bool
	ext  string // .go or .rs
	fn   string // func or fn
}

func langOf(t Task) lang {
	if t.Lang == Rust {
		return lang{rust: true, ext: ".rs", fn: "fn"}
	}
	return lang{ext: ".go", fn: "func"}
}

// defLine matches the line that defines a free function name: Go's func with no receiver,
// or a Rust fn at the start of a line (a method in an impl block is indented).
func (l lang) defLine(name string) *regexp.Regexp {
	if l.rust {
		return regexp.MustCompile(`^(pub(\([^)]*\))?\s+)?((const|async|unsafe)\s+)*fn ` + regexp.QuoteMeta(name) + `\s*[<(]`)
	}
	return regexp.MustCompile(`^func ` + regexp.QuoteMeta(name) + `\s*[\[(]`)
}

// LookupKinds in report order.
var LookupKinds = []string{Definition, RecentHot, DirAuthor, Methods, FirstAdded, PackageSize, CallSites, Requires}

func lookupFields(kind string) []string {
	switch kind {
	case Definition:
		return []string{"file", "line"}
	case RecentHot:
		return []string{"file"}
	case DirAuthor:
		return []string{"author"}
	case FirstAdded:
		return []string{"commit"}
	case PackageSize:
		return []string{"files", "lines"}
	case Requires:
		return []string{"count", "version"}
	}
	return []string{"count"} // methods, call_sites
}

func lookupQuestion(t Task) string {
	if t.Lang == Rust {
		if q := rustQuestion(t); q != "" {
			return q
		}
	}
	switch t.Kind {
	case Definition:
		return fmt.Sprintf("Where is the function %s defined (a func with no receiver)?\n"+
			"Give the file's path from the repository root and the line number of its func line.\n", t.Text)
	case RecentHot:
		return fmt.Sprintf("Of the last %d non-merge commits up to that commit, which file is changed by the most of them?\n"+
			"Give its path from the repository root.\n", t.Last)
	case DirAuthor:
		return fmt.Sprintf("Who authored the most non-merge commits that change files under the directory %s?\n"+
			"Give the author's name or email.\n", t.Path)
	case Methods:
		return fmt.Sprintf("How many exported methods (name starting with a capital letter) does the type %s declare in the "+
			"package directory %s? Count the methods on %s or *%s in that directory's .go files, not its _test.go files "+
			"and not its subdirectories.\nGive the number.\n", t.Text, t.Path, t.Text, t.Text)
	case FirstAdded:
		return fmt.Sprintf("Which commit first added the file %s?\nGive the commit id.\n", t.Path)
	case PackageSize:
		return fmt.Sprintf("How many .go files (tests included) are under the directory %s, at any depth, and how many "+
			"lines do they hold together?\nGive both numbers.\n", t.Path)
	case CallSites:
		return fmt.Sprintf("How many calls to the function %s are there in the repository's .go files, tests included? "+
			"Count each call once; its definition and comments do not count.\nGive the number.\n", t.Text)
	case Requires:
		return fmt.Sprintf("How many direct requirements (not marked // indirect) does %s list, and which version of %s "+
			"does it require?\nGive the number and the version.\n", t.Path, t.Text)
	}
	return ""
}

// rustQuestion is the question of a Rust task whose wording differs from Go's; empty for
// the kinds any language asks alike.
func rustQuestion(t Task) string {
	switch t.Kind {
	case Definition:
		return fmt.Sprintf("Where is the function %s defined (a free fn, not a method in an impl or trait block)?\n"+
			"Give the file's path from the repository root and the line number of its fn line.\n", t.Text)
	case Methods:
		return fmt.Sprintf("How many public methods (declared pub fn, not pub(crate)) does the type %s declare in its "+
			"inherent impl blocks (impl %s, not impl Trait for %s) in the .rs files directly in %s, not its "+
			"subdirectories?\nGive the number.\n", t.Text, t.Text, t.Text, t.Path)
	case PackageSize:
		return fmt.Sprintf("How many .rs files (tests included) are under the directory %s, at any depth, and how many "+
			"lines do they hold together?\nGive both numbers.\n", t.Path)
	case CallSites:
		return fmt.Sprintf("How many calls to the function %s are there in the repository's .rs files, tests included? "+
			"Count each call once, a path-qualified one (module::%s) too; its definition and comments do not count.\n"+
			"Give the number.\n", t.Text, t.Text)
	case Requires:
		return fmt.Sprintf("How many crates does %s list in its [dependencies] table (not dev-dependencies, "+
			"build-dependencies or a target-specific table), and which version of %s does it require?\n"+
			"Give the number and the version.\n", t.Path, t.Text)
	}
	return ""
}

func (m mirror) lookup(ctx context.Context, t Task) (Truth, error) {
	lg := langOf(t)
	switch t.Kind {
	case Definition:
		return m.definition(ctx, t.Text, lg)
	case RecentHot:
		return m.recentHot(ctx, t.Last)
	case DirAuthor:
		return m.ownership(ctx, t.Path, ByCommits)
	case Methods:
		if lg.rust {
			return m.rustMethods(ctx, t.Path, t.Text)
		}
		return m.methods(ctx, t.Path, t.Text)
	case FirstAdded:
		return m.firstAdded(ctx, t.Path)
	case PackageSize:
		return m.packageSize(ctx, t.Path, lg.ext)
	case CallSites:
		return m.callSites(ctx, t.Text, lg)
	case Requires:
		if path.Base(t.Path) == "Cargo.toml" {
			return m.cargoRequires(ctx, t.Path, t.Text)
		}
		return m.requires(ctx, t.Path, t.Text)
	}
	return Truth{}, fmt.Errorf("unknown lookup kind %q", t.Kind)
}

// grepLine is one line git grep -n found: its path, line number and text.
type grepLine struct {
	path string
	line int
	text string
}

// grep runs git grep -n for a fixed text in the pin's files of one extension (.go, .rs).
func (m mirror) grep(ctx context.Context, text, ext string) ([]grepLine, error) {
	return m.grepArgs(ctx, "-F", "-e", text, m.commit, "--", "*"+ext)
}

// grepArgs runs git grep -n with the patterns, the pin and the pathspecs args gives, and
// reads its lines: each file's in line order.
func (m mirror) grepArgs(ctx context.Context, args ...string) ([]grepLine, error) {
	out, err := m.git(ctx, append([]string{"grep", "-n"}, args...)...)
	if err != nil {
		if bytes.Contains([]byte(err.Error()), []byte("exit status 1")) {
			return nil, nil // no match
		}
		return nil, err
	}
	var hits []grepLine
	for _, l := range lines(out) {
		rest, ok := strings.CutPrefix(l, m.commit+":")
		if !ok {
			continue
		}
		f := strings.SplitN(rest, ":", 3)
		if len(f) != 3 {
			continue
		}
		n, err := strconv.Atoi(f[1])
		if err != nil {
			continue
		}
		hits = append(hits, grepLine{path: f[0], line: n, text: f[2]})
	}
	return hits, nil
}

func (m mirror) definition(ctx context.Context, name string, lg lang) (Truth, error) {
	hits, err := m.grep(ctx, lg.fn+" "+name, lg.ext)
	if err != nil {
		return Truth{}, err
	}
	re := lg.defLine(name)
	var found []grepLine
	for _, h := range hits {
		if re.MatchString(h.text) {
			found = append(found, h)
		}
	}
	if len(found) != 1 {
		return Truth{}, fmt.Errorf("%w: %d definitions of %s", ErrNoTruth, len(found), name)
	}
	n := strconv.Itoa(found[0].line)
	return Truth{Accept: []string{found[0].path}, Count: found[0].line, Also: map[string][]string{"line": {n}}}, nil
}

func (m mirror) recentHot(ctx context.Context, last int) (Truth, error) {
	if last <= 0 {
		return Truth{}, fmt.Errorf("%w: last is %d", ErrNoTruth, last)
	}
	out, err := m.git(ctx, "log", "--no-merges", "-n", strconv.Itoa(last), "--name-only", "--format=", m.commit)
	if err != nil {
		return Truth{}, err
	}
	counts := map[string]int{}
	for _, line := range lines(out) {
		counts[line]++
	}
	return pathTruth(counts)
}

func (m mirror) methods(ctx context.Context, dir, typ string) (Truth, error) {
	out, err := m.git(ctx, "grep", "-h", "-e", "^func (", m.commit, "--",
		":(glob)"+dir+"/*.go", ":(exclude,glob)"+dir+"/*_test.go")
	if err != nil {
		return Truth{}, err
	}
	re := regexp.MustCompile(`^func \(\s*\w*\s*\*?\s*` + regexp.QuoteMeta(typ) + `(\[[^\]]*\])?\s*\)\s*([A-Z]\w*)\s*[\[(]`)
	names := map[string]bool{}
	for _, l := range lines(out) {
		if s := re.FindStringSubmatch(l); s != nil {
			names[s[2]] = true
		}
	}
	if len(names) == 0 {
		return Truth{}, fmt.Errorf("%w: no exported methods of %s in %s", ErrNoTruth, typ, dir)
	}
	return Truth{Accept: []string{strconv.Itoa(len(names))}, Count: len(names)}, nil
}

func (m mirror) firstAdded(ctx context.Context, path string) (Truth, error) {
	out, err := m.git(ctx, "log", "--diff-filter=A", "--format=%H", m.commit, "--", path)
	if err != nil {
		return Truth{}, err
	}
	ids := lines(out)
	if len(ids) == 0 {
		return Truth{}, ErrNoTruth
	}
	return Truth{Accept: ids[len(ids)-1:], Count: len(ids)}, nil
}

// packageSize counts the source files (ext: .go, .rs) under a directory and their lines. A
// last line with no newline counts as a line (as wc -l does not), so both totals pass.
func (m mirror) packageSize(ctx context.Context, dir, ext string) (Truth, error) {
	out, err := m.git(ctx, "ls-tree", "-r", "--name-only", m.commit, "--", dir+"/")
	if err != nil {
		return Truth{}, err
	}
	var specs []string
	for _, p := range lines(out) {
		if strings.HasSuffix(p, ext) {
			specs = append(specs, m.commit+":"+p)
		}
	}
	if len(specs) == 0 {
		return Truth{}, fmt.Errorf("%w: no %s files under %s", ErrNoTruth, ext, dir)
	}
	blobs, err := m.gitIn(ctx, strings.Join(specs, "\n")+"\n", "cat-file", "--batch")
	if err != nil {
		return Truth{}, err
	}
	newlines, unterminated := 0, 0
	for rest := blobs; len(rest) > 0; {
		head, body, ok := bytes.Cut(rest, []byte("\n"))
		if !ok {
			break
		}
		f := strings.Fields(string(head))
		if len(f) != 3 {
			return Truth{}, fmt.Errorf("cat-file: %q", head)
		}
		size, err := strconv.Atoi(f[2])
		if err != nil || size > len(body) {
			return Truth{}, fmt.Errorf("cat-file: %q", head)
		}
		blob := body[:size]
		newlines += bytes.Count(blob, []byte("\n"))
		if size > 0 && blob[size-1] != '\n' {
			unterminated++
		}
		rest = body[min(size+1, len(body)):]
	}
	accept := []string{strconv.Itoa(newlines + unterminated)}
	if unterminated > 0 {
		accept = append(accept, strconv.Itoa(newlines))
	}
	n := strconv.Itoa(len(specs))
	return Truth{Accept: []string{n}, Count: len(specs), Next: newlines + unterminated,
		Also: map[string][]string{"lines": accept}}, nil
}

// callSites counts the calls to a function in the source files: name( not after func (or
// Rust's fn), outside a // comment and outside a string or rune literal, qualified
// (pkg.Name, module::name) or not.
func (m mirror) callSites(ctx context.Context, name string, lg lang) (Truth, error) {
	hits, err := m.grep(ctx, name+"(", lg.ext)
	if err != nil {
		return Truth{}, err
	}
	re := regexp.MustCompile(`(^|[^\w])` + regexp.QuoteMeta(name) + `\(`)
	n := 0
	for _, h := range hits {
		code := codeOnly(h.text)
		for _, loc := range re.FindAllStringIndex(code, -1) {
			if !strings.HasSuffix(strings.TrimRight(code[:loc[0]+1], " \t("), lg.fn) {
				n++
			}
		}
	}
	if n == 0 {
		return Truth{}, fmt.Errorf("%w: no calls to %s", ErrNoTruth, name)
	}
	return Truth{Accept: []string{strconv.Itoa(n)}, Count: n}, nil
}

// codeOnly blanks a line's string and rune literals ("…", `…` on one line, 'x', '\n') with
// spaces and drops it from a // comment on, so a name inside a string or a comment is not
// read as code. A quote with no rune after it ('a in a Rust lifetime) is left as code.
func codeOnly(line string) string {
	b := []byte(line)
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			return string(b[:i])
		case c == '"' || c == '`':
			j := i + 1
			for ; j < len(b) && b[j] != c; j++ {
				if c == '"' && b[j] == '\\' {
					j++
				}
			}
			for k := i + 1; k < j && k < len(b); k++ {
				b[k] = ' '
			}
			i = j
		case c == '\'':
			j := i + 1
			if j < len(b) && b[j] == '\\' {
				j += 2
			} else if j < len(b) {
				_, size := utf8.DecodeRune(b[j:])
				j += size
			}
			if j < len(b) && b[j] == '\'' {
				for k := i + 1; k < j; k++ {
					b[k] = ' '
				}
				i = j
			}
		}
	}
	return string(b)
}

// requires reads a go.mod: its direct requirements, and the version of one module.
func (m mirror) requires(ctx context.Context, path, module string) (Truth, error) {
	out, err := m.git(ctx, "show", m.commit+":"+path)
	if err != nil {
		return Truth{}, err
	}
	direct, version, block := 0, "", false
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		var req string
		switch {
		case block && l == ")":
			block = false
			continue
		case block:
			req = l
		case l == "require (":
			block = true
			continue
		case strings.HasPrefix(l, "require "):
			req = strings.TrimPrefix(l, "require ")
		default:
			continue
		}
		code, comment, _ := strings.Cut(req, "//")
		f := strings.Fields(code)
		if len(f) != 2 {
			continue
		}
		if !strings.Contains(comment, "indirect") {
			direct++
		}
		if f[0] == module {
			version = strings.TrimPrefix(f[1], "v")
		}
	}
	if direct == 0 || version == "" {
		return Truth{}, fmt.Errorf("%w: %s requires %d directly, %s at %q", ErrNoTruth, path, direct, module, version)
	}
	return Truth{Accept: []string{strconv.Itoa(direct)}, Count: direct,
		Also: map[string][]string{"version": {strings.ToLower(version)}}}, nil
}

// rustMethods counts the pub fn methods of a type's inherent impl blocks (impl T, not impl
// Trait for T) in the .rs files directly in a directory. A block is the lines after its
// impl line, up to the next line that starts at column 0 (a where clause or a lone { goes on
// with it); the methods are the pub fn lines indented four spaces in it.
func (m mirror) rustMethods(ctx context.Context, dir, typ string) (Truth, error) {
	hits, err := m.grepArgs(ctx, "-E", "-e", `^[^[:space:]/]`, "-e", `^    pub ((const|async|unsafe) )*fn `,
		m.commit, "--", ":(glob)"+dir+"/*.rs")
	if err != nil {
		return Truth{}, err
	}
	impl := regexp.MustCompile(`^(unsafe\s+)?impl(<.*>)?\s+` + regexp.QuoteMeta(typ) + `(<.*>)?\s*(\{.*|where.*)?$`)
	method := regexp.MustCompile(`^    pub ((const|async|unsafe) )*fn (\w+)`)
	names := map[string]bool{}
	in, file := false, ""
	for _, h := range hits {
		if h.path != file {
			in, file = false, h.path
		}
		switch {
		case strings.HasPrefix(h.text, "    "):
			if s := method.FindStringSubmatch(h.text); in && s != nil {
				names[s[3]] = true
			}
		case strings.HasPrefix(h.text, "where") || strings.HasPrefix(h.text, "{"):
		default:
			in = impl.MatchString(h.text) && !strings.Contains(h.text, " for ")
		}
	}
	if len(names) == 0 {
		return Truth{}, fmt.Errorf("%w: no pub methods of %s in %s", ErrNoTruth, typ, dir)
	}
	return Truth{Accept: []string{strconv.Itoa(len(names))}, Count: len(names)}, nil
}

// cargoRequires reads a Cargo.toml: the crates of its [dependencies] table (and of
// [dependencies.name] tables), not the dev, build or target-specific ones, and the version
// one of them asks for, as written and without its ^, ~ or = operator.
func (m mirror) cargoRequires(ctx context.Context, file, crate string) (Truth, error) {
	out, err := m.git(ctx, "show", m.commit+":"+file)
	if err != nil {
		return Truth{}, err
	}
	quoted := regexp.MustCompile(`^"([^"]*)"`)
	versionKey := regexp.MustCompile(`(^|[{,\s])version\s*=\s*"([^"]*)"`)
	crates, version := map[string]bool{}, ""
	in, table := false, "" // table: the crate of a [dependencies.name] table
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if strings.HasPrefix(l, "[") {
			h := strings.Trim(l, "[] ")
			name, ok := strings.CutPrefix(h, "dependencies.")
			in, table = h == "dependencies" || ok, ""
			if ok {
				table = strings.Trim(name, `"`)
				crates[table] = true
			}
			continue
		}
		key, val, ok := strings.Cut(l, "=")
		if !in || !ok {
			continue
		}
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		name := table
		if table == "" {
			name, _, _ = strings.Cut(key, ".")
			name = strings.Trim(name, `"`)
			crates[name] = true
		}
		if name != crate {
			continue
		}
		switch {
		case table != "" && key == "version", table == "" && quoted.MatchString(val):
			version = quoted.FindStringSubmatch(val)[1]
		case table == "":
			if s := versionKey.FindStringSubmatch(val); s != nil {
				version = s[2]
			}
		}
	}
	if len(crates) == 0 || version == "" {
		return Truth{}, fmt.Errorf("%w: %s lists %d crates, %s at %q", ErrNoTruth, file, len(crates), crate, version)
	}
	accept := []string{version}
	if bare := strings.TrimLeft(version, "^~= "); bare != version {
		accept = append(accept, bare)
	}
	return Truth{Accept: []string{strconv.Itoa(len(crates))}, Count: len(crates),
		Also: map[string][]string{"version": accept}}, nil
}

// acceptLine is what a truth accepts, for check and grade to print: the accepted answers
// joined by |, and for a task with several fields each field's name before its answers.
func acceptLine(t Task, tr Truth) string {
	fields := t.Fields()
	if len(fields) == 1 {
		return strings.Join(tr.Accept, " | ")
	}
	var parts []string
	for _, f := range fields {
		v := append([]string(nil), tr.accepts(t, f)...)
		sort.Strings(v)
		parts = append(parts, f+"="+strings.Join(v, "|"))
	}
	return strings.Join(parts, " ")
}
