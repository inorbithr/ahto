package source

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/authority"
	"github.com/inorbithr/ahto/src/p2p/p2ptest"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"github.com/inorbithr/ahto/src/syncer"
	"github.com/inorbithr/ahto/src/testwait"
)

// surfaceRepo is one crawled repository of the two the tests serve.
type surfaceRepo struct {
	id, key string // the repository's id and identity key
	oid     string // a blob of it
	commit  string // its head
}

// twoRepos crawls the fixture and the search fixture into one lake.
func twoRepos(t *testing.T) (lake.Settings, [2]string) {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	dirs := [2]string{fixture(t), searchFixture(t)}
	for _, w := range dirs {
		crawlInto(t, s, w, true)
	}
	return s, dirs
}

// repoOf is the repository crawled from dir, with a blob and the head to ask for.
func repoOf(t *testing.T, srv *Server, dir string) surfaceRepo {
	t.Helper()
	repos, err := srv.ListRepositories(t.Context(), &sourcev1.ListRepositoriesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range repos.GetRepositories() {
		if r.GetIdentityKey() != "file:"+dir {
			continue
		}
		head := gittest.Git(t, dir, "rev-parse", "HEAD")
		for _, line := range gittest.LsTree(t, dir, head) {
			mode, rest, _ := strings.Cut(line, " ")
			if oid, _, _ := strings.Cut(rest, " "); mode != "160000" {
				return surfaceRepo{id: r.GetId(), key: r.GetIdentityKey(), oid: oid, commit: head}
			}
		}
	}
	t.Fatalf("no repository crawled from %s", dir)
	return surfaceRepo{}
}

// surfaceRoutes are the HTTP routes that read a repository, by the surface they are on; the
// Arrow ones exist in a build with Arrow only.
func surfaceRoutes(r surfaceRepo) map[string]string {
	routes := map[string]string{"raw": RawURL(r.id, r.oid, "")}
	if duckdb.ArrowBuilt {
		repo := "/arrow/v1/" + url.PathEscape(r.id)
		routes["arrow files"] = repo + "/files?commit=" + r.commit
		routes["arrow activity"] = repo + "/activity?commit=" + r.commit
		routes["arrow stats"] = repo + "/stats?commit=" + r.commit
		routes["arrow query"] = repo + "/query?" + url.Values{"sql": {"SELECT 1"}}.Encode()
	}
	return routes
}

// Every route of /raw/v1 and /arrow/v1 runs Options.Authorize as the rpc it reads does: a
// gateway that refuses every call refuses them all, as it refuses REST.
func TestSurfacesAuthorize(t *testing.T) {
	s, dirs := twoRepos(t)
	srv, local := startServer(t, s)
	repo := repoOf(t, srv, dirs[0])
	deny := func(*protocol.Caller, *transcode.Rpc, proto.Message) (string, error) {
		return "", status.Error(codes.PermissionDenied, "no grant of yours allows this call")
	}
	f := &fixtureServer{srv: srv, url: gatewayWith(t, protocol.Settings{}, protocol.Options{
		Version: "test", Local: []protocol.Local{local}, Surfaces: srv.Surfaces(), Identity: protocol.Identity{Authorize: deny}})}
	routes := surfaceRoutes(repo)
	routes["rest GetTree"] = "/v1/source/tree?commit=" + repo.commit
	for name, route := range routes {
		if ans, body := f.get(t, route); ans.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %d %.80s", name, ans.StatusCode, body)
		}
	}
}

// admitted is a real identity service over a founded network, and the gateway that
// authorizes with it in front of the source server.
type admitted struct {
	f     *fixtureServer
	svc   *identity.Service
	log   *p2p.LogV2
	admin *ecdsa.PrivateKey
	self  string
}

type servingLease struct{}

func (servingLease) Serving() bool            { return true }
func (servingLease) Voter() bool              { return true }
func (servingLease) Status() authority.Status { return authority.Status{} }

// admit founds a network, serves srv behind a gateway that authorizes with the identity
// service of that network, and lets it resolve repositories as the source server does.
func admit(t *testing.T, srv *Server, local protocol.Local) *admitted {
	t.Helper()
	return admitWith(t, srv, []protocol.Local{local}, srv.Surfaces())
}

const ownerWrite = "owner-of-this-test-gateway"

