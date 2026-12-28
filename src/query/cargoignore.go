package query

// The advisories a Rust project says it accepts (atlas/rfc/0009, 2026-12-28): the ignore
// lists of cargo audit and cargo deny, read at the graded commit. Three sources, each with
// the lock files it governs:
//
//	d/.cargo/audit.toml   [advisories] ignore    d/Cargo.lock (cargo audit reads the file
//	                                             of its working directory, no parent)
//	d/deny.toml           [advisories] ignore    d/Cargo.lock
//	a script or CI file   cargo audit --ignore   see cargoscript.go
//
// Nothing is run or expanded. A scope that cannot be read with certainty applies nothing
// and says so. A finding one of them covers stays listed and is not graded.

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"

	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/words"
)

// AsideAcceptedByProject is Finding.Aside of an advisory on the project's own ignore list.
const AsideAcceptedByProject = "accepted_by_project"

const (
	// acceptedPattern matches the files that may hold an ignore list.
	acceptedPattern = `(^|/)(\.cargo/audit\.toml|deny\.toml)$|^(ci|scripts|\.github|\.ci|\.circleci|\.buildkite)/.*\.(sh|bash|yml|yaml)$|^[^/]*\.sh$|^(Makefile|justfile|\.gitlab-ci\.yml)$`
	// maxAcceptedFiles is how many such files of one commit are read.
	maxAcceptedFiles = 200
	// maxAcceptedNote is how many runes of a comment or reason a finding carries.
	maxAcceptedNote = 600
)

var rustsecID = regexp.MustCompile(`^RUSTSEC-\d{4}-\d{4,}$`)

// accepted is one entry of an ignore list: where it stands and what stands there.
type accepted struct {
	file string
	line int
	note string
}

func (a accepted) String() string {
	s := fmt.Sprintf("%s:%d", a.file, a.line)
	if a.note != "" {
		s += ": " + a.note
	}
	return clean(s) // the path is repository text too
}

// acceptedLists are the entries read, per lock file and advisory id.
type acceptedLists struct {
	locks    []string // every Cargo.lock of the commit that was parsed
	by       map[string]map[string]accepted
	n        int
	warnings []string
}

func (l *acceptedLists) warn(format string, a ...any) {
	if len(l.warnings) < 100 {
		l.warnings = append(l.warnings, clean(fmt.Sprintf(format, a...)))
	}
}

// add puts one entry on the list of a lock file; the first entry of an id stays.
func (l *acceptedLists) add(lock, id string, a accepted) {
	if !rustsecID.MatchString(id) && !strings.HasPrefix(id, "CVE-") && !strings.HasPrefix(id, "GHSA-") {
		return
	}
	if !slices.Contains(l.locks, lock) {
		return
	}
	if l.n >= MaxVEXRecords {
		if l.n == MaxVEXRecords {
			l.warn("%s: more than %d ignore entries, the rest are not applied", a.file, MaxVEXRecords)
			l.n++
		}
		return
	}
	m := l.by[lock]
	if m == nil {
		m = map[string]accepted{}
		l.by[lock] = m
	}
	key := strings.ToUpper(id)
	if _, ok := m[key]; !ok {
		m[key] = a
		l.n++
	}
}

// clean makes repository text one printable line.
func clean(s string) string { return strings.Join(strings.Fields(words.Printable(s)), " ") }

// note is the comment block right above line n (from 1), its trailing comment and the
// reason the entry itself gives, as one bounded line.
func note(lines []string, n int, reason string) string {
	i := n - 2
	for i >= 0 && strings.HasPrefix(strings.TrimSpace(lines[i]), "#") {
		i--
	}
	var parts []string
	for _, l := range lines[i+1 : max(n-1, i+1)] {
		parts = append(parts, strings.TrimLeft(strings.TrimSpace(l), "# "))
	}
	if _, c := cutComment(lines[n-1]); c != "" {
		parts = append(parts, strings.TrimLeft(c, "# "))
	}
	parts = append(parts, reason)
	s := clean(strings.Join(parts, " "))
	if utf8.RuneCountInString(s) > maxAcceptedNote {
		// The end of a block is where its author says why.
		r := []rune(s)
		s = "..." + string(r[len(r)-maxAcceptedNote:])
	}
	return s
}

// cutComment splits a TOML, YAML or shell line at the # that starts its comment: one
// outside quotes, at the start of the line or after a blank.
func cutComment(line string) (code, comment string) {
	var quote byte
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case c == '\\' && quote != '\'':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t'):
			return line[:i], line[i:]
		}
	}
	return line, ""
}

