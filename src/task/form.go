package task

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// The form of a task: what its text must say before an agent starts on it (RFC 0067). checkForm
// reads only the title, the body and the acceptance lines. A point refuses only when the text
// itself shows that done is not said, so that whoever wrote the task can always meet it by
// editing the text; a point that needs a guess is only told.

// pointingOutside are words that point at something the worker does not have. "See above" and
// "as mentioned" are not here: they may mean this same text.
var pointingOutside = []string{"as discussed", "as we said", "as agreed", "like last time", "see the chat", "see chat", "from the chat"}

// saysGood are phrases that say a thing is good and not what is seen. Only whole phrases: "the
// parser correctly reports an open bracket" is a fair line.
var saysGood = []string{
	"works", "works well", "works properly", "works correctly", "works as expected", "works fine",
	"everything works", "looks good", "looks nice", "implemented correctly", "implemented properly",
	"done correctly", "done properly", "handled correctly", "handled properly", "is user friendly",
	"is robust", "is high quality",
}

// looseWords are worth a word and never refuse.
var looseWords = []string{"etc", "and so on", "properly", "somehow", "if possible", "as needed", "appropriate", "should probably"}

var placeholders = []string{"tbd", "todo", "fixme", "to be decided", "to be written", "...", "…", "n/a", "none", "?"}

// vagueWords is the longest line that can be refused for saying only that a thing is good.
const vagueWords = 8

type formLine struct {
	no            int
	section, text string
	divider       bool // a line of three or more "-" and nothing else
}

type must struct {
	n    int
	line formLine
}

// formHeading is a heading on a line of its own or before its first words: "**Must** M1 ...",
// "## Must".
func formHeading(l string) (name, rest string, ok bool) {
	t := strings.TrimSpace(l)
	if r, bold := strings.CutPrefix(t, "**"); bold {
		name, rest, ok = strings.Cut(r, "**")
		if !ok {
			return "", "", false
		}
		name = strings.ToLower(strings.TrimRight(strings.TrimSpace(name), ":"))
		switch name {
		case "must", "why", "today", "do", "reuse", "not here", "edge cases", "test", "record", "open", "for the worker":
			return name, strings.TrimSpace(strings.TrimLeft(rest, ":")), true
		}
		return "", "", false
	}
	r, hash := strings.CutPrefix(t, "#")
	r = strings.TrimLeft(r, "#")
	if !hash || !strings.HasPrefix(r, " ") {
		return "", "", false
	}
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(r), ":")), "", true
}

// formLines is the body as lines with their section; text inside ``` is left out.
func formLines(body string) []formLine {
	var out []formLine
	section, fence, no := "", false, 0
	for l := range strings.Lines(body) {
		no++
		l = strings.TrimRight(l, "\r\n")
		if strings.HasPrefix(strings.TrimLeftFunc(l, unicode.IsSpace), "```") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		text := strings.TrimSpace(l)
		if name, rest, ok := formHeading(l); ok {
			section, text = name, rest
		}
		divider := len(text) >= 3 && strings.Trim(text, "-") == ""
		out = append(out, formLine{no, section, strings.TrimSpace(strings.TrimLeft(text, "-*")), divider})
	}
	return out
}

// mustNo is the number of a line that starts with "M3".
func mustNo(t string) (int, bool) {
	r, ok := strings.CutPrefix(strings.TrimLeft(t, "*"), "M")
	if !ok {
		return 0, false
	}
	d := 0
	for d < len(r) && r[d] >= '0' && r[d] <= '9' {
		d++
	}
	if next, _ := utf8.DecodeRuneInString(r[d:]); d == 0 || isWordRune(next) {
		return 0, false
	}
	n, err := strconv.Atoi(r[:d])
	return n, err == nil
}

func isWordRune(c rune) bool { return unicode.IsLetter(c) || unicode.IsNumber(c) }

func words(t string) []string {
	return strings.FieldsFunc(t, func(c rune) bool { return !isWordRune(c) })
}

// mustMarks are the M numbers that stand as words of their own in a line.
func mustMarks(t string) []int {
	var out []int
	for _, w := range words(t) {
		if d, ok := strings.CutPrefix(w, "M"); ok {
			if n, err := strconv.Atoi(d); err == nil && n >= 0 {
				out = append(out, n)
			}
		}
	}
	return out
}