// admitWith is admit for a gateway with these local services and surfaces.
func admitWith(t *testing.T, srv *Server, locals []protocol.Local, surfaces []protocol.Surface) *admitted {
	t.Helper()
	_, ca, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	log := p2p.NewLogV2("acme", nil)
	_, gpub := p2ptest.Guardians(4)
	if err := authority.Found(log, authority.Founding{CA: ca, Guardians: gpub, K: 3, Admin: admin, Time: time.Now()}); err != nil {
		t.Fatal(err)
	}
	svc, err := identity.New(t.TempDir(), log, servingLease{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	svc.Self, svc.Network, svc.Resolve = "node-1", "acme", srv.ResolveRepo
	svc.AnyRepoKey = srv.AnyRepoKey
	// The limits are far above what a test sends; the write token is what makes a call of this
	// machine's owner, with allow_remote on.
	wide := protocol.Rate{PerSecond: 1e6, Burst: 1e6}
	url := gatewayWith(t, protocol.Settings{AllowRemote: true, WriteToken: ownerWrite, Limits: protocol.Limits{Requests: wide, Calls: wide, Global: wide}}, protocol.Options{
		Version: "test", Local: append([]protocol.Local{svc.Local()}, locals...), Surfaces: surfaces,
		Identity: protocol.Identity{Authorize: svc.Authorize, NamesVisible: svc.MayListRepositories, Redact: svc.Redact},
	})
	return &admitted{f: &fixtureServer{srv: srv, url: url}, svc: svc, log: log, admin: admin, self: svc.Self}
}

// person adds a person holding roles on the repositories matching glob ("" for all) and
// answers their session.
func (a *admitted) person(t *testing.T, id string, roles p2p.RoleSet, glob string) string {
	t.Helper()
	session, _ := a.personKey(t, id, roles, glob)
	return session
}

// personKey is person, with the person's key as well.
func (a *admitted) personKey(t *testing.T, id string, roles p2p.RoleSet, glob string) (string, []byte) {
	t.Helper()
	_, dev, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := p2p.KeyV2(dev)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []p2p.Draft{
		{Kind: p2p.KindPerson, F: [][]byte{[]byte(id), []byte(id)}},
		{Kind: p2p.KindCredential, F: [][]byte{[]byte(id), key, nil, nil}},
		{Kind: p2p.KindGrant, Arg: uint64(roles), F: [][]byte{[]byte(id), []byte(glob)}},
	} {
		if _, err := a.log.Add(a.admin, d); err != nil {
			t.Fatal(err)
		}
	}
	secret, err := identity.SignInHTTP(t.Context(), a.f.url, crypto.Signer(dev), "", a.self)
	if err != nil {
		t.Fatal(err)
	}
	return secret, key
}

// remote is a request that came through a proxy, so it is not from this machine.
func remote(session string) []string {
	h := []string{"X-Forwarded-For", "203.0.113.7"}
	if session != "" {
		h = append(h, protocol.SessionHeader, session)
	}
	return h
}

// The surfaces give what the rpcs give: a member scoped to one repository reads that one and
// no other, and not the free query; an admin reads all; a caller with no session is asked to
// sign in; and a member with no scope reads what the node shares and no more.
func TestSurfaceFollowsScopedGrant(t *testing.T) {
	s, dirs := twoRepos(t)
	srv, local := startServer(t, s)
	a, b := repoOf(t, srv, dirs[0]), repoOf(t, srv, dirs[1])
	n := admit(t, srv, local)
	adminSession := n.person(t, "root", identity.RoleAdmin, "")
	scoped := n.person(t, "scoped", identity.RoleMember, a.key)
	member := n.person(t, "member", identity.RoleMember, "")

	check := func(who, session string, r surfaceRepo, want map[string]int) {
		t.Helper()
		for name, route := range surfaceRoutes(r) {
			ans, body := n.f.get(t, route, remote(session)...)
			if w, ok := want[name]; ok && ans.StatusCode != w {
				t.Errorf("%s, %s of %s: %d, want %d: %.80s", who, name, r.id, ans.StatusCode, w, body)
			}
		}
	}
	all := func(code int) map[string]int {
		return map[string]int{"raw": code, "arrow files": code, "arrow activity": code, "arrow stats": code, "arrow query": code}
	}
	reads := func(query int) map[string]int {
		m := all(http.StatusOK)
		m["arrow query"] = query
		return m
	}

	check("scoped member", scoped, a, reads(http.StatusForbidden))
	check("scoped member", scoped, b, all(http.StatusForbidden))
	check("admin", adminSession, a, all(http.StatusOK))
	check("admin", adminSession, b, all(http.StatusOK))
	check("no session", "", a, all(http.StatusUnauthorized))

	// The share list: a member with no scope reads the repository the node shares.
	n.svc.Shares = p2p.NewShares([]p2p.Network{{ID: "acme", Share: []p2p.Share{{Repo: a.key, Access: "read"}}}})
	check("member", member, a, reads(http.StatusForbidden))
	check("member", member, b, all(http.StatusForbidden))
}

// The answers a page opens with are kept for every caller together, in memory and in files, so who may
// read them is decided before each call: an answer kept for an admin does not reach a member without
// the grant or a caller with no session, nor a member whose share was taken away, and one about a
// removed repository reaches nobody.
func TestKeptAnswersFollowGrants(t *testing.T) {
	s, dirs := twoRepos(t)
	srv, local := startServer(t, s)
	a, b := repoOf(t, srv, dirs[0]), repoOf(t, srv, dirs[1])
	n := admit(t, srv, local)
	admin := n.person(t, "root", identity.RoleAdmin, "")
	scoped := n.person(t, "scoped", identity.RoleMember, a.key)
	member := n.person(t, "member", identity.RoleMember, "")
	check := func(who, session string, r surfaceRepo, want int) {
		t.Helper()
		q := "?repo=" + url.QueryEscape(r.id) + "&commit=" + r.commit
		for _, route := range []string{
			"/v1/source/tree" + q, "/v1/source/files/summary" + q, "/v1/source/history" + q + "&page_size=2",
			"/v1/source/activity" + q + "&bucket=month", "/v1/source/authors" + q + "&limit=2",
			"/arrow/v1/" + url.PathEscape(r.id) + "/stats?commit=" + r.commit,
		} {
			if ans, body := n.f.get(t, route, remote(session)...); ans.StatusCode != want {
				t.Errorf("%s, %s: %d, want %d: %.80s", who, route, ans.StatusCode, want, body)
			}
		}
	}
	check("admin", admin, a, http.StatusOK)
	check("admin", admin, b, http.StatusOK)
	for _, r := range []surfaceRepo{a, b} {
		if q := srv.peek().repos[r.id]; q == nil {
			t.Fatalf("no repository %s", r.id)
		} else if _, ok := q.KeptAnswer("stats", r.commit); !ok {
			t.Errorf("the files of %s were not kept", r.id)
		}
	}
	check("scoped member", scoped, a, http.StatusOK)
	check("scoped member", scoped, b, http.StatusForbidden)
	check("no session", "", a, http.StatusUnauthorized)
	n.svc.Shares = p2p.NewShares([]p2p.Network{{ID: "acme", Share: []p2p.Share{{Repo: a.key, Access: "read"}}}})
	check("member with a share", member, a, http.StatusOK)
	n.svc.Shares = p2p.NewShares([]p2p.Network{{ID: "acme"}})
	check("member whose share is gone", member, a, http.StatusForbidden)

	l := laketest.OpenWrite(t, s)
	_, err := crawl.Remove(t.Context(), l, b.id)
	if err = errors.Join(err, l.Close()); err != nil {
		t.Fatal(err)
	}
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("admin, repository removed", admin, b, http.StatusNotFound)
}

// A conditional request for a blob is decided after the grant check.
func TestRawConditionalRequest(t *testing.T) {
	s, dirs := twoRepos(t)
	srv, local := startServer(t, s)
	a := repoOf(t, srv, dirs[0])
	n := admit(t, srv, local)
	session := n.person(t, "scoped", identity.RoleMember, a.key)
	etag := `"` + a.oid + `"`

	if ans, _ := n.f.get(t, RawURL(a.id, a.oid, ""), append(remote(""), "If-None-Match", etag)...); ans.StatusCode != http.StatusUnauthorized {
		t.Errorf("If-None-Match with no session: %d, want 401", ans.StatusCode)
	}
	ans, _ := n.f.get(t, RawURL(a.id, a.oid, ""), append(remote(session), "If-None-Match", etag)...)
	if ans.StatusCode != http.StatusNotModified {
		t.Errorf("If-None-Match with a grant: %d, want 304", ans.StatusCode)
	}
	if cc := ans.Header.Get("Cache-Control"); !strings.HasPrefix(cc, "private") || strings.Contains(cc, "public") {
		t.Errorf("Cache-Control with sign-in on: %q, want private", cc)
	}
}

// The Arrow surface of the built-in functions runs Call of the function as the rpc does, so a
// gateway that refuses every call refuses it too.
func TestFunctionArrowSurfaceAuthorizes(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	w := fixture(t)
	crawlInto(t, s, w, true)
	srv, local := startServer(t, s)
	repo := repoOf(t, srv, w)
	fns, err := function.NewServer(function.ServerOptions{Dir: t.TempDir(), Resolve: srv.FunctionResolve(), Builtins: srv.Builtins(), Logger: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fns.Close(t.Context()) })
	fnLocal, err := fns.Local()
	if err != nil {
		t.Fatal(err)
	}
	deny := func(*protocol.Caller, *transcode.Rpc, proto.Message) (string, error) {
		return "", status.Error(codes.PermissionDenied, "no grant of yours allows this call")
	}
	f := &fixtureServer{srv: srv, url: gatewayWith(t, protocol.Settings{}, protocol.Options{
		Version: "test", Local: []protocol.Local{local, fnLocal}, Surfaces: slices.Concat(srv.Surfaces(), fns.Surfaces()), Identity: protocol.Identity{Authorize: deny}})}
	for _, route := range []string{"/arrow/fn/v1/loc?repository=" + repo.id, "/arrow/fn/v1/loc"} {
		if ans, body := f.get(t, route); ans.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s: %d %.80s", route, ans.StatusCode, body)
		}
	}
}

// The rpc policy (protocol.rpcs) holds for a routed surface in either mode: an rpc the policy
// leaves out is not served on the route that reads it, with sign-in off and with it on.
func TestRoutedSurfaceFollowsRpcPolicy(t *testing.T) {
	s, dirs := twoRepos(t)
	srv, local := startServer(t, s)
	a := repoOf(t, srv, dirs[0])
	allow := func(*protocol.Caller, *transcode.Rpc, proto.Message) (string, error) { return "", nil }
	for name, authz := range map[string]protocol.Authorize{"signin off": nil, "signin on": allow} {
		for _, rpc := range []string{"GetFile", "FindFiles", "GetActivity", "ListFileStats", "RunQuery"} {
			f := &fixtureServer{srv: srv, url: gatewayWith(t,
				protocol.Settings{Rpcs: protocol.Policy{Deny: []string{"source." + rpc}}},
				protocol.Options{Version: "test", Local: []protocol.Local{local}, Surfaces: srv.Surfaces(), Identity: protocol.Identity{Authorize: authz}})}
			for route, path := range surfaceRoutes(a) {
				want := map[string]string{"raw": "GetFile", "arrow files": "FindFiles", "arrow activity": "GetActivity", "arrow stats": "ListFileStats", "arrow query": "RunQuery"}[route]
				if want != rpc {
					continue
				}
				if ans, body := f.get(t, path); ans.StatusCode != http.StatusNotFound {
					t.Errorf("%s, %s with %s denied: %d %.80s", name, route, rpc, ans.StatusCode, body)
				}
			}
		}
	}
}

// The never_share list holds in the answers of the real source server: a search cut short
// does not name a listed repository as unfinished, and neither the job list nor its stream
// carries a listed repository's jobs, whatever state they are in and also after the
// repository is removed. Other repositories' jobs stay.
func TestNeverShareFiltersSourceAnswers(t *testing.T) {
	s, dirs := twoRepos(t)
	srv, local := startServer(t, s)
	srv.AllowLocalFolders(true)
	n := admit(t, srv, local)
	session := remote(n.person(t, "root", identity.RoleAdmin, ""))
	read := func(route string, q url.Values, out proto.Message) {
		t.Helper()
		ans, body := n.f.get(t, route+"?"+q.Encode(), session...)
		if ans.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d %.200s", route, ans.StatusCode, body)
		}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, out); err != nil {
			t.Fatal(err)
		}
	}

	// The machine's own caller, on a gateway with no identity service, runs the jobs.
	own := &fixtureServer{srv: srv, url: gatewayWith(t, protocol.Settings{}, protocol.Options{Version: "test", Local: []protocol.Local{local}})}
	add := func(name string) (dir string, job *sourcev1.SyncJob) {
		t.Helper()
		dir = gittest.Init(t)
		gittest.Commit(t, dir, "a.txt", name+"\n", "only")
		var out sourcev1.AddRepositoryResponse
		if code := own.send(t, http.MethodPost, "/v1/source/repositories", `{"url": "`+dir+`", "sync_interval_seconds": 0}`, &out); code != http.StatusOK {
			t.Fatalf("add %s: %d", name, code)
		}
		if job = own.waitJob(t, out.GetJob().GetId()); job.GetState() != syncer.StateDone {
			t.Fatalf("add %s: %v", name, job)
		}
		return dir, job
	}
	listed, listedJob := add("listed")
	_, openJob := add("open")

	jobs := func() (list, watch []string) {
		t.Helper()
		ids := func(jobs []*sourcev1.SyncJob) (out []string) {
			for _, j := range jobs {
				out = append(out, j.GetId())
			}
			slices.Sort(out)
			return out
		}
		var l sourcev1.ListSyncJobsResponse
		read("/v1/source/sync-jobs", nil, &l)
		var w sourcev1.WatchSyncJobsResponse
		n.f.watchRoute(t, "/v1/source/sync-jobs/watch", nil, session...)(&w)
		return ids(l.GetJobs()), ids(w.GetJobs())
	}
	expect := func(when string, want ...string) {
		t.Helper()
		slices.Sort(want)
		if list, watch := jobs(); !slices.Equal(list, want) || !slices.Equal(watch, want) {
			t.Errorf("%s: list %v, watch %v, want %v", when, list, watch, want)
		}
	}
	partial := func() []string {
		t.Helper()
		var r sourcev1.SearchResponse
		read("/v1/source/search", url.Values{"text": {"ü"}, "timeout": {"0.000000001s"}}, &r)
		for _, g := range r.GetGroups() {
			if g.GetKind() == sourcev1.SearchKind_SEARCH_KIND_CODE {
				return g.GetPartialRepos()
			}
		}
		t.Fatalf("no code group: %v", &r)
		return nil
	}

	expect("no list", listedJob.GetId(), openJob.GetId())
	// The lake is polled, so search sees a repository a moment after its job is done.
	var whole []string
	testwait.Eventually(t, "every repository in partial_repos, each by its id: they share a display name", func() bool {
		whole = partial()
		return len(whole) == 4 && slices.Contains(whole, listedJob.GetRepo()) && slices.Contains(whole, openJob.GetRepo())
	})

	n.svc.Shares = p2p.NewShares(nil)
	if err := n.svc.Shares.SetNever([]string{"file:" + listed, "file:" + dirs[1]}); err != nil {
		t.Fatal(err)
	}
	expect("done", openJob.GetId())
	if got := partial(); len(got) != len(whole)-2 || slices.Contains(got, listedJob.GetRepo()) {
		t.Errorf("partial repos = %q, want %q without the two listed", got, whole)
	}

	// A sync that fails: the folder is gone.
	if err := os.Rename(listed, listed+"-moved"); err != nil {
		t.Fatal(err)
	}
	var synced sourcev1.SyncRepositoryResponse
	if code := own.send(t, http.MethodPost, "/v1/source/repositories/"+listedJob.GetRepo()+"/sync", "{}", &synced); code != http.StatusOK {
		t.Fatalf("sync: %d", code)
	}
	if j := own.waitJob(t, synced.GetJob().GetId()); j.GetState() != syncer.StateFailed {
		t.Fatalf("sync of a missing folder: %v", j)
	}
	expect("failed", openJob.GetId())

	// Removed: the server still remembers the jobs.
	if code := own.send(t, http.MethodDelete, "/v1/source/repositories/"+listedJob.GetRepo(), "", nil); code != http.StatusOK {
		t.Fatalf("remove: %d", code)
	}
	var kept sourcev1.ListSyncJobsResponse
	own.rest(t, "/v1/source/sync-jobs", nil, &kept)
	if len(kept.GetJobs()) != 3 {
		t.Fatalf("the server remembers %d jobs, want 3", len(kept.GetJobs()))
	}
	expect("removed", openJob.GetId())

	// Collected: no row of the lake names the repository any more.
	n.svc.Resolve = func(string) (id, key string, ok bool) { return "", "", false }
	n.svc.AnyRepoKey = func(string, func(key string) bool) bool { return false }
	expect("collected", openJob.GetId())
}

