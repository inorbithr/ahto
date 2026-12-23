package debug

import (
	"context"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/filerole"
)

// Source is what the debug service reads of the lake: the source service (src/source),
// whose Resolve and FindFiles it calls as any client would.
type Source interface {
	ListRepositories(context.Context, *sourcev1.ListRepositoriesRequest) (*sourcev1.ListRepositoriesResponse, error)
	Resolve(context.Context, *sourcev1.ResolveRequest) (*sourcev1.ResolveResponse, error)
	FindFiles(context.Context, *sourcev1.FindFilesRequest) (*sourcev1.FindFilesResponse, error)
	// CommitHolders is the ids of all repositories with the commit, or one that starts with it.
	CommitHolders(ctx context.Context, commit string) ([]string, error)
}

const (
	// maxRepos is how many repositories a build is tried against.
	maxRepos = 200
	// retryMapping is how long a build that mapped to nothing waits before it is tried
	// again: the lake may have crawled its commit since.
	retryMapping = time.Minute
	// maxMemo is how many file paths the mapper remembers before it starts over.
	maxMemo = 10000
	// maxCommits is how many commits of one service and version builtFrom looks up.
	maxCommits = 256
)

// mapper maps builds to commits of the lake and the files a service names to paths in
// them.
type mapper struct {
	src Source
	st  *Store

	mu    sync.Mutex
	files map[[3]string]string // repository, commit, file as sent: the path, or "" for none
	names map[string]string    // repository id → its name's last element, lower case
}

func newMapper(src Source, st *Store) *mapper {
	return &mapper{src: src, st: st, files: map[[3]string]string{}, names: map[string]string{}}
}