// tomlIgnore reads [advisories] ignore of cargo audit's audit.toml or cargo deny's
// deny.toml, which governs the lock file of the directory lock.
func (l *acceptedLists) tomlIgnore(file, lock string, data []byte, deny bool, now time.Time) {
	var doc struct {
		Advisories struct {
			Ignore []any `toml:"ignore"`
		} `toml:"advisories"`
	}
	if err := toml.Unmarshal(data, &doc); err != nil {
		l.warn("%s: not read, its ignore list is not applied: %v", file, err)
		return
	}
	if len(doc.Advisories.Ignore) > MaxVEXRecords {
		l.warn("%s: %d ignore entries is over the limit of %d, none are applied", file, len(doc.Advisories.Ignore), MaxVEXRecords)
		return
	}
	lines := strings.Split(string(data), "\n")
	// The line of each quoted id outside comments, the first time it stands.
	at := map[string]int{}
	for i, line := range lines {
		code, _ := cutComment(line)
		for _, m := range quotedID.FindAllStringSubmatch(code, -1) {
			if _, ok := at[m[1]]; !ok {
				at[m[1]] = i + 1
			}
		}
	}
	for _, v := range doc.Advisories.Ignore {
		var id, reason string
		switch e := v.(type) {
		case string:
			id = e
		case map[string]any:
			id, _ = e["id"].(string)
			reason, _ = e["reason"].(string)
			if !deny || id == "" { // a yanked crate is no advisory
				break
			}
			if _, ok := e["allow"]; ok {
				l.warn("%s: %s is not applied: an entry with allow covers some dependency paths only", file, id)
				continue
			}
			if x, ok := e["expiry"]; ok {
				day, err := time.Parse(time.DateOnly, fmt.Sprint(x))
				if err != nil || now.After(day.AddDate(0, 0, 1)) {
					l.warn("%s: %s is not applied: its expiry %v has passed or is not a date", file, id, x)
					continue
				}
			}
		}
		if n := at[id]; n > 0 {
			l.add(lock, id, accepted{file, n, note(lines, n, reason)})
		}
	}
}

var quotedID = regexp.MustCompile(`["']((?:RUSTSEC|CVE|GHSA)-[0-9A-Za-z-]+)["']`)

// apply sets aside the dependency findings every product lock file of which has a list
// with one of their ids. A known exploited flaw is never set aside.
func (l *acceptedLists) apply(findings []Finding) {
	for i := range findings {
		f := &findings[i]
		if !listable(f) {
			continue
		}
		ids := append([]string{f.ID, f.CVE}, append(slices.Clone(f.Aliases), f.Also...)...)
		var where []string
		covered := true
		for _, p := range f.Paths {
			if filerole.NonProduct(p) != "" {
				continue
			}
			m, found := l.by[p], false
			for _, id := range ids {
				if a, ok := m[strings.ToUpper(id)]; ok && id != "" {
					if s := a.String(); !slices.Contains(where, s) {
						where = append(where, s)
					}
					found = true
					break
				}
			}
			covered = covered && found
		}
		if covered && len(where) > 0 {
			f.Aside, f.AsideReason = AsideAcceptedByProject, strings.Join(where, "; ")
		}
	}
}

// listable says whether a project's cargo list could set f aside.
func listable(f *Finding) bool {
	return f.Kind == KindDependency && f.Ecosystem == "crates.io" && f.Aside == "" && !f.KEV
}

// readAccepted reads the project's cargo ignore lists at commit and sets aside what they
// cover. It reads nothing when no finding could be covered. A file that cannot be read is
// a warning, never a failed analysis. Unlike an accepted record of security.vex.yaml, an
// entry holds when a fix is known: the lists are written by maintainers who know it.
func (a *Analysis) readAccepted(ctx context.Context, r *Repo, commit git.OID, read func(git.OID) ([]byte, error)) {
	if !slices.ContainsFunc(a.Findings, func(f Finding) bool { return listable(&f) }) {
		return
	}
	l := &acceptedLists{by: map[string]map[string]accepted{}}
	for _, m := range a.Manifests {
		if path.Base(m.Path) == "Cargo.lock" && m.Error == "" {
			l.locks = append(l.locks, m.Path)
		}
	}
	if len(l.locks) == 0 {
		return
	}
	files, truncated, err := r.FilesMatching(ctx, commit, acceptedPattern)
	if err != nil {
		l.warn("the project's ignore lists were not looked up: %v", err)
	}
	if truncated || len(files) > maxAcceptedFiles {
		l.warn("over %d files could hold an ignore list, the rest are not read", maxAcceptedFiles)
	}
	// The files made to hold a list come first, so that many scripts cannot push them out.
	slices.SortStableFunc(files, func(x, y ManifestFile) int {
		return boolInt(path.Ext(y.Path) == ".toml") - boolInt(path.Ext(x.Path) == ".toml")
	})
	now := time.Now()
	for _, f := range files[:min(len(files), maxAcceptedFiles)] {
		base, dir := path.Base(f.Path), path.Dir(f.Path)
		audit := base == "audit.toml" && path.Base(dir) == ".cargo"
		if audit {
			dir = path.Dir(dir)
		}
		lock := path.Join(dir, "Cargo.lock")
		if (audit || base == "deny.toml") && !slices.Contains(l.locks, lock) {
			continue
		}
		data, err := read(f.OID)
		if ctx.Err() != nil {
			return
		}
		switch {
		case err != nil:
			l.warn("%s: not read: %v", f.Path, err)
		case len(data) > MaxVEXBytes:
			l.warn("%s: %d bytes is over the %d byte limit, not read", f.Path, len(data), MaxVEXBytes)
		case audit || base == "deny.toml":
			l.tomlIgnore(f.Path, lock, data, !audit, now)
		default:
			l.script(f.Path, data)
		}
	}
	l.apply(a.Findings)
	a.VEX.Warnings = append(a.VEX.Warnings, l.warnings...)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