// codeRepo is one of the two repositories of the code section's tests.
type codeRepo struct {
	id, key, dir string
	path         string // a file of it that defines something
	name         string // what that file defines
	mark         string // text only the code of this repository holds
	old, head    string // two commits that both define name
}

// codeBed is two parsed repositories behind a gateway with sign-in and the function
// service, wired as `ahto serve` wires them: one to be listed in never_share. Both define
// Shared, the listed one in six files, and each has a name of its own.
func codeBed(t *testing.T) (n *admitted, open, listed codeRepo) {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	build := func(dirName, own, mark string, shared int) codeRepo {
		parent := t.TempDir()
		gittest.Git(t, parent, "init", "-q", "-b", "main", dirName)
		w := filepath.Join(parent, dirName)
		body := func(name, v string) string {
			return "func " + name + "() string {\n\treturn \"" + mark + v + "\"\n}\n"
		}
		path := dirName + "dir/own.go"
		gittest.Commit(t, w, path, "package "+dirName+"dir\n\n"+body(own, ""), "add "+own)
		old := ""
		for i := range shared {
			d := dirName + "dir/s" + strconv.Itoa(i)
			old = gittest.Commit(t, w, d+"/shared.go", "package s\n\n"+body("Shared", ""), "add Shared "+strconv.Itoa(i))
		}
		head := gittest.Commit(t, w, "README.md", dirName+"\n", "readme")
		gittest.Git(t, w, "tag", "v1")
		crawlParsed(t, s, w)
		return codeRepo{key: "file:" + w, dir: w, path: path, name: own, mark: mark, old: old, head: head}
	}
	open = build("open", "OpenOnly", "MARKopen", 1)
	listed = build("listed", "ListedOnly", "MARKlisted", 6)

	srv, local := startServer(t, s)
	for _, r := range []*codeRepo{&open, &listed} {
		id, _, ok := srv.ResolveRepo(r.key)
		if !ok {
			t.Fatalf("%s does not resolve", r.key)
		}
		r.id = id
	}
	fns, err := function.NewServer(function.ServerOptions{Dir: t.TempDir(), Resolve: srv.FunctionResolve(),
		RepoOf: srv.FunctionRepoOf(), Builtins: srv.Builtins(), Logger: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fns.Close(context.WithoutCancel(t.Context())) })
	fnLocal, err := fns.Local()
	if err != nil {
		t.Fatal(err)
	}
	n = admitWith(t, srv, []protocol.Local{local, fnLocal}, slices.Concat(srv.Surfaces(), fns.Surfaces()))
	n.svc.Builtin = fns.IsBuiltin
	n.svc.Shares = p2p.NewShares(nil)
	return n, open, listed
}

