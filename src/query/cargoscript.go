package query

// What a script or CI file says to `cargo audit --ignore`. This is no shell interpreter:
// two forms are recognised, and everything else applies nothing and is named in a warning.
//
// Direct: a `cargo audit ... --ignore ID` command with literal ids, in a file that never
// changes directory and names no lock file, governs the root Cargo.lock.
//
// Per lock file: arrays of --ignore arguments, a loop over `git ls-files` of the lock
// files, a case on the loop variable whose arms (a literal path or *) each only copy one
// array, and in the loop `cargo audit` in the lock file's directory with that copy.

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

type shWord struct {
	text string // as written, quotes kept
	line int
}

// shStmt is one command: its words, and the separator that ended it. An array assignment
// is one statement: the name with "=" or "+=" and the array's words.
type shStmt struct {
	words []shWord
	array []shWord
	isArr bool
	end   string // "\n", ";", ";;", "&&", "||", "|", "(", ")" or ""
}

func (s *shStmt) word(i int) string {
	if i < len(s.words) {
		return s.words[i].text
	}
	return ""
}

// shStatements splits a file into commands. Quotes and $( ) keep a word whole, a
// backslash at a line's end joins it with the next, comments are dropped.
func shStatements(data []byte) []shStmt {
	var out []shStmt
	var st shStmt
	var w []byte
	line, wline, depth := 1, 1, 0
	inArray := false
	var quote byte
	flushWord := func() {
		if len(w) == 0 {
			return
		}
		if inArray {
			st.array = append(st.array, shWord{string(w), wline})
		} else {
			st.words = append(st.words, shWord{string(w), wline})
		}
		w = w[:0]
	}
	flush := func(end string) {
		flushWord()
		if inArray {
			return
		}
		if len(st.words) > 0 || end == ";;" {
			st.end = end
			out = append(out, st)
		}
		st = shStmt{}
	}
	put := func(c ...byte) {
		if len(w) == 0 {
			wline = line
		}
		w = append(w, c...)
	}
	for i := 0; i < len(data); i++ {
		c := data[i]
		var next byte
		if i+1 < len(data) {
			next = data[i+1]
		}
		switch {
		case c == '\n':
			line++
			// A quote does not run over a line end here: a stray one must not hide a file.
			quote, depth = 0, 0
			flush("\n")
		case c == '\\' && quote != '\'':
			if next == '\n' {
				line++
				i++
				flushWord()
				continue
			}
			put(c, next)
			i++
		case quote != 0:
			put(c)
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			put(c)
			quote = c
		case c == '$' && next == '(':
			put(c, next)
			depth++
			i++
		case depth > 0:
			put(c)
			switch c {
			case '(':
				depth++
			case ')':
				depth--
			}
		case c == ' ' || c == '\t' || c == '\r':
			flushWord()
		case c == '#' && len(w) == 0:
			for i+1 < len(data) && data[i+1] != '\n' {
				i++
			}
		case c == '(' && len(st.words) == 0 && !inArray && len(w) > 1 && w[len(w)-1] == '=':
			flushWord()
			inArray, st.isArr = true, true
		case c == ')' && inArray:
			flushWord()
			inArray = false
		case c == ';' && next == ';':
			flush(";;")
			i++
		case (c == '&' && next == '&') || (c == '|' && next == '|'):
			flush(string([]byte{c, next}))
			i++
		case c == ';' || c == '|' || c == '(' || c == ')':
			flush(string(c))
		default:
			put(c)
		}
	}
	inArray = false
	flush("")
	return out
}

// auditAt is the index of the word "audit" of a cargo audit command, or -1.
func auditAt(s *shStmt) int {
	for i, w := range s.words {
		switch w.text {
		case "echo", "printf":
			return -1
		case "cargo", "cargo-audit":
			j := i + 1
			if strings.HasPrefix(s.word(j), "+") {
				j++
			}
			if s.word(j) == "audit" {
				return j
			}
		}
	}
	return -1
}

// ignores returns the ids of the --ignore arguments of words.
func ignores(ws []shWord) (ids []shWord) {
	for i := 0; i < len(ws); i++ {
		v, ok := strings.CutPrefix(ws[i].text, "--ignore=")
		line := ws[i].line
		if !ok {
			if ws[i].text != "--ignore" || i+1 >= len(ws) {
				continue
			}
			i++
			v, line = ws[i].text, ws[i].line
		}
		if id := strings.Trim(v, `"'`); rustsecID.MatchString(id) {
			ids = append(ids, shWord{id, line})
		}
	}
	return ids
}

var (
	ignoreInText = regexp.MustCompile(`--ignore[ =\t]+["']?RUSTSEC-`)
	movesAway    = regexp.MustCompile(`(^|[\s;&|("'])(cd|pushd)\s|working-directory|(^|\s)make\s+-C\s`)
	lsLocks      = regexp.MustCompile(`\$\(\s*git ls-files (?:-- )?(['"])(?::\*\*|\*)Cargo\.lock(['"])\s*\)`)
	arrayName    = regexp.MustCompile(`^([A-Za-z_]\w*)(\+?)=$`)
	wholeArray   = regexp.MustCompile(`^"\$\{([A-Za-z_]\w*)\[@\]\}"$`)
)

