package lake

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/git"
)

// Location is a lake directory other than lake.dir that a crawl writes some
// repositories into: the ones it names, and the ones under the organizations it names.
// Each location is a whole lake of its own, with its own marker, lock, manifest, mirrors
// and tables (atlas/rfc/0004, Locations).
type Location struct {
	// Dir is the lake directory. Required.
	Dir string `yaml:"dir"`
	// Repos are repositories, as a URL or host and path: github.com/torvalds/linux.
	Repos []string `yaml:"repos"`
	// Orgs are organizations or groups, as host and path: github.com/rust-lang. A
	// repository anywhere below one belongs to it. A local directory works too.
	Orgs []string `yaml:"orgs"`
}

// Placement is where a crawl writes one repository, and why.
type Placement struct {
	// Dir is the lake directory.
	Dir string
	// By is "repo", "org" or "default".
	By string
	// Match is the repository or organization that matched; empty for the default.
	Match string
}

// DirFor is the lake a crawl of the repository with this identity key writes into: the
// location that names the repository, else the location with the longest organization
// that holds it, else lake.dir.
func (s Settings) DirFor(identityKey string) Placement {
	best := Placement{Dir: s.Dir, By: "default"}
	for _, l := range s.Locations {
		for _, r := range l.Repos {
			if k, err := locationKey(r); err == nil && k == identityKey {
				return Placement{Dir: l.Dir, By: "repo", Match: k}
			}
		}
		for _, o := range l.Orgs {
			k, err := locationKey(o)
			if err == nil && strings.HasPrefix(identityKey, k+"/") && (best.By != "org" || len(k) > len(best.Match)) {
				best = Placement{Dir: l.Dir, By: "org", Match: k}
			}
		}
	}
	return best
}

// OpenAll opens for reading every lake of the settings: lake.dir first, then the
// locations in their order, each once. A lake not created yet is skipped; with none at
// all it is ErrNoLake. A query reads them as one (query.OpenLakes).
func OpenAll(ctx context.Context, s Settings) ([]*Lake, error) {
	dirs, err := lakeDirs(s)
	if err != nil {
		return nil, err
	}
	var out []*Lake
	for _, abs := range dirs {
		one := s
		one.Dir = abs
		l, err := Open(ctx, one, Read)
		if errors.Is(err, ErrNoLake) {
			continue
		}
		if err != nil {
			return closeAll(out, err)
		}
		out = append(out, l)
	}
	if len(out) == 0 {
		return nil, ErrNoLake
	}
	return out, nil
}

// lakeDirs are the absolute directories OpenAll opens, in its order, each once.
func lakeDirs(s Settings) ([]string, error) {
	dirs := []string{s.Dir}
	for _, l := range s.Locations {
		dirs = append(dirs, l.Dir)
	}
	var out []string
	seen := map[string]bool{}
	for _, d := range dirs {
		abs, err := filepath.Abs(d)
		if err != nil {
			return nil, fmt.Errorf("lake: %w", err)
		}
		if !seen[abs] {
			seen[abs] = true
			out = append(out, abs)
		}
	}
	return out, nil
}

// Head is what the LAKE marker and manifest/current of one lake directory say: which lake
// it is and which manifest is published.
type Head struct {
	LakeID string
	Seq    int64  // the current manifest's sequence; 0 for a lake with none published
	Name   string // its file name, as lakedir.Current names it; "" when Seq is 0
}

// ReadHead reads the Head of the lake in dir: two small files, no manifest is parsed and
// nothing is locked or kept open. It is the one reader of the marker and the pointer for
// callers that only need to know where a lake is (CurrentPosition, filelist.CurrentStamp).
// The error wraps fs.ErrNotExist when the marker is missing (a lake not made yet). A
// missing manifest/current is sequence 0 only when manifest/ holds no manifest; any
// other unreadable or unclear state is an error.
func ReadHead(dir string) (Head, error) {
	fsys := os.DirFS(dir)
	b, err := fs.ReadFile(fsys, markerFile)
	if err != nil {
		return Head{}, err
	}
	m, err := parseMarker(b)
	if err != nil {
		return Head{}, err
	}
	h := Head{LakeID: m.LakeID}
	b, err = fs.ReadFile(fsys, currentFile)
	if errors.Is(err, fs.ErrNotExist) {
		// loadCurrent: no pointer and no manifest is sequence 0; anything else is unclear.
		if seqs, serr := manifestSeqs(fsys); serr == nil && len(seqs) == 0 {
			return h, nil
		}
		return Head{}, fmt.Errorf("lake: %s: manifests but no %s", dir, currentFile)
	}
	if err != nil {
		return Head{}, err
	}
	name := strings.TrimSpace(string(b))
	seq, ok := parseManifestName(name)
	if !ok {
		return Head{}, fmt.Errorf("lake: %s names no manifest: %q", currentFile, name)
	}
	h.Seq, h.Name = seq, name
	return h, nil
}

// CurrentPosition is the Position that OpenAll would give now, read from the LAKE marker
// and manifest/current of each lake alone: two small files each, no manifest is parsed and
// no lake is locked or kept open. A reader that keeps a snapshot open (a warm query worker)
// asks it before each statement, so the statement never reads older data than the lake
// holds. ok is false when it cannot tell (an unreadable file, another layout): the caller
// then uses the position it already has.
func CurrentPosition(s Settings) (pos string, ok bool) {
	dirs, err := lakeDirs(s)
	if err != nil {
		return "", false
	}
	var parts []string
	for _, d := range dirs {
		h, err := ReadHead(d)
		if errors.Is(err, fs.ErrNotExist) {
			continue // a lake not made yet: OpenAll skips it
		}
		if err != nil {
			return "", false
		}
		parts = append(parts, fmt.Sprint(h.LakeID, ":", h.Seq))
	}
	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, " "), true
}

