package rules

import (
	"encoding/json"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/internal/words"
)

const (
	longLine = 500
	farRight = 80 // blanks in one run, with text after them
	longCode = 80 // encoded characters in one run
	shortSum = 40 // no checksum is shorter
)

var (
	withScheme = regexp.MustCompile(`(?i)(?:https?|git|ssh|ftp|wss?):\\?/\\?/`)
	// escaped is a character behind a backslash.
	escaped = regexp.MustCompile(`\\.`)
	fence   = regexp.MustCompile("^(`{3,}|~{3,})")
	// directive is a line that makes the build run or take in something.
	directive = regexp.MustCompile(`^\s*//\s*go:(embed|generate|linkname)\b|#\s*cgo\s`)
	checksum  = regexp.MustCompile(`sha256:[0-9a-f]{64}|sha512-[A-Za-z0-9+/]{40,}|\bh1:[A-Za-z0-9+/]{40,}=|\b[0-9a-f]{64}\b`)
	encoded   = regexp.MustCompile(`[A-Za-z0-9+/=_\-]{` + strconv.Itoa(longCode) + `,}`)
	number    = regexp.MustCompile(`[0-9]+`)
	// active is what of a picture runs or holds a page.
	active = regexp.MustCompile(`(?i)<([a-z0-9]+:)?script|(^|[\s"'/])on[a-z]+\s*=|foreignobject|javascript:`)
)

func any1(l string, of []string) bool {
	return slices.ContainsFunc(of, func(s string) bool { return strings.Contains(l, s) })
}

// The expressions are the slow part of a large change, so a line is asked first whether
// it can match at all.
func runOfCode(l string) bool { return len(l) >= longCode && encoded.MatchString(l) }