// codeAsk is one call of explain_symbol.
type codeAsk struct {
	repo, commit, names, section string
	repos                        []string // a list of repositories, in place of repo
}

// headerTransport adds the headers of a caller to every request of an MCP client.
type headerTransport []string

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for i := 0; i+1 < len(h); i += 2 {
		r.Header.Set(h[i], h[i+1])
	}
	return fixtureClient.Transport.RoundTrip(r)
}

// codeDoors are the ways a call of explain_symbol reaches a gateway. Each answers whether
// the call was served and the whole answer or refusal.
func codeDoors() map[string]func(t *testing.T, url string, h []string, a codeAsk) (bool, string) {
	clean := func(m map[string]any) map[string]any {
		for k, v := range m {
			if v == "" {
				delete(m, k)
			}
		}
		return m
	}
	request := func(a codeAsk) map[string]any {
		r := clean(map[string]any{"name": "explain_symbol", "repository": a.repo, "commit_oid": a.commit,
			"args": map[string]any{"name": a.names, "section": a.section}})
		if a.repos != nil {
			r["repositories"] = a.repos
		}
		return r
	}
	tool := func(name string, args func(codeAsk) map[string]any) func(*testing.T, string, []string, codeAsk) (bool, string) {
		return func(t *testing.T, url string, h []string, a codeAsk) (bool, string) {
			t.Helper()
			session := mcpSession(t, url, "", &http.Client{Transport: headerTransport(h)})
			defer func() { _ = session.Close() }()
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args(a)})
			if err != nil {
				return false, err.Error()
			}
			b, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			return !res.IsError, string(b)
		}
	}
	send := func(t *testing.T, method, url string, h []string, body any) (int, string) {
		t.Helper()
		var in io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			in = bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, url, in)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(h); i += 2 {
			req.Header.Set(h[i], h[i+1])
		}
		resp, err := fixtureClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		out, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(out)
	}
	return map[string]func(*testing.T, string, []string, codeAsk) (bool, string){
		"mcp explain_symbol": tool("explain_symbol", func(a codeAsk) map[string]any {
			return clean(map[string]any{"name": a.names, "section": a.section, "repository": a.repo, "commit": a.commit})
		}),
		"mcp function_call": tool("function_call", request),
		"http": func(t *testing.T, base string, h []string, a codeAsk) (bool, string) {
			t.Helper()
			code, out := send(t, http.MethodPost, base+"/v1/functions/explain_symbol/call", h, request(a))
			return code == http.StatusOK, out
		},
		"rpc": func(t *testing.T, base string, h []string, a codeAsk) (bool, string) {
			t.Helper()
			code, out := send(t, http.MethodPost, base+"/rpc", h, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "function.Call", "params": request(a)})
			return code == http.StatusOK && !strings.Contains(out, `"error":{`), out
		},
		"arrow": func(t *testing.T, base string, h []string, a codeAsk) (bool, string) {
			t.Helper()
			q := url.Values{"name": {a.names}, "section": {a.section}}
			if a.repo != "" {
				q.Set("repository", a.repo)
			}
			if a.commit != "" {
				q.Set("commit", a.commit)
			}
			code, out := send(t, http.MethodGet, base+"/arrow/fn/v1/explain_symbol?"+q.Encode(), h, nil)
			return code == http.StatusOK, out
		},
	}
}

