package source

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/protobuf/proto"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"github.com/inorbithr/ahto/src/query"
)

// A crawl with a greater depth brings older commits with the same refs, so the snapshot stays. The answers about the
// history that a server kept from before, in memory and beside the lake, must go: the one that runs and one that starts
// afterwards answer what a server without any kept answer does.
func TestDeeperCrawlIsAChange(t *testing.T) {
	duckdbtest.NeedArrow(t)
	for _, c := range []struct {
		name  string
		empty bool // the commit at the edge of the first crawl changes no file
		fork  bool // another repository of the lake brought all the commits before
		whole bool // the second crawl brings the whole history, not five commits
		short bool // the parent of the cut commit is there already by a shorter branch: no commit comes
	}{
		{name: "the edge commit changes a file"},
		{name: "the whole history comes", whole: true},
		{name: "the edge commit changes no file", empty: true},
		{name: "a fork brought the commits", fork: true},
		{name: "only a cut commit gets its parent", short: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			const commits, edge = 7, 6 // the first crawl takes the last two
			w, path := gittest.Init(t), "a.go"
			change := func(path string, i int) {
				gittest.Commit(t, w, path, fmt.Sprintf("package a\n\nconst N = %d\n", i), fmt.Sprint("change ", i))
			}
			if c.short {
				// The short branch ends at commit 2, and the head's goes on from it: at depth 2 all four commits
				// come, and the third is cut.
				path = "e.go"
				change("a.go", 1)
				change("a.go", 2)
				gittest.Git(t, w, "branch", "short")
				change(path, 3)
				change("a.go", 4)
			} else {
				for i := 1; i <= commits; i++ {
					if i == edge && c.empty {
						gittest.Git(t, w, "commit", "-q", "--allow-empty", "-m", "nothing")
						continue
					}
					change(path, i)
				}
			}
			var s lake.Settings
			s.SetDefaults()
			s.Dir = filepath.Join(t.TempDir(), "lake")
			sync := func(src string, depth int) (repo string) { return crawlDepth(t, s, src, depth) }
			if c.fork {
				sync(gittest.Bare(t, w), 0)
			}
			repo := sync(w, 2)

			// start is a server on the lake as it is now: refresh makes it see a newer one, ask is its answers and how many it had kept.
			type answers map[string]string
			start := func() (refresh func(), ask func() (rows answers, kept int)) {
				t.Helper()
				srv, err := New(s, "test", zerolog.Nop())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = srv.Close() })
				refresh = func() {
					t.Helper()
					if err := srv.refresh(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				refresh()
				fns := serveFunctions(t, srv, srv.Builtins())
				return refresh, func() (answers, int) {
					t.Helper()
					rows, kept := answers{}, 0
					for _, tool := range []string{"activity", "hot_files"} {
						out, err := fns.Call(t.Context(), &functionv1.CallRequest{Name: tool, Repository: repo})
						if err != nil {
							t.Fatal(tool, err)
						}
						if out.GetCached() {
							kept++
						}
						rows[tool] = fmt.Sprint(out.GetRows())
					}
					// What the web page asks for. A gateway keeps these answers beside the lake too.
					st := srv.peek()
					if err := st.engine.ResolveHeads(t.Context(), st.reposOf()); err != nil {
						t.Fatal(err)
					}
					srv.warming.Store(true)
					defer srv.warming.Store(false)
					history, err := srv.ListHistory(t.Context(), &sourcev1.ListHistoryRequest{Repo: repo})
					if err != nil {
						t.Fatal(err)
					}
					authors, err := srv.ListAuthors(t.Context(), &sourcev1.ListAuthorsRequest{Repo: repo})
					if err != nil {
						t.Fatal(err)
					}
					file, err := srv.GetFile(t.Context(), &sourcev1.GetFileRequest{Repo: repo, Path: path})
					if err != nil {
						t.Fatal(err)
					}
					// ListHistory of a path that no commit of the lake is known to change is an error.
					ofPath, err := srv.ListHistory(t.Context(), &sourcev1.ListHistoryRequest{Repo: repo, Path: path})
					rows["ListHistory"], rows["ListAuthors"] = fmt.Sprint(history), fmt.Sprint(authors)
					rows["GetFile"], rows["ListHistory of the file"] = fmt.Sprint(file), fmt.Sprint(ofPath, err)
					return rows, kept
				}
			}
			refresh, ask := start()
			before, _ := ask()
			if _, kept := ask(); kept != 2 {
				t.Fatalf("%d of 2 answers are kept: the test shows nothing", kept)
			}

			depth := 5
			if c.whole {
				depth = 0
			}
			if again := sync(w, depth); again != repo {
				t.Fatalf("the deeper crawl is of repository %s, not %s", again, repo)
			}
			refresh()
			running, _ := ask()
			_, ask = start()
			restarted, _ := ask()
			files, err := filepath.Glob(filepath.Join(s.Dir, "warm", "*.bin"))
			if err != nil || len(files) == 0 {
				t.Fatalf("%d answers are kept beside the lake (%v): the test shows nothing", len(files), err)
			}
			if err := os.RemoveAll(filepath.Join(s.Dir, "warm")); err != nil {
				t.Fatal(err)
			}
			_, ask = start()
			want, _ := ask()
			moved := 0
			for call := range want {
				if want[call] != before[call] {
					moved++
				} else if !c.short && call != "GetFile" {
					t.Errorf("%s answers the same as before the deeper crawl: the test shows nothing", call)
				}
				if running[call] != want[call] {
					t.Errorf("%s in the running server:\n%s\nwith nothing kept:\n%s", call, running[call], want[call])
				}
				if restarted[call] != want[call] {
					t.Errorf("%s after a restart:\n%s\nwith nothing kept:\n%s", call, restarted[call], want[call])
				}
			}
			if moved == 0 {
				t.Error("every answer is the same as before the deeper crawl: the test shows nothing")
			}
		})
	}
}