// revisions are what to try against the lake for a build, in order: vcs.revision (what
// `go build` stamps, also as the "+<rev>" or "-<12 hex>" part of a pseudo-version), then
// service.version as sent (a tag, a branch or a commit).
func revisions(version, vcsRevision string) []string {
	var out []string
	add := func(s string) {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	add(vcsRevision)
	v := strings.TrimSuffix(version, "+dirty")
	if i := strings.LastIndexByte(v, '+'); i >= 0 && isHex(v[i+1:]) {
		add(v[i+1:])
	}
	if i := strings.LastIndexByte(v, '-'); i >= 0 && len(v)-i-1 == 12 && isHex(v[i+1:]) {
		add(v[i+1:]) // a Go pseudo-version: v0.0.0-20261130093000-0123456789ab
	}
	add(version)
	return out
}

// minCommit is the fewest hex digits that name a commit well enough to say where a build is from:
// what a Go pseudo-version has.
const minCommit = 12

// commitOf is the commit a sender says it was built from, or "" when it names none: vcs.revision,
// or with none sent, the commit in service.version. A tag or a branch is no answer, as any
// repository can have one of that name; nor is a vcs.revision that is no commit id.
func commitOf(version, vcsRevision string) string {
	if vcsRevision == "" {
		vcsRevision = strings.TrimSuffix(version, "+dirty")
		if i := strings.LastIndexAny(vcsRevision, "+-"); i >= 0 {
			vcsRevision = vcsRevision[i+1:]
		}
	}
	if vcsRevision = strings.ToLower(vcsRevision); len(vcsRevision) < minCommit || !isHex(vcsRevision) {
		return ""
	}
	return vcsRevision
}

// builtFrom is the ids of the lake's repositories that hold the commits, sorted. It is empty when
// one of them is in none, or is "" (a sender that named none): what such a build sent can be from
// anywhere. build answers where to look for code, which may be a guess; this may not.
func (m *mapper) builtFrom(ctx context.Context, commits []string) []string {
	if m == nil || m.src == nil || len(commits) > maxCommits {
		return nil
	}
	var from []string
	for _, c := range commits {
		if c == "" {
			return nil
		}
		ids, err := m.src.CommitHolders(ctx, c)
		if err != nil || len(ids) == 0 {
			return nil
		}
		from = append(from, ids...)
	}
	slices.Sort(from)
	return slices.Compact(from)
}

func isHex(s string) bool {
	if len(s) < 7 {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// build answers the repository and commit a build maps to, trying the lake again when it
// mapped to nothing a while ago. Empty strings mean it maps to none.
func (m *mapper) build(ctx context.Context, b buildRow) (repo, commit string) {
	if m == nil || m.src == nil {
		return "", ""
	}
	if b.Repository != "" || time.Duration(m.st.nowUS()-b.TriedUS)*time.Microsecond < retryMapping {
		return b.Repository, b.Commit
	}
	repo, commit = m.resolve(ctx, b.Service, b.Revisions)
	_ = m.st.setMapped(ctx, b.Service, b.Version, repo, commit)
	return repo, commit
}

// resolve tries each revision against the lake's repositories, the ones whose name holds
// the service's name first.
func (m *mapper) resolve(ctx context.Context, service string, revs []string) (string, string) {
	if len(revs) == 0 {
		return "", ""
	}
	repos := m.repositories(ctx)
	name := strings.ToLower(path.Base(service))
	slices.SortStableFunc(repos, func(a, b *sourcev1.Repository) int {
		return rank(b, name) - rank(a, name)
	})
	for _, rev := range revs {
		for _, r := range repos {
			res, err := m.src.Resolve(ctx, &sourcev1.ResolveRequest{Repo: r.GetId(), Rev: rev})
			if err == nil && res.GetCommit() != "" {
				return res.GetRepo(), res.GetCommit()
			}
			if ctx.Err() != nil {
				return "", ""
			}
		}
	}
	return "", ""
}

// repositories are the lake's repositories, at most maxRepos of them. Their names are
// remembered for path.
func (m *mapper) repositories(ctx context.Context) []*sourcev1.Repository {
	var repos []*sourcev1.Repository
	token := ""
	for len(repos) < maxRepos {
		resp, err := m.src.ListRepositories(ctx, &sourcev1.ListRepositoriesRequest{PageSize: maxRepos, PageToken: token})
		if err != nil {
			break
		}
		repos = append(repos, resp.GetRepositories()...)
		if token = resp.GetNextPageToken(); token == "" {
			break
		}
	}
	if len(repos) > maxRepos {
		repos = repos[:maxRepos]
	}
	m.mu.Lock()
	if len(m.names) >= maxMemo {
		clear(m.names)
	}
	for _, r := range repos {
		m.names[r.GetId()] = strings.ToLower(path.Base(r.GetName()))
	}
	m.mu.Unlock()
	return repos
}

// repoName is the last element of a repository's name, lower case, or "" when the lake
// does not list it.
func (m *mapper) repoName(ctx context.Context, repo string) string {
	m.mu.Lock()
	n, ok := m.names[repo]
	m.mu.Unlock()
	if !ok {
		m.repositories(ctx)
		m.mu.Lock()
		n, ok = m.names[repo]
		if !ok {
			m.names[repo] = "" // not listed: not asked again until the names are cleared
		}
		m.mu.Unlock()
	}
	return n
}

// rank is how well a repository's name matches a service's: 2 the same last element, 1
// holds it, 0 neither.
func rank(r *sourcev1.Repository, service string) int {
	n := strings.ToLower(r.GetName())
	switch {
	case service == "":
		return 0
	case path.Base(n) == service:
		return 2
	case strings.Contains(n, service):
		return 1
	}
	return 0
}

// path answers where a file a service named (an absolute path on the machine that built
// it, or one relative to its module) is in a repository at a commit: the file of the
// tree whose path shares the longest run of trailing elements with it. A tie maps to
// nothing, so a frame never points at the wrong file.
func (m *mapper) path(ctx context.Context, repo, commit, file string) string {
	if repo == "" || file == "" {
		return ""
	}
	file = strings.ReplaceAll(file, `\`, "/")
	k := [3]string{repo, commit, file}
	m.mu.Lock()
	p, ok := m.files[k]
	m.mu.Unlock()
	if ok {
		return p
	}
	base := path.Base(file)
	resp, err := m.src.FindFiles(ctx, &sourcev1.FindFilesRequest{Repo: repo, Commit: commit, Text: base, Limit: 1000})
	if err != nil {
		return "" // not remembered: the lake may answer next time
	}
	p = bestSuffix(file, resp.GetFiles(), m.repoName(ctx, repo))
	m.mu.Lock()
	if len(m.files) >= maxMemo {
		clear(m.files)
	}
	m.files[k] = p
	m.mu.Unlock()
	return p
}

// bestSuffix picks the candidate sharing the most trailing path elements with file, at
// least two (a folder and the base name), or "" when none does or two share the most. A
// file sent relative to its module may also be the candidate's whole path ("main.go").
// The base name alone is never enough: net/http/server.go is not src/protocol/server.go.
// It is for a file at the repository's root built in a folder named as the repository
// (a clone or a CI checkout): /work/shop/main.go is main.go of the repository "shop".
// A folder of someone else's code (vendor/, the module cache, a module@version folder)
// is never such a checkout: /app/vendor/github.com/foo/client/util.go is not util.go of
// the repository "client".
func bestSuffix(file string, files []*sourcev1.FileMatch, repoName string) string {
	want := strings.Split(strings.Trim(file, "/"), "/")
	inRepoDir := repoName != "" && len(want) >= 2 && strings.ToLower(want[len(want)-2]) == repoName && !thirdParty(want)
	best, bestN, tie := "", 0, false
	for _, f := range files {
		if k := f.GetKind(); k == "symlink" || k == "gitlink" {
			continue
		}
		got := strings.Split(f.GetPath(), "/")
		n := 0
		for n < len(want) && n < len(got) && want[len(want)-1-n] == got[len(got)-1-n] {
			n++
		}
		whole := (!strings.HasPrefix(file, "/") && n == len(want) && n == len(got)) || (inRepoDir && n == 1 && len(got) == 1)
		switch {
		case (n < 2 && !whole) || n < bestN:
		case n > bestN:
			best, bestN, tie = f.GetPath(), n, false
		default:
			tie = true
		}
	}
	if tie {
		return ""
	}
	return best
}

// thirdParty says whether a path is inside a folder that holds other modules' code. The
// vendored rule is src/filerole's; the module cache and module@version folders are only
// known to a runtime path, so they stay here.
func thirdParty(elems []string) bool {
	if filerole.VendorDir(strings.Join(elems, "/")) {
		return true // vendor/, third_party/, node_modules/ and the other vendored copies
	}
	for i, e := range elems {
		if e == "mod" && i > 0 && elems[i-1] == "pkg" {
			return true // the Go module cache, $GOPATH/pkg/mod
		}
		if strings.Contains(e, "@") {
			return true // a module@version folder
		}
	}
	return false
}

// ref is the CodeRef of a file, line and function a service sent, in the build b.
func (m *mapper) ref(ctx context.Context, b buildRow, repo, commit, file string, line int32, function string) *debugv1.CodeRef {
	if file == "" && function == "" {
		return nil
	}
	r := &debugv1.CodeRef{Path: file, Line: line, Function: function, Modified: b.Modified}
	if stdlib(file, function) {
		return r // Go's own code or a dependency's: not in the service's commit
	}
	if p := m.path(ctx, repo, commit, file); p != "" {
		r.Repository, r.Commit, r.Path = repo, commit, p
	}
	return r
}

// stdlib reports a frame of Go itself or of the module cache, which the lake's commit of
// the service does not hold: a file under a GOROOT (".../go/src/<std package>", the
// toolchain's own "libexec/src/"), under "/pkg/mod/", or a function whose package path
// has a first element without a dot (net/http.(*conn).serve). A function with no slash
// ("main.main", "source.(*Server).Resolve") says nothing either way.
func stdlib(file, function string) bool {
	file = strings.ReplaceAll(file, `\`, "/")
	if strings.Contains(file, "/pkg/mod/") {
		return true
	}
	for _, root := range []string{"/go/src/", "/libexec/src/"} {
		if i := strings.Index(file, root); i >= 0 {
			rest := file[i+len(root):]
			if first, _, ok := strings.Cut(rest, "/"); ok && !strings.Contains(first, ".") {
				return true // GOPATH's src/github.com/... has a dot and stays
			}
		}
	}
	if pkg, _, ok := strings.Cut(function, "/"); ok && !strings.Contains(pkg, ".") {
		return true
	}
	return false
}