// The code section follows the never_share list: what is listed is given to the owner on
// this machine only, whatever the call names and whatever was answered before.
func TestExplainCodeFollowsNeverShare(t *testing.T) {
	if !duckdb.ArrowBuilt {
		t.Skip("explain_symbol needs Arrow")
	}
	n, open, listed := codeBed(t)
	admin := n.person(t, "root", identity.RoleAdmin, "")
	owner, far := []string{protocol.SessionHeader, admin, protocol.WriteHeader, ownerWrite}, remote(admin)
	sections := []string{"code", "all,code"}
	doors := codeDoors()
	// The calls that reach the listed repository.
	var reach []codeAsk
	for _, section := range sections {
		for _, repo := range []string{listed.id, listed.key, "listed"} {
			reach = append(reach, codeAsk{repo: repo, names: "ListedOnly", section: section})
		}
		for _, commit := range []string{"", listed.head, listed.old} {
			for _, names := range []string{"ListedOnly", "Shared", "OpenOnly,ListedOnly"} {
				reach = append(reach, codeAsk{commit: commit, names: names, section: section})
			}
		}
	}

	// Before the list holds it, the remote admin is answered; the answers are kept.
	for door, ask := range doors {
		for _, section := range sections {
			a := codeAsk{repo: listed.id, names: "ListedOnly", section: section}
			if ok, out := ask(t, n.f.url, far, a); !ok || !strings.Contains(out, listed.mark) {
				t.Errorf("%s, before the list, %+v: served %v: %.300s", door, a, ok, out)
			}
			// Asked again, the answer is the kept one, so what follows asks past a kept answer.
			if _, out := ask(t, n.f.url, far, a); door == "http" && !strings.Contains(strings.ReplaceAll(out, " ", ""), `"cached":true`) {
				t.Errorf("%s, %+v: the answer was not kept: %.300s", door, a, out)
			}
		}
	}

	if err := n.svc.Shares.SetNever([]string{listed.key}); err != nil {
		t.Fatal(err)
	}
	for door, ask := range doors {
		for _, a := range reach {
			// The owner asks first, so an answer to exactly this call is kept.
			ownerOK, ownerOut := ask(t, n.f.url, owner, a)
			if a.repo != "" && a.repo != "listed" && (!ownerOK || !strings.Contains(ownerOut, listed.mark)) {
				t.Errorf("%s, owner, %+v: served %v: %.300s", door, a, ownerOK, ownerOut)
			}
			ok, out := ask(t, n.f.url, far, a)
			if ok || !strings.Contains(out, "never_share") || strings.Contains(out, listed.mark) || strings.Contains(out, "listeddir") {
				t.Errorf("%s, remote, %+v: served %v: %.300s", door, a, ok, out)
			}
		}
		// Naming the other repository: nothing of the listed one, in rows or in counts.
		for _, section := range sections {
			for _, commit := range []string{"", open.old} {
				a := codeAsk{repo: open.id, commit: commit, names: "OpenOnly,ListedOnly,Shared", section: section}
				ok, out := ask(t, n.f.url, far, a)
				if !ok || door != "arrow" && !strings.Contains(out, "not_found") || !strings.Contains(out, open.mark) {
					t.Errorf("%s, %+v: served %v: %.600s", door, a, ok, out)
				}
				for _, no := range []string{listed.mark, "listeddir", "more definition"} {
					if strings.Contains(out, no) {
						t.Errorf("%s, %+v: the answer holds %q: %.600s", door, a, no, out)
					}
				}
			}
		}
	}
	// A list of repositories that holds the listed one, on the doors whose request has one.
	for _, door := range []string{"mcp function_call", "http", "rpc"} {
		for _, repos := range [][]string{{listed.id}, {open.id, listed.id}, {open.id, listed.key}} {
			for _, section := range sections {
				a := codeAsk{repos: repos, names: "Shared", section: section}
				ok, out := doors[door](t, n.f.url, far, a)
				if ok || !strings.Contains(out, "never_share") || strings.Contains(out, listed.mark) {
					t.Errorf("%s, remote, %+v: served %v: %.300s", door, a, ok, out)
				}
			}
		}
	}
}