func isMustMark(w string) bool {
	d, ok := strings.CutPrefix(w, "M")
	return ok && d != "" && strings.Trim(d, "0123456789") == ""
}

// unquoted is the line in lower case without what stands in quotes or backticks: a rule may
// quote a bad phrase.
func unquoted(t string) string {
	var out strings.Builder
	var closing rune
	for _, c := range t {
		switch {
		case closing != 0:
			if c == closing {
				closing = 0
			}
		case c == '`' || c == '"':
			closing = c
		case c == '“' || c == '„':
			closing = '”'
		default:
			out.WriteRune(c)
		}
	}
	return strings.ToLower(out.String())
}

// hasPhrase finds phrase in text as whole words.
func hasPhrase(text, phrase string) bool {
	for i := 0; ; {
		j := strings.Index(text[i:], phrase)
		if j < 0 {
			return false
		}
		at := i + j
		before, _ := utf8.DecodeLastRuneInString(text[:at])
		after, _ := utf8.DecodeRuneInString(text[at+len(phrase):])
		if !isWordRune(before) && !isWordRune(after) {
			return true
		}
		i = at + len(phrase)
	}
}

func isPlaceholder(t string) bool {
	t = strings.ToLower(strings.TrimRight(strings.TrimSpace(t), ".:"))
	return t == "" || slices.Contains(placeholders, t) || slices.Contains(placeholders, t+"...")
}

// checkable says the line holds something to go and look at: a number that is not the Must's
// own, a name in backticks, a quoted text, a path.
func checkable(t string) bool {
	for _, w := range strings.Fields(t) {
		if isMustMark(strings.TrimFunc(w, func(c rune) bool { return !isWordRune(c) })) {
			continue
		}
		if strings.ContainsAny(w, "0123456789`\"“/") {
			return true
		}
	}
	return false
}

// namesSource says the line names where the sentence stands, so the worker can go there.
func namesSource(t string) bool {
	return strings.ContainsAny(t, "/`") || strings.Contains(t, "RFC ") || strings.Contains(t, "ADR ") || strings.Contains(t, "PRD ")
}

// bare is a line without its M numbers and signs, to see whether two say the same.
func bare(t string) string {
	return strings.ToLower(strings.Join(slices.DeleteFunc(words(t), isMustMark), " "))
}

