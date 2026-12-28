package query

// What a script says to `cargo audit --ignore`. A script is a program, and what it does
// cannot be read from its text in general. So exactly one form is applied, line by line, the
// one of auditHead to auditTail: lists of --ignore arguments, and a loop over the lock files
// that gives each one list. Only the names of its variables, the ids, the arms and comments
// may differ (a name starts with a letter: bash sets $_ itself). Any other script or CI file that ignores advisories applies nothing and is
// named in a warning: .cargo/audit.toml holds the same list as data.

import (
	"bytes"
	"path"
	"regexp"
	"slices"
	"strings"
)

// The form, without comments, blank lines and indentation. <name> is a variable: the same at
// every place, and no two the same. Between the head and the loop stand the lists, between
// the loop and the tail the case arms.
var (
	auditHead = strings.Split(`#!/usr/bin/env bash
set -e
<here>="$(dirname "$0")"
<root>="$(readlink -f "${<here>}/..")"
cd "${<root>}"
<filter>="grep -Ev '│|└|├|─'"
while [[ -n $1 ]]; do
if [[ $1 = "--display-dependency-trees" ]]; then
<filter>="cat"
shift
fi
done`, "\n")
	auditLoop = strings.Split(`<locks>="$(git ls-files ':**Cargo.lock')"
for <lock> in $<locks>; do
<args>=()
case "$<lock>" in`, "\n")
	auditTail = strings.Split(`esac
echo "--- [$<lock>]: cargo audit ${<args>[*]}"
set +e
(
cd "$(dirname "$<lock>")"
cargo audit --color always "${<args>[@]}" </dev/null
) | $<filter>
<status>=("${PIPESTATUS[@]}")
set -e
<code>="${<status>[0]}"
if [[ $<code> -ne 0 ]]; then
exit "$<code>"
fi
done`, "\n")
)

