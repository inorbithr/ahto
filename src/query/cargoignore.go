package query

// The advisories a Rust project says it accepts (atlas/rfc/0009, 2026-12-28): the ignore
// lists of cargo audit and cargo deny, read at the graded commit. Three sources, each with
// the lock files it governs:
//
//	d/.cargo/audit.toml   [advisories] ignore    d/Cargo.lock (cargo audit reads the file
//	                                             of its working directory, no parent)
//	d/deny.toml           [advisories] ignore    d/Cargo.lock
//	a script              cargo audit --ignore   one exact form, see cargoscript.go
//
// Nothing is run or expanded. A scope that cannot be read with certainty applies nothing
// and says so. A finding one of them covers stays listed and is not graded. The work grows
// with the size of the files, never with ids times lock files.

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/deps"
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
	// maxAcceptedTotal is how many bytes of such files one commit may have.
	maxAcceptedTotal = 8 << 20
)

var rustsecID = regexp.MustCompile(`^RUSTSEC-\d{4}-\d{4,}$`)

// accepted is one entry of an ignore list: where it stands and what stands there.
type accepted struct{ text string }

func newAccepted(file string, line int, note string) *accepted {
	s := fmt.Sprintf("%s:%d", file, line)
	if note != "" {
		s += ": " + note
	}
	return &accepted{clean(s)} // the path is repository text too
}

// acceptedLists are the lists read, by lock file: at most one of cargo audit's file, one of
// cargo deny's and one of a script, each by advisory id. Lock files share a list.
type acceptedLists struct {
	locks    map[string]bool // every Cargo.lock of the commit that was parsed
	by       map[string][]map[string]*accepted
	n        int // entries read
	scripted bool
	warnings []string
}

func (l *acceptedLists) warn(format string, a ...any) {
	if len(l.warnings) < 100 {
		l.warnings = append(l.warnings, clean(words.Clip(fmt.Sprintf(format, a...), 1000)))
	}
}

// room counts one more entry, or says that there are too many.
func (l *acceptedLists) room(file string) bool {
	if l.n > MaxVEXRecords {
		return false
	}
	if l.n++; l.n > MaxVEXRecords {
		l.warn("%s: more than %d ignore entries, the rest are not applied", file, MaxVEXRecords)
		return false
	}
	return true
}

// covers returns the entries of one list of a lock file that hold every one of records, or
// one of others when there are none. Two lists do not add up: each tool reads its own.
func (l *acceptedLists) covers(lock string, records, others []string) []*accepted {
	for _, m := range l.by[lock] {
		var on []*accepted
		for _, id := range records {
			if a := m[id]; a != nil {
				on = append(on, a)
			}
		}
		if len(records) > 0 && len(on) == len(records) {
			return on
		}
		for _, id := range others {
			if a := m[strings.ToUpper(id)]; a != nil && len(records) == 0 {
				return []*accepted{a}
			}
		}
	}
	return nil
}

// some joins the first three and says how many more there are.
func some(s []string, sep string) string {
	if len(s) <= 3 {
		return strings.Join(s, sep)
	}
	return fmt.Sprintf("%s and %d more", strings.Join(s[:3], sep), len(s)-3)
}

// clean makes repository text one printable line.
func clean(s string) string { return strings.Join(strings.Fields(words.Printable(s)), " ") }

// note is the comment block right above line n (from 1) and its trailing comment, as one
// bounded line.
func note(lines []string, n int) string {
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
	return bounded(strings.Join(parts, " "))
}

func bounded(s string) string {
	s = clean(s)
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
	if err := deps.ReadTOML(data, &doc); err != nil {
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
	notes := map[int]string{} // by line: many ids may stand on one
	ids := map[string]*accepted{}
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
		n, key := at[id], strings.ToUpper(id)
		if n == 0 || ids[key] != nil {
			continue
		}
		if !l.room(file) {
			break
		}
		text, ok := notes[n]
		if !ok {
			text = note(lines, n)
			notes[n] = text
		}
		if reason != "" {
			text = bounded(text + " " + reason)
		}
		ids[key] = newAccepted(file, n, text)
	}
	if l.locks[lock] {
		l.by[lock] = append(l.by[lock], ids)
	}
}

var quotedID = regexp.MustCompile(`["']((?:RUSTSEC|CVE|GHSA)-[0-9A-Za-z-]+)["']`)

// apply sets aside the dependency findings that every product lock file's lists cover. A
// finding is covered when every RustSec record that matched the version is on a list: those
// cargo audit names, and no other record of the flaw, such as another crate's. A known
// exploited flaw is never set aside.
func (l *acceptedLists) apply(ctx context.Context, findings []Finding) {
	product := map[string]bool{}
	for lock := range l.locks {
		product[lock] = filerole.NonProduct(lock) == ""
	}
	for i := range findings {
		f := &findings[i]
		if !listable(f) {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		var records []string
		others := []string{f.CVE}
		for _, r := range f.Records {
			switch {
			case !r.Matched:
			case rustsecID.MatchString(r.ID):
				if !slices.Contains(records, r.ID) {
					records = append(records, r.ID)
				}
			default:
				others = append(others, r.ID)
			}
		}
		var where []string
		seen := map[*accepted]bool{}
		covered := true
		for _, p := range f.Paths {
			if isProduct, known := product[p]; known && !isProduct || !known && filerole.NonProduct(p) != "" {
				continue
			}
			on := l.covers(p, records, others)
			if len(on) == 0 {
				covered = false
				break
			}
			for _, a := range on {
				if !seen[a] {
					seen[a] = true
					where = append(where, a.text)
				}
			}
		}
		if covered && len(where) > 0 {
			f.Aside, f.AsideReason = AsideAcceptedByProject, some(where, "; ")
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
func (a *Analysis) readAccepted(ctx context.Context, r *Repo, commit git.OID, read ReadBlob) {
	if !slices.ContainsFunc(a.Findings, func(f Finding) bool { return listable(&f) }) {
		return
	}
	l := &acceptedLists{locks: map[string]bool{}, by: map[string][]map[string]*accepted{}}
	for _, m := range a.Manifests {
		if path.Base(m.Path) == "Cargo.lock" && m.Error == "" {
			l.locks[m.Path] = true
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
	now, total := time.Now(), 0
	for _, f := range files[:min(len(files), maxAcceptedFiles)] {
		base, dir := path.Base(f.Path), path.Dir(f.Path)
		audit := base == "audit.toml" && path.Base(dir) == ".cargo"
		if audit {
			dir = path.Dir(dir)
		}
		lock := path.Join(dir, "Cargo.lock")
		if (audit || base == "deny.toml") && !l.locks[lock] {
			continue
		}
		data, err := read(f.OID, MaxVEXBytes)
		if ctx.Err() != nil {
			return
		}
		if total += len(data); total > maxAcceptedTotal {
			l.warn("%s: the files that could hold an ignore list have over %d bytes, the rest are not read", f.Path, maxAcceptedTotal)
			break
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
	l.apply(ctx, a.Findings)
	a.VEX.Warnings = append(a.VEX.Warnings, l.warnings...)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