// script reads one script or CI file's cargo audit --ignore arguments.
func (l *acceptedLists) script(file string, data []byte) {
	if !ignoreInText.Match(data) || !bytes.Contains(data, []byte("audit")) {
		return
	}
	lines := strings.Split(string(data), "\n")
	code := make([]string, len(lines))
	for i := range lines {
		code[i], _ = cutComment(lines[i])
	}
	if !ignoreInText.MatchString(strings.Join(code, "\n")) {
		return
	}
	stmts := shStatements(data)
	used := map[int]bool{} // lines of the --ignore arguments read
	entry := func(lock string, id shWord) {
		used[id.line] = true
		l.add(lock, id.text, accepted{file, id.line, note(lines, min(id.line, len(lines)), "")})
	}
	looped, err := l.perLock(stmts, entry)
	if err != nil {
		l.warn("%s: its cargo audit --ignore arguments are not applied: %v", file, err)
		return
	}
	stays := !movesAway.MatchString(strings.Join(code, "\n"))
	for i := range stmts {
		s := &stmts[i]
		at := auditAt(s)
		if at < 0 || looped[i] {
			continue
		}
		args := s.words[at+1:]
		ids := ignores(args)
		if len(ids) == 0 {
			continue
		}
		if !stays || slices.ContainsFunc(args, func(w shWord) bool {
			return w.text == "-f" || w.text == "--file" || strings.HasPrefix(w.text, "--file=")
		}) {
			l.warn("%s:%d: cargo audit --ignore is not applied: the file changes directory or names a lock file, so which one it governs is not certain", file, s.words[at].line)
			for _, id := range ids {
				used[id.line] = true
			}
			continue
		}
		for _, id := range ids {
			entry("Cargo.lock", id)
		}
	}
	for i, c := range code {
		if ignoreInText.MatchString(c) && !used[i+1] {
			l.warn("%s:%d: this --ignore is in no form that is read, it is not applied", file, i+1)
			return
		}
	}
}

