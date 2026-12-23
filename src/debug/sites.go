package debug

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/inorbithr/ahto/src/debug/rewrite"
)

// siteLine is one site of a file, as the table keeps it.
type siteLine struct {
	Line int      `json:"line"`
	Func string   `json:"func,omitempty"`
	Vars []string `json:"vars,omitempty"`
}

// errNoSite is a probe asked for a line its build has no site on. Its text says why.
type errNoSite struct{ msg string }

func (e errNoSite) Error() string { return e.msg }

// putSites stores sites of a build, grouped by file, with the commit they are of ("" when it is not
// said). reset first drops the build's table,
// so a rebuild of the same version replaces it; without it only the files named are
// replaced, which lets a large table arrive in several requests.
func (st *Store) putSites(ctx context.Context, service, version, commit string, reset bool, sites []rewrite.Site) error {
	byFile := map[string][]siteLine{}
	for _, s := range sites {
		byFile[s.File] = append(byFile[s.File], siteLine{Line: s.Line, Func: s.Func, Vars: s.Vars})
	}
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if reset {
		if _, err := tx.ExecContext(ctx, `DELETE FROM debug_sites WHERE service = ? AND version = ?`, service, version); err != nil {
			return err
		}
	}
	now := st.nowUS()
	for file, lines := range byFile {
		sort.Slice(lines, func(i, j int) bool { return lines[i].Line < lines[j].Line })
		b, err := json.Marshal(lines)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM debug_sites WHERE service = ? AND version = ? AND file = ?`, service, version, file); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO debug_sites (service, version, file, n, sites, received_us, commit_id) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			service, version, file, len(lines), string(b), now, commit); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// siteCommits is the commits the site tables of a build name.
func (st *Store) siteCommits(ctx context.Context, service, version string) ([]string, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT DISTINCT commit_id FROM debug_sites WHERE service = ? AND version = ? AND commit_id <> ''`,
		service, version)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// sitesOf answers the sites of the files of a build that match file by path suffix, and
// whether the build has a table at all. Files of a commit that keep refuses are left out; a nil keep
// takes all.
func (st *Store) sitesOf(ctx context.Context, service, version, file string, keep func(commit string) bool) (known bool, name string, lines []siteLine, files int, err error) {
	rows, err := st.db.QueryContext(ctx, `SELECT file, sites, commit_id FROM debug_sites WHERE service = ? AND version = ?`, service, version)
	if err != nil {
		return false, "", nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var f, js, commit string
		if err := rows.Scan(&f, &js, &commit); err != nil {
			return false, "", nil, 0, err
		}
		if keep != nil && !keep(commit) {
			continue
		}
		known = true
		files++
		if samePath(f, file) {
			name = f
			if err := json.Unmarshal([]byte(js), &lines); err != nil {
				return false, "", nil, 0, err
			}
		}
	}
	return known, name, lines, files, rows.Err()
}

// samePath is the probe SDK's rule for a file: equal, or one ends in "/" plus the other.
func samePath(a, b string) bool {
	a, b = strings.ReplaceAll(a, `\`, "/"), strings.TrimPrefix(strings.ReplaceAll(b, `\`, "/"), "/")
	if a == "" || b == "" {
		return false
	}
	return a == b || strings.HasSuffix(a, "/"+b) || strings.HasSuffix(b, "/"+a)
}

// checkSite refuses a probe on a line its build has no site on. A build with no table, or
// no version, is not checked: it may be older than the wrapper.
func (st *Store) checkSite(ctx context.Context, p probeRow, keep func(commit string) bool) error {
	if p.Version == "" {
		return nil
	}
	known, name, lines, files, err := st.sitesOf(ctx, p.Service, p.Version, p.File, keep)
	if err != nil || !known {
		return err
	}
	if name == "" {
		return errNoSite{fmt.Sprintf("build %s of %s has no probe site in %s: its site table lists %d files, and none is that path",
			p.Version, p.Service, p.File, files)}
	}
	if slices.ContainsFunc(lines, func(l siteLine) bool { return l.Line == int(p.Line) }) {
		return nil
	}
	return errNoSite{fmt.Sprintf("line %d of %s has no probe site in build %s: a site goes before a statement, so a comment, a blank line, a declaration or the middle of a statement has none%s",
		p.Line, name, p.Version, nearest(lines, int(p.Line)))}
}

// nearest names the lines with a site closest to line, for an error.
func nearest(lines []siteLine, line int) string {
	if len(lines) == 0 {
		return "; the file has no sites"
	}
	i := sort.Search(len(lines), func(i int) bool { return lines[i].Line >= line })
	var near []int
	if i > 0 {
		near = append(near, lines[i-1].Line)
	}
	if i < len(lines) {
		near = append(near, lines[i].Line)
	}
	return "; the nearest lines with a site are " + strings.Join(strings.Fields(strings.Trim(fmt.Sprint(near), "[]")), " and ")
}