// The code section is given to a caller exactly when source_get_file gives the file of the
// same path and commit, for every kind of caller. A caller with a scoped grant only is the
// exception: a call of a function needs its role on the node, so it is given less.
func TestExplainCodeFollowsGetFile(t *testing.T) {
	if !duckdb.ArrowBuilt {
		t.Skip("explain_symbol needs Arrow")
	}
	n, open, listed := codeBed(t)
	admin := n.person(t, "root", identity.RoleAdmin, "")
	member := n.person(t, "member", identity.RoleMember, "")
	scoped := n.person(t, "scoped", identity.RoleMember, open.key)
	scopedListed := n.person(t, "scoped-listed", identity.RoleMember, listed.key)
	network := n.person(t, "network", identity.RoleMember|identity.RoleNetworkRead, "")
	agent, agentKey := n.personKey(t, "agent", identity.RoleMember, "")
	agents := filepath.Join(t.TempDir(), "local-agents")
	if err := identity.SetLocalAgent(t.Context(), agents, "agent-key", agentKey); err != nil {
		t.Fatal(err)
	}
	n.svc.LocalAgents = identity.OpenLocalAgents(agents)
	if err := n.svc.Shares.SetNever([]string{listed.key}); err != nil {
		t.Fatal(err)
	}
	share := func(repo string) *p2p.Shares {
		s := p2p.NewShares([]p2p.Network{{ID: "acme", Share: []p2p.Share{{Repo: repo, Access: "read"}}}})
		if err := s.SetNever([]string{listed.key}); err != nil {
			t.Fatal(err)
		}
		return s
	}
	unshared := n.svc.Shares
	sharing, everything := share(open.key), share("*")

	for _, c := range []struct {
		who    string
		h      []string
		shares *p2p.Shares
		public bool
	}{
		{"owner on this machine", []string{protocol.SessionHeader, admin, protocol.WriteHeader, ownerWrite}, unshared, false},
		{"remote admin", remote(admin), unshared, false},
		{"member, nothing shared", remote(member), unshared, false},
		{"member, one shared", remote(member), sharing, false},
		{"member, all shared", remote(member), everything, false},
		{"member with network.read, one shared", remote(network), sharing, false},
		{"scoped grant", remote(scoped), sharing, false},
		{"scoped grant on the listed one", remote(scopedListed), sharing, false},
		{"agent credential", remote(agent), unshared, false},
		{"no session", remote(""), unshared, false},
		{"visitor of a public gateway", remote(""), unshared, true},
	} {
		n.svc.Shares, n.svc.Public = c.shares, c.public
		for _, r := range []codeRepo{open, listed} {
			for _, commit := range []string{r.head, r.old} {
				q := url.Values{"repo": {r.id}, "commit": {commit}, "path": {r.path}}
				ans, file := n.f.get(t, "/v1/source/file?"+q.Encode(), c.h...)
				read := ans.StatusCode == http.StatusOK
				want := read && !strings.HasPrefix(c.who, "scoped grant")
				for door, ask := range codeDoors() {
					for _, section := range []string{"code", "all,code"} {
						ok, out := ask(t, n.f.url, c.h, codeAsk{repo: r.id, commit: commit, names: r.name, section: section})
						if given := ok && strings.Contains(out, r.mark); given != want {
							t.Errorf("%s, %s, %s, section %s: code given %v, file given %v: %.200s %.200s",
								c.who, door, r.name, section, given, read, out, file)
						}
					}
				}
				t.Logf("%s, %s: file %d", c.who, r.name, ans.StatusCode)
			}
		}
	}
}