func ascii(l string) bool {
	for i := range len(l) {
		if l[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// loose is a line that reads like a comment. It only counts what a test expects in a
// language that is not parsed here; nothing else is let off by it.
func loose(l string) bool {
	t := strings.TrimSpace(l)
	return strings.HasPrefix(t, "//") || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "/*")
}

var (
	slashComments = strings.Fields(".js .jsx .ts .tsx .mjs .cjs .c .h .cc .cpp .java .swift .kt .proto .rs")
	hashComments  = strings.Fields(".py .sh .bash .zsh .yml .yaml .toml .rb")
)

// commentLines are the lines (from 1) that are a comment and nothing else, in a language
// that is not parsed here: a line that starts with the comment's mark, with no quote left
// open above it. Where that is not sure, the line is not a comment.
func commentLines(ext string, ls []string) map[int]bool {
	mark := ""
	switch {
	case slices.Contains(slashComments, ext):
		mark = "//"
	case slices.Contains(hashComments, ext):
		mark = "#"
	default:
		return nil
	}
	out := map[int]bool{}
	var odd [3]bool
	for i, l := range ls {
		t := strings.TrimSpace(l)
		if odd == [3]bool{} && strings.HasPrefix(t, mark) && !strings.HasPrefix(t, "#!") {
			out[i+1] = true
			continue
		}
		t = escaped.ReplaceAllString(t, "")
		for j, q := range []string{`"`, "'", "`"} {
			odd[j] = odd[j] != (strings.Count(t, q)%2 == 1)
		}
	}
	return out
}

// textSigns are the signs in the lines a change adds or takes away. declared are the names
// the changed Go files of this folder declare.
func textSigns(f File, declared map[string]bool, add adder) {
	neu := lines(f.New)
	added, removed := diff(lines(f.Old), neu)
	// A file under a new name is new where it now lies: every line of it counts as added,
	// and nothing of the old text is known there.
	was, fresh := f.Old, added
	if f.Previous != "" || f.Status == "renamed" || f.Status == "copied" {
		was = nil
		fresh = map[int]string{}
		for i, l := range neu {
			fresh[i+1] = l
		}
	}
	low := strings.ToLower(f.Path)
	ext := path.Ext(low)
	code, test, isGo := isCode(low), isTest(f.Path), ext == ".go"
	src := scan(ext, neu)
	// inCode is what of a line is not a comment.
	inCode := func(n int, l string) string {
		if n <= len(src.code) {
			return src.code[n-1]
		}
		return l
	}
	// A line of code knows only the addresses of the old file's code: one that stood in a
	// comment was never looked at. A line of a doc knows the whole old text.
	before := string(was)
	if code && !isDoc(low) {
		old := scan(ext, lines(was))
		// A line that was a comment, or the text of a string, and is code now is new, though
		// the change may touch only the marks around it.
		if turned, _ := diff(old.kinds(), src.kinds()); len(turned) > 0 {
			fresh = maps.Clone(fresh)
			for n := range turned {
				if strings.TrimSpace(src.code[n-1]) != "" {
					fresh[n] = neu[n-1]
				}
			}
		}
		for _, values := range old.strings {
			old.code = append(old.code, strings.Join(values, " "))
		}
		before = strings.Join(old.code, "\n")
	}
	order := make([]int, 0, len(fresh))
	for n := range fresh {
		order = append(order, n)
	}
	slices.Sort(order)
	known := map[string]bool{}
	for _, h := range addresses(low, before) {
		known[h] = true
	}
	// elsewhere raises Fetched for an address of a line that the old file does not have: at
	// level for another account, to be looked at for a path whose content need not be the
	// account's.
	elsewhere := func(text, level string, n int) {
		for _, a := range addresses(low, text) {
			switch {
			case known[a] && a != overlong, local(a), ext == ".svg" && (a == "www.w3.org" || strings.HasPrefix(a, "www.w3.org/")):
			case strings.HasPrefix(a, lentMark):
				add(Fetched, Look, n)
			default:
				add(Fetched, level, n)
			}
		}
	}
	fenced := fences(low, neu)
	for _, n := range order {
		l := fresh[n]
		if n == 1 {
			l = strings.TrimPrefix(l, "\ufeff")
		}
		if strings.IndexFunc(l, words.Hidden) >= 0 || strings.Contains(l, "\r") {
			add(Hidden, Stop, n)
		}
		if utf8.RuneCountInString(l) > longLine || pushedAside(l) {
			add(LongLine, Look, n)
		}
		if any1(strings.ToLower(l), agentSay) {
			add(SpeaksToTool, Look, n)
		}
		if isDoc(low) {
			t := strings.TrimSpace(l)
			if (fenced[n] && t != "") || strings.HasPrefix(t, "$ ") || any1(t, []string{"curl ", "wget ", "| sh", "| bash"}) {
				add(DocCommands, Look, n)
			}
			elsewhere(l, Look, n)
			continue
		}
		if ext == ".svg" {
			if active.MatchString(l) {
				add(NewReach, Look, n)
			}
			elsewhere(l, Look, n)
		}
		if !code {
			continue
		}
		if any1(l, reach) || (any1(l, decodes) && runOfCode(l)) || ((!test || !isGo) && runOfCode(l) && !withScheme.MatchString(l) && !checksum.MatchString(l) && strings.ContainsAny(l, "\"'`")) {
			add(NewReach, Look, n)
		}
		if any1(l, places) {
			add(BuildTags, Look, n)
		}
		if ((strings.Contains(l, "go:") || strings.Contains(l, "cgo")) && directive.MatchString(l)) || (isGo && slices.ContainsFunc(src.comments[n], isDirective)) {
			add(RunsUnasked, Stop, n)
		}
		if strings.HasPrefix(l, "replace ") && path.Base(low) == "go.mod" {
			add(Fetched, Stop, n)
		}
		// Go alone holds that no program takes a test in: elsewhere an address in one is
		// still to be looked at.
		if !test || !isGo {
			level := Stop
			if test {
				level = Look
			}
			now := inCode(n, l)
			to := now
			if isGo && len(src.strings[n]) > 0 && now != "" {
				to = now + " " + strings.Join(src.strings[n], " ")
			}
			elsewhere(to, level, n)
			if len(now) >= shortSum && checksum.MatchString(now) {
				add(Fetched, level, n)
			}
		}
		if !ascii(l) && mixedScript(l) {
			add(LookAlike, Stop, n)
		}
		if test && any1(l, skips) {
			add(WeakerTest, Look, n)
		}
	}
	if (ext == ".sh" || ext == ".py") && strings.Contains(strings.Join(removed, "\n"), "set -e") {
		add(WeakerTest, Look, 0)
	}
	if test && expectsLess(f, neu, added, removed) {
		add(WeakerTest, Look, 0)
	}
	if path.Base(low) == "package.json" && scriptsChanged(was, f.New) {
		add(RunsUnasked, Stop, 0)
	}
	if isGo && f.Status != "removed" {
		goSigns(f.New, was, declared, fresh, add)
	}
}

// scan reads the lines of a file as code: what is a comment is blank in it.
func scan(ext string, ls []string) goSource {
	if ext == ".go" {
		return scanGo(ls)
	}
	out := goSource{code: slices.Clone(ls)}
	for n := range commentLines(ext, ls) {
		if n <= len(out.code) {
			out.code[n-1] = ""
		}
	}
	return out
}

// kinds are the lines of code, with a mark on those that start inside a string.
func (s goSource) kinds() []string {
	out := slices.Clone(s.code)
	for n := range s.inText {
		if n <= len(out) {
			out[n-1] = "\x00" + out[n-1]
		}
	}
	return out
}

// fences are the lines of a doc inside a fenced block, of backticks or tildes.
func fences(low string, ls []string) map[int]bool {
	if !isDoc(low) {
		return nil
	}
	out := map[int]bool{}
	open := ""
	for i, l := range ls {
		t := strings.TrimLeft(l, " \t>")
		if m := fence.FindString(t); m != "" && (open == "" || (strings.HasPrefix(m, open) && strings.TrimSpace(t) == m)) {
			if open == "" {
				open = m
			} else {
				open = ""
			}
			continue
		}
		out[i+1] = open != ""
	}
	return out
}

func pushedAside(l string) bool {
	run := 0
	text := false
	for _, r := range l {
		if unicode.IsSpace(r) {
			run++
			continue
		}
		if run >= farRight && text {
			return true
		}
		run, text = 0, true
	}
	return false
}

// mixedScript reports a word with Latin letters and letters that look like them.
func mixedScript(l string) bool {
	for _, w := range strings.FieldsFunc(l, func(r rune) bool { return !unicode.IsLetter(r) }) {
		latin, other := false, false
		for _, r := range w {
			switch {
			case r < utf8.RuneSelf:
				latin = true
			case unicode.In(r, unicode.Cyrillic, unicode.Greek, unicode.Armenian, unicode.Cherokee) || (r >= 0xFF00 && r <= 0xFF5E):
				other = true
			}
		}
		if latin && other {
			return true
		}
	}
	return false
}

func expectsLess(f File, neu []string, added map[int]string, removed []string) bool {
	if f.Status == "removed" {
		return true
	}
	count := func(ls []string) (n int) {
		if strings.HasSuffix(strings.ToLower(f.Path), ".go") {
			ls = scanGo(ls).code
		}
		for _, l := range ls {
			if any1(l, asserts) && !loose(l) {
				n++
			}
		}
		return n
	}
	if count(neu) < count(lines(f.Old)) {
		return true
	}
	longest := func(ls []string) (most int) {
		for _, l := range ls {
			if low := strings.ToLower(l); strings.Contains(low, "timeout") || strings.Contains(low, "deadline") {
				for _, s := range number.FindAllString(l, -1) {
					n, _ := strconv.Atoi(s)
					most = max(most, n)
				}
			}
		}
		return most
	}
	var now []string
	for _, l := range added {
		now = append(now, l)
	}
	was := longest(removed)
	return was > 0 && longest(now) > was
}

func scriptsChanged(old, neu []byte) bool {
	read := func(b []byte) (map[string]string, bool) {
		var p struct {
			Scripts map[string]string `json:"scripts"`
		}
		if len(b) == 0 {
			return nil, true
		}
		err := json.Unmarshal(b, &p)
		return p.Scripts, err == nil
	}
	was, ok1 := read(old)
	is, ok2 := read(neu)
	if !ok1 || !ok2 {
		return true
	}
	for k, v := range is {
		if was[k] != v {
			return true
		}
	}
	return false
}