// crawlDepth crawls every branch of src into the lake, depth commits of each, and gives the repository's id.
func crawlDepth(t *testing.T, s lake.Settings, src string, depth int) string {
	t.Helper()
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	l := laketest.OpenWrite(t, s)
	defer func() { _ = l.Close() }()
	res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{Depth: depth, Selection: crawl.Selection{AllBranches: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := query.Derive(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	return res.RepoID
}

// A browser keeps an answer at a full commit id for a year, but not of a repository whose history was cut: it asks again
// with the ETag, and gets the longer history after a deeper crawl.
func TestBrowserAsksAgainForACutHistory(t *testing.T) {
	t.Parallel()
	duckdbtest.NeedArrow(t)
	w, whole := gittest.Init(t), gittest.Init(t)
	for i := range 4 {
		gittest.Commit(t, w, "a.go", fmt.Sprintf("package a\n\nconst N = %d\n", i), fmt.Sprint("change ", i))
	}
	gittest.Commit(t, whole, "b.go", "package b\n", "one")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	cut, never := crawlDepth(t, s, w, 2), crawlDepth(t, s, whole, 0)
	srv, local := startWith(t, s, (*Server).StartReader)
	f := &fixtureServer{w: w, s: s, srv: srv, url: gatewayURL(t, "test", []protocol.Local{local}, srv.Surfaces())}
	routes := func(repo, dir string) []string {
		q := "commit=" + strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD"))
		return []string{"/v1/source/history?repo=" + repo + "&" + q, "/v1/source/authors?repo=" + repo + "&" + q, "/arrow/v1/" + repo + "/activity?" + q}
	}
	type answer struct{ etag, body string }
	before := map[string]answer{}
	look := func(route, cache string) answer {
		t.Helper()
		resp, body := f.get(t, route)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != cache || resp.Header.Get("ETag") == "" {
			t.Fatalf("%s: %d %v, want Cache-Control %s", route, resp.StatusCode, resp.Header, cache)
		}
		if again, _ := f.get(t, route, "If-None-Match", resp.Header.Get("ETag")); again.StatusCode != http.StatusNotModified || again.Header.Get("Cache-Control") != cache {
			t.Errorf("%s with its ETag: %d %v", route, again.StatusCode, again.Header)
		}
		return answer{resp.Header.Get("ETag"), string(body)}
	}
	// The last names no repository: with two in the lake only the call itself finds it, by the commit.
	ofCut := append(routes(cut, w), "/v1/source/history?commit="+strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD")))
	for _, r := range ofCut {
		before[r] = look(r, "no-cache")
	}
	for _, r := range routes(never, whole) {
		before[r] = look(r, immutable)
	}
	if again := crawlDepth(t, s, w, 0); again != cut {
		t.Fatalf("the deeper crawl is of repository %s, not %s", again, cut)
	}
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, r := range ofCut {
		if resp, body := f.get(t, r, "If-None-Match", before[r].etag); resp.StatusCode != http.StatusOK || string(body) == before[r].body {
			t.Errorf("%s after the deeper crawl, asked with the old ETag: %d, the old answer: %v", r, resp.StatusCode, string(body) == before[r].body)
		}
		look(r, "no-cache") // it stays so: nothing says that the history is whole now
	}
	for _, r := range routes(never, whole) {
		if now := look(r, immutable); now != before[r] {
			t.Errorf("%s of the repository that was never cut: %v, before %v", r, now, before[r])
		}
	}
}

// Sign-in can be turned on or off between the moment a request is let in and its answer. How long the answer is kept, and by
// whom, goes by the sign-in that let it in: for a cut history and a whole one, for an answer and for a 304.
func TestCacheOfACutHistoryFollowsTheSignInOfTheRequest(t *testing.T) {
	t.Parallel()
	duckdbtest.NeedArrow(t)
	w, whole := gittest.Init(t), gittest.Init(t)
	for i := range 4 {
		gittest.Commit(t, w, "a.go", fmt.Sprintf("package a\n\nconst N = %d\n", i), fmt.Sprint("change ", i))
	}
	gittest.Commit(t, whole, "b.go", "package b\n", "one")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	cut, never := crawlDepth(t, s, w, 2), crawlDepth(t, s, whole, 0)
	srv, _ := startWith(t, s, (*Server).StartReader)
	on := protocol.Identity{Authorize: func(*protocol.Caller, *transcode.Rpc, proto.Message) (string, error) { return "p1", nil }}
	session := []string{"Cookie", "Authorization", protocol.SessionHeader, protocol.PageHeader}
	for _, c := range []struct {
		name, repo, cache string
		first, then       protocol.Identity
		vary              []string
	}{
		{"cut, on then off", cut, "private, no-cache", on, protocol.Identity{}, session},
		{"whole, on then off", never, "private, max-age=31536000, immutable", on, protocol.Identity{}, session},
		{"cut, off then on", cut, "no-cache", protocol.Identity{}, on, nil},
		{"whole, off then on", never, immutable, protocol.Identity{}, on, nil},
	} {
		for _, code := range []int{http.StatusOK, http.StatusNotModified} {
			t.Run(fmt.Sprint(c.name, " ", code), func(t *testing.T) {
				kept := protocol.NewRoutedSurface("kept", "/kept", func(*http.Request) (string, proto.Message, error) {
					return "base.Ping", &basev1.PingRequest{}, nil
				}, func(g *protocol.Gateway) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						etag, cache := srv.etag(g, r, c.repo)
						g.SwitchIdentity(r.Context(), c.then)
						if code == http.StatusNotModified { // as restSurface and arrow answer one
							cache(w.Header())
							w.WriteHeader(code)
							return
						}
						_, _ = (&cacheWriter{ResponseWriter: w, cache: cache, etag: etag}).Write([]byte("x"))
					})
				})
				f := &fixtureServer{srv: srv, url: gatewayWith(t, protocol.Settings{}, protocol.Options{Version: "test", Surfaces: []protocol.Surface{kept}, Identity: c.first})}
				resp, _ := f.get(t, "/kept")
				if got := resp.Header.Get("Cache-Control"); resp.StatusCode != code || got != c.cache {
					t.Errorf("%d, Cache-Control %q, want %d and %q", resp.StatusCode, got, code, c.cache)
				}
				for _, v := range session {
					if slices.Contains(resp.Header.Values("Vary"), v) != slices.Contains(c.vary, v) {
						t.Errorf("Vary %v, want of the session %v", resp.Header.Values("Vary"), c.vary)
					}
				}
			})
		}
	}
}

// With sign-in on, what the real routes answer about a cut history and about a whole one is the caller's alone: private, and
// varied by what carries the session. REST answers in full whatever ETag it is asked with, as the call decides who may
// read; an Arrow route answers a 304 after the same decision.
func TestRoutesKeepACutHistoryForTheCallerAlone(t *testing.T) {
	t.Parallel()
	duckdbtest.NeedArrow(t)
	w, whole := gittest.Init(t), gittest.Init(t)
	for i := range 4 {
		gittest.Commit(t, w, "a.go", fmt.Sprintf("package a\n\nconst N = %d\n", i), fmt.Sprint("change ", i))
	}
	gittest.Commit(t, whole, "b.go", "package b\n", "one")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	cut, never := crawlDepth(t, s, w, 2), crawlDepth(t, s, whole, 0)
	srv, local := startWith(t, s, (*Server).StartReader)
	allow := func(*protocol.Caller, *transcode.Rpc, proto.Message) (string, error) { return "p1", nil }
	f := &fixtureServer{srv: srv, url: gatewayWith(t, protocol.Settings{}, protocol.Options{
		Version: "test", Local: []protocol.Local{local}, Surfaces: srv.Surfaces(), Identity: protocol.Identity{Authorize: allow}})}
	for _, c := range []struct{ repo, dir, cache string }{
		{cut, w, "private, no-cache"}, {never, whole, "private, max-age=31536000, immutable"},
	} {
		q := "commit=" + strings.TrimSpace(gittest.Git(t, c.dir, "rev-parse", "HEAD"))
		for route, again := range map[string]int{
			"/v1/source/history?repo=" + c.repo + "&" + q: http.StatusOK,
			"/arrow/v1/" + c.repo + "/activity?" + q:      http.StatusNotModified,
		} {
			etag := ""
			for _, want := range []int{http.StatusOK, again} {
				resp, _ := f.get(t, route, "If-None-Match", etag)
				if got := resp.Header.Get("Cache-Control"); resp.StatusCode != want || got != c.cache {
					t.Errorf("%s with the ETag %q: %d, Cache-Control %q, want %d and %q", route, etag, resp.StatusCode, got, want, c.cache)
				}
				for _, v := range []string{"Cookie", "Authorization", protocol.SessionHeader, protocol.PageHeader} {
					if !slices.Contains(resp.Header.Values("Vary"), v) {
						t.Errorf("%s with the ETag %q: Vary %v lacks %s", route, etag, resp.Header.Values("Vary"), v)
					}
				}
				if etag = resp.Header.Get("ETag"); etag == "" {
					t.Errorf("%s: no ETag", route)
				}
			}
		}
	}
}

// The first question after a start comes before there is a state. Its answer says how long it may be kept all the same: the
// open tab learns from it that the history was cut.
func TestFirstQuestionSaysHowLongItMayBeKept(t *testing.T) {
	t.Parallel()
	duckdbtest.NeedArrow(t)
	w, whole := gittest.Init(t), gittest.Init(t)
	for i := range 4 {
		gittest.Commit(t, w, "a.go", fmt.Sprintf("package a\n\nconst N = %d\n", i), fmt.Sprint("change ", i))
	}
	gittest.Commit(t, whole, "b.go", "package b\n", "one")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	cut, never := crawlDepth(t, s, w, 2), crawlDepth(t, s, whole, 0)
	for _, c := range []struct{ repo, dir, want string }{{cut, w, "no-cache"}, {never, whole, immutable}} {
		q := "commit=" + strings.TrimSpace(gittest.Git(t, c.dir, "rev-parse", "HEAD"))
		for _, route := range []string{"/v1/source/history?repo=" + c.repo + "&" + q, "/arrow/v1/" + c.repo + "/activity?" + q} {
			for _, enc := range []string{"", "gzip", "zstd"} {
				srv, err := New(s, "test", zerolog.Nop())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = srv.Close() })
				local, err := srv.Local()
				if err != nil {
					t.Fatal(err)
				}
				f := &fixtureServer{s: s, srv: srv, url: gatewayURL(t, "test", []protocol.Local{local}, srv.Surfaces())}
				if srv.peek() != nil {
					t.Fatal("there is a state already: the test shows nothing")
				}
				for _, named := range []bool{false, true} { // the first answer has no ETag, the next has
					resp, _ := f.get(t, route, "Accept-Encoding", enc)
					if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != c.want || (resp.Header.Get("ETag") != "") != named {
						t.Errorf("%s (%q), a state before it: %v: %d %v, want Cache-Control %s", route, enc, named, resp.StatusCode, resp.Header, c.want)
					}
				}
			}
		}
	}
}

// A lake file of repo_commits that cannot be read does not keep a new state from being served. No version of it is one that
// another state has, so nothing kept is used, and a browser is not told to keep an answer.
func TestUnreadHistoriesDoNotStopANewState(t *testing.T) {
	t.Parallel()
	duckdbtest.NeedArrow(t)
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.go", "package a\n", "one")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	id := crawlDepth(t, s, w, 0)
	srv, err := New(s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := srv.peek()
	gittest.Commit(t, w, "a.go", "package a // two\n", "two")
	crawlDepth(t, s, w, 0)
	files, err := filepath.Glob(filepath.Join(s.Dir, "data", lake.TableRepoCommits, "*.parquet"))
	if err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
	if err := os.WriteFile(files[1], []byte("not a lake file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatalf("the new state is not served: %v", err)
	}
	now := srv.peek()
	if r := now.repos[id]; now == before || !strings.HasSuffix(r.Version(), "+"+now.engine.Snapshot()) || !r.MayGrow() {
		t.Errorf("a new state: %v, Version %s", now != before, r.Version())
	}
	if now.version(id) == before.version(id) {
		t.Error("the answers kept in the state before are used")
	}
}