// A policy that denies the file rpc also refuses the code section: protocol.rpcs on every
// door, protocol.mcp on the MCP doors, a kept answer or not. The other sections go on.
func TestExplainCodeFollowsFilePolicy(t *testing.T) {
	if !duckdb.ArrowBuilt {
		t.Skip("explain_symbol needs Arrow")
	}
	n, open, _ := codeBed(t)
	srv := n.f.srv
	local, err := srv.Local()
	if err != nil {
		t.Fatal(err)
	}
	// One function server behind every gateway, so they share the kept answers.
	fns, err := function.NewServer(function.ServerOptions{Dir: t.TempDir(), Resolve: srv.FunctionResolve(),
		RepoOf: srv.FunctionRepoOf(), Builtins: srv.Builtins(), Logger: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fns.Close(context.WithoutCancel(t.Context())) })
	fnLocal, err := fns.Local()
	if err != nil {
		t.Fatal(err)
	}
	gateway := func(s protocol.Settings) string {
		return gatewayWith(t, s, protocol.Options{Version: "test", Local: []protocol.Local{local, fnLocal},
			Surfaces: slices.Concat(srv.Surfaces(), fns.Surfaces()), Builtin: fns.IsBuiltin})
	}
	deny := []string{"source_get_file"}
	free := gateway(protocol.Settings{})
	noRPC := gateway(protocol.Settings{Rpcs: protocol.Policy{Deny: deny}})
	noMCP := gateway(protocol.Settings{MCP: protocol.MCP{Deny: deny}})
	doors := codeDoors()
	ask := func(base, door, section string) (bool, string) {
		t.Helper()
		return doors[door](t, base, nil, codeAsk{repo: open.id, commit: open.head, names: open.name, section: section})
	}
	// served says the call is answered, and whether with the lines; refused, that it is
	// refused with no line, naming setting.
	served := func(base, door, section string, lines bool) {
		t.Helper()
		if ok, out := ask(base, door, section); !ok || strings.Contains(out, open.mark) != lines {
			t.Errorf("%s, section %q: served %v, lines wanted %v: %.400s", door, section, ok, lines, out)
		}
	}
	refused := func(base, door, section, setting string) {
		t.Helper()
		if ok, out := ask(base, door, section); ok || !strings.Contains(out, setting) || strings.Contains(out, open.mark) {
			t.Errorf("%s, section %q: served %v, want a refusal naming %s: %.400s", door, section, ok, setting, out)
		}
	}
	for _, section := range []string{"code", "all,code", "definition code"} {
		// Asked over HTTP first, so the answer is kept when the others ask the same.
		served(free, "http", section, true)
		served(noMCP, "http", section, true)
		if _, out := ask(noMCP, "http", section); !strings.Contains(strings.ReplaceAll(out, " ", ""), `"cached":true`) {
			t.Errorf("section %q: the answer was not kept: %.300s", section, out)
		}
		for door := range doors {
			refused(noRPC, door, section, "protocol.rpcs")
			if strings.HasPrefix(door, "mcp ") {
				refused(noMCP, door, section, "protocol.mcp")
			} else {
				served(noMCP, door, section, true)
			}
		}
	}
	for door := range doors {
		for _, section := range []string{"", "all", "definition"} {
			served(noRPC, door, section, false)
			served(noMCP, door, section, false)
		}
	}
	// Every name of the rpc counts, also at a gateway that does not serve the rpc itself.
	for _, name := range []string{"source.SourceService.GetFile", "source.GetFile", "source_get_file"} {
		for _, served := range [][]protocol.Local{{local, fnLocal}, {fnLocal}} {
			base := gatewayWith(t, protocol.Settings{Rpcs: protocol.Policy{Deny: []string{name}}}, protocol.Options{Version: "test",
				Local: served, Surfaces: fns.Surfaces(), Builtin: fns.IsBuiltin})
			refused(base, "http", "code", "protocol.rpcs")
		}
	}
}