// OpenChanged is OpenAll for a reader that polls for a new manifest (the gateway and the
// query service): it returns the lakes with their current manifests and their position,
// the lake ids and manifest sequences in one string. When the position is held, the one
// the caller serves already, the lakes are closed again and ls is nil.
func OpenChanged(ctx context.Context, s Settings, held string) (ls []*Lake, ms []Manifest, at string, err error) {
	ls, err = OpenAll(ctx, s)
	if err != nil {
		return nil, nil, "", err
	}
	ms = make([]Manifest, len(ls))
	for i, l := range ls {
		ms[i] = l.Current()
	}
	at = Position(ls...)
	if held != "" && held == at {
		_, _ = closeAll(ls, nil)
		return nil, nil, at, nil
	}
	return ls, ms, at, nil
}

// Position names the snapshot ls hold: each lake's id and manifest sequence in one string.
// Two equal positions are the same data, so a reader that keeps a lake open (the gateway,
// the query service, a warm query worker) knows by it whether a new crawl published.
func Position(ls ...*Lake) string {
	pos := make([]string, len(ls))
	for i, l := range ls {
		m := l.Current()
		pos[i] = fmt.Sprint(m.LakeID, ":", m.Seq)
	}
	return strings.Join(pos, " ")
}

// closeAll closes ls and returns err.
func closeAll(ls []*Lake, err error) ([]*Lake, error) {
	for _, l := range ls {
		_ = l.Close()
	}
	return nil, err
}

// locationKey reads a repository or organization the way crawl reads its argument, so it
// compares with an identity key: host lower case, no scheme, no user, no trailing "/" or
// ".git". Host and path without a scheme is read as https.
func locationKey(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("empty")
	}
	raw := s
	if !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, ".") && !strings.Contains(s, ":") {
		raw = "https://" + s
	}
	n, err := git.NormalizeURL(raw)
	if err != nil {
		return "", err
	}
	return n.IdentityKey, nil
}

// validateLocations reports a location with no directory or nothing to hold, an entry
// that does not read as a repository or organization, and a repository or organization
// two locations both claim.
func (s Settings) validateLocations() []error {
	var errs []error
	seen := map[string]string{}
	for i, l := range s.Locations {
		at := fmt.Sprintf("lake.locations[%d]", i)
		if l.Dir == "" {
			errs = append(errs, fmt.Errorf("%s.dir: empty", at))
		}
		if len(l.Repos)+len(l.Orgs) == 0 {
			errs = append(errs, fmt.Errorf("%s: names no repos and no orgs", at))
		}
		for kind, list := range map[string][]string{"repos": l.Repos, "orgs": l.Orgs} {
			for j, e := range list {
				k, err := locationKey(e)
				if err == nil && kind == "repos" && !strings.Contains(k, "/") {
					err = errors.New("names a host, not a repository")
				}
				if err != nil {
					errs = append(errs, fmt.Errorf("%s.%s[%d]: %q: %w", at, kind, j, e, err))
					continue
				}
				key := kind + " " + k
				if prev, ok := seen[key]; ok {
					errs = append(errs, fmt.Errorf("%s.%s[%d]: %s is in %s too", at, kind, j, k, prev))
				}
				seen[key] = at
			}
		}
	}
	return errs
}

// Owners is the lake that owns each repository of ls, as OwnersOf says, from each lake's
// repositories table.
func Owners(ls []*Lake) (map[string]int, error) {
	repos := make([]map[string]RepositoryRow, len(ls))
	for i, l := range ls {
		rows, err := ReadTable[RepositoryRow](l, TableRepositories)
		if err != nil {
			return nil, err
		}
		repos[i] = LatestRepos(rows)
	}
	return OwnersOf(repos), nil
}

// LatestRepos is the row with the highest row_seq of each repository, by id.
func LatestRepos(rows []RepositoryRow) map[string]RepositoryRow {
	out := make(map[string]RepositoryRow, len(rows))
	for _, r := range rows {
		if old, ok := out[r.RepoID]; !ok || r.RowSeq > old.RowSeq {
			out[r.RepoID] = r
		}
	}
	return out
}

// OwnersOf is, given repos[i] the repositories of lake i (LatestRepos), the index of the
// lake that owns each one: the first where it is not removed (atlas/rfc/0004, "Reading
// several lakes"). Each lake mints its own ids, so one repository crawled into two lakes
// (a location added or moved) has two: a later lake's repository whose identity key an
// earlier lake already owns is owned by none, as is one removed in every lake. Two
// repositories of one lake with the same key (--as new) are both owned.
func OwnersOf(repos []map[string]RepositoryRow) map[string]int {
	owner := map[string]int{}
	keys := map[string]bool{}
	for i, rs := range repos {
		for id, r := range rs {
			if _, ok := owner[id]; ok || r.RemovedRun != nil || keys[r.IdentityKey] {
				continue
			}
			owner[id] = i
		}
		for id, r := range rs {
			if owner[id] == i && r.RemovedRun == nil {
				keys[r.IdentityKey] = true
			}
		}
	}
	return owner
}