// checkForm is every point of a task's text, the refusing ones and the only told ones, in the
// order of the rules. A point's line is the line of the body, or the number of the acceptance
// line; the title and a missing list are line 1.
func checkForm(title, body string, acceptance []string) []*taskv1.FormPoint {
	var out []*taskv1.FormPoint
	add := func(told bool, rule, field string, line int, format string, a ...any) {
		out = append(out, &taskv1.FormPoint{Rule: rule, Field: field, Line: int32(line), Message: fmt.Sprintf(format, a...), OnlyTold: told})
	}
	refuse := func(rule, field string, line int, format string, a ...any) {
		add(false, rule, field, line, format, a...)
	}
	tell := func(rule, field string, line int, format string, a ...any) {
		add(true, rule, field, line, format, a...)
	}
	ls := formLines(body)

	if strings.TrimSpace(title) == "" {
		refuse("title", "title", 1, "The title is empty. Write the one result.")
	}
	var musts []must
	for _, l := range ls {
		if n, ok := mustNo(l.text); ok && l.section == "must" {
			musts = append(musts, must{n, l})
		}
	}
	// The part above the first divider is for people; one after Must divides nothing.
	from := slices.IndexFunc(ls, func(l formLine) bool { return l.divider || l.section == "must" })
	if from < 0 || !ls[from].divider {
		from = 0
	}
	worker := ls[from:]
	first := slices.IndexFunc(worker, func(l formLine) bool { return l.text != "" || l.section == "must" })
	switch {
	case len(musts) == 0:
		refuse("must", "body", 1, "The body has no Must lines. Below the line --- write **Must** and lines M1, M2: the rules whose breaking makes the work wrong.")
	case first < 0 || worker[first].section != "must":
		tell("must_first", "body", 1, "Must does not come first for the worker. Move it right below the line ---, or to the start when there is no such line.")
	}
	for _, m := range musts {
		rest := strings.TrimPrefix(strings.TrimLeft(m.line.text, "*"), "M"+strconv.Itoa(m.n))
		if isPlaceholder(strings.TrimLeft(rest, ":. *")) {
			refuse("must_empty", "body", m.line.no, "M%d says nothing yet. Write the rule or take the line out.", m.n)
		}
	}
	none := !slices.ContainsFunc(acceptance, func(a string) bool { return !isPlaceholder(a) })
	if none {
		refuse("acceptance", "acceptance", 1, "There is no acceptance line. Write what must be true at the end, one line for each Must.")
	}
	marked := map[int]bool{}
	for _, a := range acceptance {
		for _, n := range mustMarks(a) {
			marked[n] = true
		}
	}
	for _, m := range musts {
		if !marked[m.n] && len(acceptance) > 0 {
			refuse("must_unproven", "body", m.line.no, "No acceptance line proves M%d. Add one that names M%d and says how it is seen.", m.n, m.n)
		}
	}
	for i, a := range acceptance {
		no, plain, said := i+1, unquoted(a), bare(a)
		same := slices.IndexFunc(musts, func(m must) bool { return !isPlaceholder(a) && said != "" && bare(m.line.text) == said })
		switch {
		case same >= 0 && !checkable(a):
			refuse("acceptance_copies", "acceptance", no, "Acceptance %d only repeats M%d. Say how it is seen: a test, a number, a file or a picture.", no, musts[same].n)
		case !checkable(a) && len(strings.Split(said, " ")) <= vagueWords && slices.ContainsFunc(saysGood, func(w string) bool { return hasPhrase(plain, w) }):
			refuse("acceptance_vague", "acceptance", no, "Acceptance %d says that it is good and not what is seen. Name a test, a number, a file or a picture.", no)
		}
		for _, n := range mustMarks(a) {
			if len(musts) > 0 && !slices.ContainsFunc(musts, func(m must) bool { return m.n == n }) {
				tell("must_unknown", "acceptance", no, "Acceptance %d names M%d, and the body has no M%d.", no, n, n)
			}
		}
	}
	// Only where it decides the work: a story under Why may mention a chat.
	outside := func(field string, line int, text string) {
		plain := unquoted(text)
		if i := slices.IndexFunc(pointingOutside, func(w string) bool { return hasPhrase(plain, w) }); i >= 0 && !namesSource(text) {
			refuse("points_outside", field, line, "“%s” points at something the worker does not have. Write the one sentence here.", pointingOutside[i])
		}
	}
	for _, l := range ls {
		if l.section == "must" || l.section == "do" {
			outside("body", l.no, l.text)
		}
	}
	for i, a := range acceptance {
		outside("acceptance", i+1, a)
	}

	if n := utf8.RuneCountInString(title); n > 100 {
		tell("title_long", "title", 1, "The title has %d characters. Aim at 100 or fewer.", n)
	}
	if strings.Contains(title, " and also ") || strings.Contains(title, "; ") || strings.Contains(title, " + ") {
		tell("title_two", "title", 1, "The title may hold two results. If they could land apart, make two tasks.")
	}
	if n := utf8.RuneCountInString(body); n > 3000 {
		tell("body_long", "body", 1, "The body has %d characters. Above 3,000 look whether it is two tasks.", n)
	}
	if len(musts) > 7 {
		tell("must_many", "body", 1, "There are %d Must lines. Keep those whose breaking makes the work wrong.", len(musts))
	}
	if len(acceptance) > 9 {
		tell("acceptance_many", "acceptance", 1, "There are %d acceptance lines. It may be two tasks.", len(acceptance))
	}
	if len(musts) > 0 && !slices.ContainsFunc(ls, func(l formLine) bool { return l.section == "today" }) {
		tell("today", "body", 1, "There is no Today: a worker has to find where to start.")
	}
	for _, l := range ls {
		if l.section == "why" || l.section == "open" {
			continue
		}
		plain := unquoted(l.text)
		if i := slices.IndexFunc(looseWords, func(w string) bool { return hasPhrase(plain, w) }); i >= 0 {
			tell("loose", "body", l.no, "“%s” leaves it to the reader. Name the things.", looseWords[i])
		}
	}
	return out
}

// refusing are the points that refuse.
func refusing(points []*taskv1.FormPoint) []*taskv1.FormPoint {
	return slices.DeleteFunc(slices.Clone(points), (*taskv1.FormPoint).GetOnlyTold)
}
