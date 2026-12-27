package crawl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/inorbithr/ahto/src/lake"
)

// Catalog is the repositories and remotes of a lake's current manifest (atlas/rfc/0004,
// Incremental and dedup design). A repository is found by the identity key of its URL;
// `--as` names one by id or display name, or forces a new one.
type Catalog struct {
	repos   map[string]lake.RepositoryRow
	remotes []lake.RemoteRow
	// from is the index of the lake each repository's row came from, when the catalog
	// reads several.
	from map[string]int
	// forgotten are the repositories storage gc took out of the lakes. Only AnyKey knows them:
	// no list, lookup or crawl finds one.
	forgotten []lake.Forgotten
}

// NewCatalog is a catalog of the given repositories, as LoadCatalog would hold them.
func NewCatalog(rows ...lake.RepositoryRow) *Catalog {
	c := &Catalog{repos: make(map[string]lake.RepositoryRow, len(rows)), from: map[string]int{}}
	for _, r := range rows {
		c.repos[r.RepoID] = r
	}
	return c
}

// AsNew is the --as value that forces a new repository.
const AsNew = "new"

// LoadCatalog reads the repositories and remotes tables of the current manifest. For a
// repository the row with the highest row_seq wins. Over several lakes (lake.OpenAll) a
// repository's row and remotes come from the lake that owns it (lake.OwnersOf), else, for
// one removed in every lake, the first lake that has it: the lake a query reads it from
// (query.OpenLakes). A repository a later lake holds under another id is left out.
func LoadCatalog(ls ...*lake.Lake) (*Catalog, error) {
	c := &Catalog{repos: map[string]lake.RepositoryRow{}, from: map[string]int{}}
	var remotes [][]lake.RemoteRow
	latest := make([]map[string]lake.RepositoryRow, len(ls))
	for i, l := range ls {
		one, err := loadCatalog(l)
		if err != nil {
			return nil, err
		}
		latest[i] = one.repos
		remotes = append(remotes, one.remotes)
		c.forgotten = append(c.forgotten, one.forgotten...)
	}
	owner := lake.OwnersOf(latest)
	for i, rs := range latest {
		for id, r := range rs {
			o, owned := owner[id]
			if _, seen := c.repos[id]; owned && o == i || !owned && !seen && r.RemovedRun != nil {
				c.repos[id], c.from[id] = r, i
			}
		}
	}
	for i, rs := range remotes {
		for _, r := range rs {
			if c.from[r.RepoID] == i {
				c.remotes = append(c.remotes, r)
			}
		}
	}
	return c, nil
}

// loadCatalog is the catalog of one lake.
func loadCatalog(l *lake.Lake) (*Catalog, error) {
	rows, err := lake.ReadTable[lake.RepositoryRow](l, lake.TableRepositories)
	if err != nil {
		return nil, err
	}
	c := &Catalog{repos: lake.LatestRepos(rows)}
	for id, r := range c.repos {
		r.DisplayName = lake.DisplayName(r.DisplayName, r.IdentityKey)
		c.repos[id] = r
	}
	if c.remotes, err = lake.ReadTable[lake.RemoteRow](l, lake.TableRemotes); err != nil {
		return nil, err
	}
	if c.forgotten, err = l.Forgotten(); err != nil {
		return nil, err
	}
	return c, nil
}

// Lake is the index, among the lakes LoadCatalog read, of the lake the repository's row
// came from; 0 for one it does not know.
func (c *Catalog) Lake(repoID string) int {
	return c.from[repoID]
}

// Repos returns the latest row of every repository, removed ones too, by display name.
func (c *Catalog) Repos() []lake.RepositoryRow {
	out := make([]lake.RepositoryRow, 0, len(c.repos))
	for _, r := range c.repos {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DisplayName != out[j].DisplayName {
			return out[i].DisplayName < out[j].DisplayName
		}
		return out[i].RepoID < out[j].RepoID
	})
	return out
}

// Remotes returns the remotes of a repository, by URL.
func (c *Catalog) Remotes(repoID string) []lake.RemoteRow {
	var out []lake.RemoteRow
	for _, r := range c.remotes {
		if r.RepoID == repoID {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].URL < out[j].URL })
	return out
}

// ErrAmbiguousName is the error of Find for a name that more than one repository has.
var ErrAmbiguousName = errors.New("ambiguous repository name")

// AmbiguousError is the error of Find for a name that more than one repository has: it
// holds the name and the ids of the repositories it matches (sorted), so a caller answers
// with them, matched by type and not by message. It is one of ErrAmbiguousName.
type AmbiguousError struct {
	Name       string
	Candidates []string
}

func (e AmbiguousError) Error() string {
	return fmt.Sprintf("%v: %d repositories are named %q; name one by its id", ErrAmbiguousName, len(e.Candidates), e.Name)
}
func (e AmbiguousError) Unwrap() error { return ErrAmbiguousName }