// perLock recognises the loop over the lock files with a case on the loop variable. looped
// marks the cargo audit statements it accounts for. A file with a case on a lock file that
// is not exactly the form is refused: which list covers what is then not certain.
func (l *acceptedLists) perLock(stmts []shStmt, entry func(string, shWord)) (looped map[int]bool, err error) {
	start, loopVar := -1, ""
	lists := map[string]bool{} // variables that hold the lock files
	for i := range stmts {
		s := &stmts[i]
		if m := lsLocks.FindStringIndex(s.word(0)); m != nil {
			if name, v, ok := strings.Cut(s.word(0), "="); ok && strings.Trim(v, `"`) == s.word(0)[m[0]:m[1]] {
				lists[name] = true
			}
		}
		if s.word(0) == "for" && s.word(2) == "in" && len(s.words) == 4 {
			src := strings.Trim(s.word(3), `"`)
			name := strings.Trim(strings.TrimPrefix(src, "$"), "{}")
			if lsLocks.FindString(src) == src && src != "" || strings.HasPrefix(src, "$") && lists[name] {
				if start >= 0 {
					return nil, errors.New("more than one loop over the lock files")
				}
				start, loopVar = i, s.word(1)
			}
		}
	}
	if start < 0 {
		return nil, nil
	}
	end, depth := -1, 0
	for i := start; i < len(stmts) && end < 0; i++ {
		switch stmts[i].word(0) {
		case "for", "while", "until":
			depth++
		case "done":
			if depth--; depth == 0 {
				end = i
			}
		}
	}
	if end < 0 {
		return nil, errors.New("the loop over the lock files has no end")
	}
	isVar := func(w string) bool { return w == `"$`+loopVar+`"` || w == `"${`+loopVar+`}"` }

	// The case: each arm's patterns and the one array it copies ("" for an empty list).
	type arm struct {
		patterns []string
		array    string
	}
	var arms []arm
	copyVar, inCase, closed := "", false, false
	var cur *arm
	body := map[int]bool{}
	for i := start + 1; i < end; i++ {
		s := &stmts[i]
		if !inCase {
			if s.word(0) == "case" && isVar(s.word(1)) {
				if closed || s.word(2) != "in" || len(s.words) > 4 {
					return nil, errors.New("the case on the lock file is not read")
				}
				inCase = true
				if len(s.words) == 4 { // `case "$f" in path)` on one line
					cur = &arm{patterns: []string{s.word(3)}}
					if s.end == "|" {
						return nil, errors.New("the case on the lock file is not read")
					}
				}
			}
			continue
		}
		body[i] = true
		switch {
		case s.word(0) == "esac":
			if cur != nil {
				arms = append(arms, *cur)
				cur = nil
			}
			inCase, closed = false, true
		case cur == nil || cur.patterns[len(cur.patterns)-1] == "|":
			if len(s.words) != 1 || (s.end != ")" && s.end != "|") {
				return nil, errors.New("a case arm is not a literal path or *")
			}
			if cur == nil {
				cur = &arm{}
			} else {
				cur.patterns = cur.patterns[:len(cur.patterns)-1]
			}
			cur.patterns = append(cur.patterns, s.word(0))
			if s.end == "|" {
				cur.patterns = append(cur.patterns, "|")
			}
		case len(s.words) == 0 && s.end == ";;":
			arms = append(arms, *cur)
			cur = nil
		default:
			m := arrayName.FindStringSubmatch(s.word(0))
			if m == nil || !s.isArr || len(s.words) != 1 || m[2] != "" || cur.array != "" || (copyVar != "" && copyVar != m[1]) {
				return nil, errors.New("a case arm does more than copy one list")
			}
			copyVar = m[1]
			switch {
			case len(s.array) == 0:
				cur.array = "-"
			case len(s.array) == 1 && wholeArray.MatchString(s.array[0].text):
				cur.array = wholeArray.FindStringSubmatch(s.array[0].text)[1]
			default:
				return nil, errors.New("a case arm does more than copy one list")
			}
			if s.end == ";;" {
				arms = append(arms, *cur)
				cur = nil
			}
		}
	}
	if !closed || copyVar == "" {
		return nil, errors.New("a loop over the lock files with no case that chooses the list")
	}

	// The command in the loop, with the copy, in the lock file's directory.
	looped = map[int]bool{}
	var common []shWord
	inDir := false
	for i := start + 1; i < end; i++ {
		s := &stmts[i]
		if body[i] {
			continue
		}
		name := strings.TrimRight(strings.SplitN(s.word(0), "=", 2)[0], "+")
		if strings.Contains(s.word(0), "=") && (name == loopVar || (name == copyVar && (!s.isArr || len(s.array) != 0))) {
			return nil, fmt.Errorf("%s is set again in the loop", name)
		}
		if s.word(0) == "cd" {
			inDir = s.word(1) == `"$(dirname "$`+loopVar+`")"` || s.word(1) == `"$(dirname "${`+loopVar+`}")"`
			if !inDir {
				return nil, errors.New("the loop changes to another directory than the lock file's")
			}
		}
		if at := auditAt(s); at >= 0 {
			args := s.words[at+1:]
			if !inDir || !slices.ContainsFunc(args, func(w shWord) bool { return w.text == `"${`+copyVar+`[@]}"` }) ||
				slices.ContainsFunc(args, func(w shWord) bool { return w.text == "-f" || strings.HasPrefix(w.text, "--file") }) {
				return nil, errors.New("cargo audit in the loop is not run with the list in the lock file's directory")
			}
			looped[i] = true
			common = append(common, ignores(args)...)
		}
	}
	if len(looped) == 0 {
		return nil, errors.New("no cargo audit in the loop over the lock files")
	}

	// The arrays, each set once and literal.
	arrays := map[string][]shWord{}
	for i := range stmts {
		s := &stmts[i]
		m := arrayName.FindStringSubmatch(s.word(0))
		if m == nil || body[i] || !slices.ContainsFunc(arms, func(a arm) bool { return a.array == m[1] }) {
			continue
		}
		if _, twice := arrays[m[1]]; twice || m[2] != "" || !s.isArr || i > start {
			return nil, fmt.Errorf("the list %s is set more than once or not as a list before the loop", m[1])
		}
		if slices.ContainsFunc(s.array, func(w shWord) bool { return strings.ContainsAny(w.text, "$`") }) {
			return nil, fmt.Errorf("the list %s is not literal", m[1])
		}
		arrays[m[1]] = s.array
	}

	// Which locks each arm names. A literal path must be a lock file of the tree: else the
	// loop may run from another directory than the root.
	named := map[string]bool{}
	star := -1
	for i, a := range arms {
		if a.array != "" && a.array != "-" && arrays[a.array] == nil {
			return nil, fmt.Errorf("the list %s is not found", a.array)
		}
		for _, p := range a.patterns {
			switch q := strings.Trim(p, `"'`); {
			case p == "*" && i == len(arms)-1:
				star = i
			case strings.ContainsAny(q, "*?[$") || path.Base(q) != "Cargo.lock" || !slices.Contains(l.locks, q):
				return nil, fmt.Errorf("the case arm %s is not a lock file of this commit", p)
			}
		}
	}
	use := func(lock string, a arm) {
		for _, id := range ignores(arrays[a.array]) {
			entry(lock, id)
		}
		for _, id := range common {
			entry(lock, id)
		}
	}
	for _, a := range arms {
		for _, p := range a.patterns {
			if q := strings.Trim(p, `"'`); p != "*" && !named[q] {
				named[q] = true
				use(q, a)
			}
		}
	}
	if star >= 0 {
		if len(named) == 0 && slices.ContainsFunc(stmts[:start], func(s shStmt) bool { return s.word(0) == "cd" }) {
			return nil, errors.New("the directory the loop runs from is not certain")
		}
		for _, lock := range l.locks {
			if !named[lock] {
				use(lock, arms[star])
			}
		}
	}
	return looped, nil
}
