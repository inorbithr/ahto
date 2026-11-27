package git

import (
	"bytes"
	"strings"
)

// Mailmap is a parsed .mailmap (gitmailmap(5)): it maps the name and email a commit
// carries to the person's proper name and email, as `git log --use-mailmap` and
// `git shortlog` do. The zero value and nil map nothing.
type Mailmap struct {
	// byEmail holds the entries that match a commit email alone; byName the ones that
	// match a commit name and email, keyed by the lowercase email and then the lowercase name.
	byEmail map[string]mailEntry
	byName  map[string]map[string]mailEntry
}

// mailEntry is the proper name and email of one line; an empty part is kept as committed.
type mailEntry struct{ name, email string }

// ParseMailmap reads a .mailmap blob. Each line is one of
//
//	Proper Name <commit@email>
//	<proper@email> <commit@email>
//	Proper Name <proper@email> <commit@email>
//	Proper Name <proper@email> Commit Name <commit@email>
//
// with # starting a comment. Emails match without regard to case, as git matches them, and
// so do names. A later line for the same commit email (and name) overrides the parts it
// gives of an earlier one, as git's add_mapping does. A line with no email in angle
// brackets is skipped.
func ParseMailmap(b []byte) *Mailmap {
	m := &Mailmap{byEmail: map[string]mailEntry{}, byName: map[string]map[string]mailEntry{}}
	for line := range bytes.SplitSeq(b, []byte{'\n'}) {
		if i := bytes.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		name1, email1, rest, ok := mailPart(string(line))
		if !ok {
			continue
		}
		name2, email2, _, two := mailPart(rest)
		var e mailEntry
		var cname, cemail string
		if two {
			e, cname, cemail = mailEntry{name1, email1}, name2, email2
		} else {
			e, cemail = mailEntry{name: name1}, email1
		}
		key := strings.ToLower(cemail)
		if cname == "" {
			m.byEmail[key] = merge(m.byEmail[key], e)
			continue
		}
		if m.byName[key] == nil {
			m.byName[key] = map[string]mailEntry{}
		}
		n := strings.ToLower(cname)
		m.byName[key][n] = merge(m.byName[key][n], e)
	}
	return m
}

// merge is a with the parts b gives put over it.
func merge(a, b mailEntry) mailEntry {
	if b.name != "" {
		a.name = b.name
	}
	if b.email != "" {
		a.email = b.email
	}
	return a
}

// mailPart cuts "Name <email>" from the front of s: the trimmed name (may be empty), the
// email and what follows. ok is false when s has no <...>.
func mailPart(s string) (name, email, rest string, ok bool) {
	open := strings.IndexByte(s, '<')
	if open < 0 {
		return "", "", "", false
	}
	end := strings.IndexByte(s[open:], '>')
	if end < 0 {
		return "", "", "", false
	}
	return strings.TrimSpace(s[:open]), strings.TrimSpace(s[open+1 : open+end]), s[open+end+1:], true
}

// Map is the proper name and email of a commit's name and email, and whether a line of the
// map matched. A line that matches the name and email wins over one that matches the
// email alone; a part the line leaves empty stays as committed.
func (m *Mailmap) Map(name, email string) (string, string, bool) {
	if m == nil {
		return name, email, false
	}
	key := strings.ToLower(email)
	e, ok := m.byName[key][strings.ToLower(name)]
	if !ok {
		e, ok = m.byEmail[key]
	}
	if !ok {
		return name, email, false
	}
	if e.name != "" {
		name = e.name
	}
	if e.email != "" {
		email = e.email
	}
	return name, email, true
}

// Len is the number of lines the map holds.
func (m *Mailmap) Len() int {
	if m == nil {
		return 0
	}
	n := len(m.byEmail)
	for _, names := range m.byName {
		n += len(names)
	}
	return n
}

// SignedOffBy is the name of the first Signed-off-by trailer of a commit message, empty
// when it has none or the trailer names no one.
func SignedOffBy(message string) string {
	for line := range strings.SplitSeq(message, "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "Signed-off-by:")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if i := strings.IndexByte(v, '<'); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		if v != "" {
			return v
		}
	}
	return ""
}