// UnknownRepo is the error for a name or id that is no repository of the lake. A removed one gets
// the same text as one that never was.
func UnknownRepo(name string) error {
	return fmt.Errorf("no repository %q in the lake; `ahto repo list` or ListRepositories lists them", name)
}

// Find returns the repository that name names: its id, or its display name when exactly
// one repository that is not removed has it. A name that is not a whole display name may
// be its end, as owner/name or a URL is: github.com/owner/name is found by owner/name and
// by https://github.com/owner/name.git.
func (c *Catalog) Find(name string) (lake.RepositoryRow, error) {
	if r, ok := c.repos[name]; ok {
		return r, nil
	}
	var found []lake.RepositoryRow
	for _, r := range c.Repos() {
		if r.RemovedRun == nil && named(r, name) {
			found = append(found, r)
		}
	}
	if tail := nameTail(name); len(found) == 0 && tail != "" {
		for _, r := range c.Repos() {
			if r.RemovedRun == nil && endsIn(r, tail) {
				found = append(found, r)
			}
		}
	}
	switch len(found) {
	case 0:
		return lake.RepositoryRow{}, UnknownRepo(name)
	case 1:
		return found[0], nil
	}
	ids := make([]string, len(found))
	for i, r := range found {
		ids[i] = r.RepoID
	}
	sort.Strings(ids)
	return lake.RepositoryRow{}, AmbiguousError{Name: name, Candidates: ids}
}

// UnnamedError is the error of Select for no name when the lake does not hold exactly one
// repository. Candidates are the ids of the repositories its text names (none when there are too
// many to list), so whoever passes the error on can judge what it says.
type UnnamedError struct {
	What       string // what names a repository, such as "--repo"
	Count      int
	Names      []string
	Candidates []string
}

func (e UnnamedError) Error() string {
	msg := fmt.Sprintf("the lake has %d repositories; name one with %s", e.Count, e.What)
	if len(e.Names) > 0 {
		msg += ": " + strings.Join(e.Names, ", ")
	}
	return msg
}

// Select is Find for a name, and for an empty name the one repository that is not
// removed; what names it is said in the error, such as "--repo".
func (c *Catalog) Select(name, what string) (lake.RepositoryRow, error) {
	if name != "" {
		return c.Find(name)
	}
	var live []lake.RepositoryRow
	for _, r := range c.Repos() {
		if r.RemovedRun == nil {
			live = append(live, r)
		}
	}
	if len(live) != 1 {
		names, ids := repoNames(live)
		return lake.RepositoryRow{}, UnnamedError{What: what, Count: len(live), Names: names, Candidates: ids}
	}
	return live[0], nil
}

// repoNames lists up to 20 repositories by the name they are shown by, and their ids, so a
// caller that named none can name one in its next call without listing them first.
func repoNames(rows []lake.RepositoryRow) (names, ids []string) {
	if len(rows) == 0 || len(rows) > 20 {
		return nil, nil
	}
	names, ids = make([]string, len(rows)), make([]string, len(rows))
	for i, r := range rows {
		names[i], ids[i] = lake.DisplayName(r.DisplayName, r.IdentityKey), r.RepoID
	}
	sort.Strings(names)
	sort.Strings(ids)
	return names, ids
}

// byIdentity returns the repository that is not removed with the identity key.
func (c *Catalog) byIdentity(key string) (lake.RepositoryRow, bool) {
	for _, r := range c.Repos() {
		if r.RemovedRun == nil && r.IdentityKey == key {
			return r, true
		}
	}
	return lake.RepositoryRow{}, false
}

// remote returns the remote of a repository with the fetch URL.
func (c *Catalog) remote(repoID, url string) (lake.RemoteRow, bool) {
	for _, r := range c.remotes {
		if r.RepoID == repoID && r.URL == url {
			return r, true
		}
	}
	return lake.RemoteRow{}, false
}

// identity is what a crawl writes to repositories and remotes, if anything.
type identity struct {
	repo      lake.RepositoryRow
	remote    lake.RemoteRow
	newRepo   bool
	newRemote bool
}