var (
	ignoreInText = regexp.MustCompile(`--ignore[ =\t]+["']?(RUSTSEC-\d{4}-\d{4,})`)
	ignoreLine   = regexp.MustCompile(`^--ignore (RUSTSEC-\d{4}-\d{4,})([ \t]+#.*)?$`)
	listStart    = regexp.MustCompile(`^([a-z][a-z0-9_]*)=\($`)
	armList      = regexp.MustCompile(`^([a-z][a-z0-9_]*)=\("\$\{([a-z][a-z0-9_]*)\[@\]\}"\)$`)
	// plainPath is a path that an unquoted $variable and git's output leave as it is.
	plainPath = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]*$`)
)

// auditScript reads the lines of a script against the form.
type auditScript struct {
	lines []string // of the file
	at    int      // index of the next line to read
	names map[string]string
}

// next is the next line that is no comment and not empty, without its indentation, and its
// number from 1. The first line is one: it says which shell runs the file.
func (s *auditScript) next() (string, int) {
	for s.at < len(s.lines) {
		line := strings.Trim(s.lines[s.at], " \t")
		s.at++
		if line != "" && (line[0] != '#' || s.at == 1) {
			return line, s.at
		}
	}
	return "", s.at
}

// name binds a variable of the form to the name it has in the script.
func (s *auditScript) name(as, name string) bool {
	if have, ok := s.names[as]; ok {
		return have == name
	}
	for _, other := range s.names {
		if other == name {
			return false
		}
	}
	s.names[as] = name
	return name != ""
}

// match says whether line is the line form of the form.
func (s *auditScript) match(form, line string) bool {
	for {
		fixed, rest, variable := strings.Cut(form, "<")
		// "</dev/null" is the one < of the form that starts no variable.
		if variable && strings.HasPrefix(rest, "/") {
			return line == form
		}
		var ok bool
		if line, ok = strings.CutPrefix(line, fixed); !ok {
			return false
		}
		if !variable {
			return line == ""
		}
		as, after, _ := strings.Cut(rest, ">")
		end := 0
		for end < len(line) && (line[end] >= 'a' && line[end] <= 'z' || end > 0 && (line[end] == '_' || line[end] >= '0' && line[end] <= '9')) {
			end++
		}
		if !s.name(as, line[:end]) {
			return false
		}
		line, form = line[end:], after
	}
}

func (s *auditScript) all(form []string) bool {
	for _, f := range form {
		if line, _ := s.next(); !s.match(f, line) {
			return false
		}
	}
	return true
}

// auditArm is a case arm: a lock file or *, and the list it takes.
type auditArm struct{ lock, list string }

// read returns the lists by name, with the line of each id, and the arms, the last one *.
func (s *auditScript) read() (lists map[string]map[string]int, arms []auditArm, ok bool) {
	if !s.all(auditHead) {
		return nil, nil, false
	}
	lists = map[string]map[string]int{}
	for {
		at := s.at
		line, _ := s.next()
		m := listStart.FindStringSubmatch(line)
		if m == nil {
			s.at = at
			break
		}
		if !s.name("list "+m[1], m[1]) || lists[m[1]] != nil || len(lists) >= 100 {
			return nil, nil, false
		}
		ids := map[string]int{}
		for {
			line, n := s.next()
			if line == ")" {
				break
			}
			id := ignoreLine.FindStringSubmatch(line)
			if id == nil {
				return nil, nil, false
			}
			if ids[id[1]] == 0 {
				ids[id[1]] = n
			}
		}
		lists[m[1]] = ids
	}
	if !s.all(auditLoop) {
		return nil, nil, false
	}
	for len(arms) == 0 || arms[len(arms)-1].lock != "*" {
		line, _ := s.next()
		lock, isArm := strings.CutSuffix(line, ")")
		line, _ = s.next()
		m := armList.FindStringSubmatch(line)
		end, _ := s.next()
		if !isArm || m == nil || m[1] != s.names["args"] || lists[m[2]] == nil || end != ";;" {
			return nil, nil, false
		}
		arms = append(arms, auditArm{lock, m[2]})
	}
	if !s.all(auditTail) {
		return nil, nil, false
	}
	line, _ := s.next()
	return lists, arms, line == ""
}

// script reads one script or CI file's cargo audit --ignore arguments.
func (l *acceptedLists) script(file string, data []byte) {
	if !bytes.Contains(data, []byte("--ignore")) || !bytes.Contains(data, []byte("audit")) || !ignoreInText.Match(data) {
		return
	}
	s := &auditScript{lines: strings.Split(string(data), "\n"), names: map[string]string{}}
	lists, arms, ok := s.read()
	// The form changes to the directory above the script's: that has to be the root.
	ok = ok && !l.scripted && path.Dir(path.Dir(file)) == "." && path.Dir(file) != "."
	of := map[string]string{} // lock file to list
	for _, a := range arms {
		if a.lock == "*" {
			break
		}
		if !l.locks[a.lock] || !plainPath.MatchString(a.lock) {
			ok = false
			break
		}
		if _, first := of[a.lock]; !first {
			of[a.lock] = a.list
		}
	}
	if !ok {
		l.notApplied(file, s.lines)
		return
	}
	l.scripted = true
	entries := map[string]map[string]*accepted{}
	for name, ids := range lists {
		m := map[string]*accepted{}
		for id, n := range ids {
			if l.room(file) {
				m[id] = newAccepted(file, n, note(s.lines, n))
			}
		}
		entries[name] = m
	}
	for lock := range l.locks {
		list, named := of[lock]
		if !named {
			if !plainPath.MatchString(lock) {
				continue // the loop's words are not this path
			}
			list = arms[len(arms)-1].list
		}
		l.by[lock] = append(l.by[lock], entries[list])
	}
}

// notApplied names the ids that a script ignores in a form that is not read.
func (l *acceptedLists) notApplied(file string, lines []string) {
	var ids []string
	seen := map[string]bool{}
	for _, line := range lines {
		if !strings.Contains(line, "--ignore") {
			continue
		}
		code, _ := cutComment(line)
		for _, m := range ignoreInText.FindAllStringSubmatch(code, -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				ids = append(ids, m[1])
			}
		}
	}
	if len(ids) == 0 {
		return
	}
	slices.Sort(ids)
	l.warn("%s also ignores %d advisories for cargo audit (%s); ahto does not apply them from a script. Put them into .cargo/audit.toml, which cargo audit reads too", file, len(ids), some(ids, ", "))
}
