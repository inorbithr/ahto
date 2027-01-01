package git

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

// GrepLine is a line `git grep` found: the path in the commit's tree, the line number
// from 1, and the line without its line ending.
type GrepLine struct {
	Path string
	Line int
	Text string
}

// errGrepFull stops git grep once it found max lines.
var errGrepFull = errors.New("git grep: enough lines")

// Grep runs `git grep` on the text files of commit for the lines that hold every word,
// as fixed strings, ignoring case. A word with line feeds in it is that many alternatives,
// one of which a line holds. path, when set, is one file or folder to read, taken as it is
// written (no pattern). It returns the first max lines in path and line order, and whether
// there are more. No line found is not an error.
func (r *Runner) Grep(ctx context.Context, gitDir string, commit OID, words []string, path string, max int) ([]GrepLine, bool, error) {
	// Like Blame, the commit is checked to be an object id so it never reads as an option.
	if _, _, err := ParseOID(string(commit)); err != nil {
		return nil, false, err
	}
	if len(words) == 0 || max <= 0 {
		return nil, false, nil
	}
	args := []string{"-c", "core.quotePath=false", "grep", "-I", "-n", "-i", "-F", "-z", "--no-color"}
	for i, w := range words {
		if i > 0 {
			args = append(args, "--and")
		}
		if !strings.Contains(w, "\n") {
			args = append(args, "-e", w)
			continue
		}
		args = append(args, "(")
		for j, alt := range strings.Split(w, "\n") {
			if j > 0 {
				args = append(args, "--or")
			}
			args = append(args, "-e", alt)
		}
		args = append(args, ")")
	}
	args = append(args, string(commit), "--")
	if path != "" {
		args = append(args, ":(literal)"+path)
	}
	prefix := string(commit) + ":"
	var out []GrepLine
	// With -z each line is "<commit>:<path>\0<line>\0<text>\n".
	err := r.lines(ctx, gitDir, nil, func(rec []byte) error {
		path, rest, ok := bytes.Cut(rec, []byte{0})
		if !ok {
			return nil // a path with a line feed: not worth a search hit
		}
		num, text, ok := bytes.Cut(rest, []byte{0})
		n, isNum := lineNumber(num)
		if !ok || !isNum || !bytes.HasPrefix(path, []byte(prefix)) {
			return nil
		}
		if len(out) == max {
			return errGrepFull
		}
		out = append(out, GrepLine{Path: string(path[len(prefix):]), Line: n, Text: LineText(bytes.TrimSuffix(text, []byte{'\r'}), words)})
		return nil
	}, args...)
	switch {
	case errors.Is(err, errGrepFull):
		return out, true, nil
	case ExitCode(err) == 1:
		return nil, false, nil
	}
	return out, false, err
}

// lineText is the most bytes of a line that a hit keeps: an answer shows a few hundred characters of it.
const lineText = 8 << 10

// LineText is the text a hit keeps of a line: all of it, or of a longer one lineText bytes around the first of words
// (with a line feed between the alternatives of one, as Grep takes them), ignoring ASCII case.
func LineText(line []byte, words []string) string {
	if len(line) <= lineText {
		return string(line)
	}
	low, first := asciiLower(line), len(line)
	for _, w := range words {
		for alt := range strings.SplitSeq(w, "\n") {
			if i := bytes.Index(low[:first], asciiLower([]byte(alt))); i >= 0 {
				first = i // a word that starts before it and ends after it starts within the bytes kept in front
			}
		}
	}
	if first == len(line) {
		first = 0
	}
	from := max(0, min(first-lineText/4, len(line)-lineText))
	to := from + lineText
	for from > 0 && from < to && !utf8.RuneStart(line[from]) {
		from++
	}
	for to < len(line) && to > from && !utf8.RuneStart(line[to]) {
		to--
	}
	return string(line[from:to])
}

func asciiLower(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}

// lineNumber is the line number git grep printed, if it is one.
func lineNumber(b []byte) (int, bool) {
	n, err := strconv.Atoi(string(b))
	return n, err == nil && n > 0
}