// resolve finds or creates the repository and remote of a crawl. as is the --as value.
// A new repository takes the object format of the remote; an existing one must have it.
func (c *Catalog) resolve(key string, remote lake.RemoteRow, format, as, runID string) (identity, error) {
	var id identity
	var ok bool
	switch as {
	case "":
		id.repo, ok = c.byIdentity(key)
	case AsNew:
	default:
		r, err := c.Find(as)
		if err != nil {
			return id, fmt.Errorf("--as: %w", err)
		}
		if r.RemovedRun != nil {
			return id, fmt.Errorf("--as: repository %s was removed", r.RepoID)
		}
		id.repo, ok = r, true
	}
	if !ok {
		u, err := uuid.NewV7()
		if err != nil {
			return id, err
		}
		id.newRepo = true
		id.repo = lake.RepositoryRow{
			RepoID: u.String(), IdentityKey: key, DisplayName: lake.DisplayName(key, key), ObjectFormat: format, CreatedRun: runID,
		}
	} else if id.repo.ObjectFormat != format {
		return id, fmt.Errorf("repository %s has object format %s, but the remote has %s", id.repo.DisplayName, id.repo.ObjectFormat, format)
	}
	if r, found := c.remote(id.repo.RepoID, remote.URL); found {
		id.remote = r
		return id, nil
	}
	u, err := uuid.NewV7()
	if err != nil {
		return id, err
	}
	remote.RemoteID, remote.RepoID, remote.FirstRun = u.String(), id.repo.RepoID, runID
	id.remote, id.newRemote = remote, true
	return id, nil
}

// Remove takes the repository that name names out of the lake (repo rm): a repositories
// row with removed_run set, the manifest state Removed, and its mirror deleted once the
// run is published. Its object rows stay until a reachability GC (atlas/rfc/0004,
// critical review item 2); views hide its repository-scoped rows.
func Remove(ctx context.Context, l *lake.Lake, name string) (lake.RepositoryRow, error) {
	c, err := LoadCatalog(l)
	if err != nil {
		return lake.RepositoryRow{}, err
	}
	repo, err := c.Find(name)
	if err != nil {
		return repo, err
	}
	if repo.RemovedRun != nil {
		return repo, fmt.Errorf("repository %s was already removed", repo.RepoID)
	}
	mirror, err := l.MirrorDir(repo.RepoID)
	if err != nil {
		return repo, err
	}
	run, err := l.Begin(ctx)
	if err != nil {
		return repo, err
	}
	w := newWriters(l, run)
	id := run.ID()
	repo.RemovedRun, repo.RowSeq = &id, l.Current().Seq+1
	state := l.Current().Repos[repo.RepoID]
	state.Removed, state.CompleteTips = true, nil
	_, err = w.repositories.Write(repo)
	if err == nil {
		err = w.close()
	}
	if err == nil {
		err = run.Publish(ctx, lake.ManifestChange{Repos: map[string]lake.RepoState{repo.RepoID: state}})
	}
	if err != nil {
		w.abort()
		return repo, errors.Join(err, run.Abort())
	}
	if err := os.RemoveAll(mirror); err != nil {
		return repo, fmt.Errorf("repository %s removed, but its mirror was not deleted: %w", repo.RepoID, err)
	}
	return repo, nil
}

// nameTail is name as the end of a display name: lower case, without a scheme, a user
// (only before the first "/"), a trailing slash or .git.
func nameTail(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if _, rest, ok := strings.Cut(n, "://"); ok {
		n = rest
	}
	// A user is part of the address's host, before its first "/": [user@]host:path or
	// [user@]host/path. An "@" after a "/" is part of the path, not a user.
	if user, rest, ok := strings.Cut(n, "@"); ok && !strings.Contains(user, "/") {
		n = strings.Replace(rest, ":", "/", 1)
	}
	return strings.TrimSuffix(strings.Trim(n, "/"), ".git")
}

// named says whether name is r's display name or its identity key.
func named(r lake.RepositoryRow, name string) bool {
	return r.DisplayName == name || r.IdentityKey == name
}

// endsIn says whether r's display name or identity key ends in tail (a nameTail, not empty).
// The key too: a local repository is shown by its folder but found by its path.
func endsIn(r lake.RepositoryRow, tail string) bool {
	ends := func(s string) bool {
		s = strings.ToLower(s)
		return s == tail || strings.HasSuffix(s, "/"+tail)
	}
	return ends(r.DisplayName) || ends(r.IdentityKey)
}

// AnyKey says whether a repository that name may mean has an identity key that match accepts:
// removed ones, several of one name and those storage gc took out included. An empty name means
// every repository whose rows the lake still holds.
func (c *Catalog) AnyKey(name string, match func(key string) bool) bool {
	tail := nameTail(name)
	may := func(r lake.RepositoryRow) bool {
		return r.RepoID == name || named(r, name) || lake.DisplayName(r.DisplayName, r.IdentityKey) == name ||
			(tail != "" && endsIn(r, tail))
	}
	for _, r := range c.repos {
		if (name == "" || may(r)) && match(r.IdentityKey) {
			return true
		}
	}
	if name == "" {
		return false
	}
	for _, f := range c.forgotten {
		if may(lake.RepositoryRow{RepoID: f.RepoID, IdentityKey: f.IdentityKey, DisplayName: f.DisplayName}) && match(f.IdentityKey) {
			return true
		}
	}
	return false
}
