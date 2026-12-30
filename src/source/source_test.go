package source

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	depsv1 "github.com/inorbithr/ahto/sdk/go/ahto/deps/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/testmcp"
)

// fixturePaths are the 20 paths the fixture commits to, in a few directories, with a
// name that needs escaping, a binary file, and HTML and SVG that /raw must not render.
var fixturePaths = []string{
	"README.md", "a.txt", "docs/guide.md", "docs/api/ref.md", "src/main.go",
	"src/util.go", "src/lib/x.go", "src/lib/y.go", "src/lib/deep/z.go", "web/index.html",
	"web/logo.svg", "web/app.js", "test/a_test.go", "vendor/v/v.go", "bin/data.bin",
	"Makefile", "LICENSE", "dir with space/ü.txt", "cmd/tool/main.go", "notes.txt",
}

// fixture is a repository of 100 commits over fixturePaths: a side branch of 9 commits
// merged with --no-ff, a deleted file and the same file added again.
func fixture(t *testing.T) string {
	t.Helper()
	return sharedRepo(t, "fixture", buildFixture)
}

func buildFixture(t *testing.T) string {
	t.Helper()
	w := gittest.Init(t)
	n := 0
	commit := func(p string) {
		content := fmt.Sprintf("%s change %d\n", p, n)
		switch path.Ext(p) {
		case ".bin":
			content = fmt.Sprintf("\x00\x01\x02%d\xff", n)
		case ".html":
			content = fmt.Sprintf("<script>alert(%d)</script>\n", n)
		case ".svg":
			content = fmt.Sprintf("<svg xmlns=\"http://www.w3.org/2000/svg\"><script>alert(%d)</script></svg>\n", n)
		}
		gittest.Commit(t, w, p, content, fmt.Sprintf("commit %d: %s", n, p))
		n++
	}
	for i := 0; n < 100; i++ {
		switch n {
		case 40:
			gittest.Git(t, w, "checkout", "-q", "-b", "side")
			for j := range 9 {
				commit(fixturePaths[(j*3+1)%len(fixturePaths)])
			}
			gittest.Git(t, w, "checkout", "-q", "main")
		case 60:
			gittest.Git(t, w, "merge", "-q", "--no-ff", "-X", "theirs", "-m", "merge side", "side")
			n++
		case 70:
			gittest.Git(t, w, "rm", "-q", "notes.txt")
			gittest.Git(t, w, "commit", "-q", "-m", "delete notes.txt")
			n++
		default:
			commit(fixturePaths[(i*7)%len(fixturePaths)])
		}
	}
	if got := gittest.Git(t, w, "rev-list", "--count", "--all"); got != "100" {
		t.Fatalf("the fixture has %s commits, want 100", got)
	}
	gittest.Git(t, w, "tag", "-a", "-m", "release", "v1", "HEAD~5")
	return w
}

// crawlInto crawls src into the lake of s and, as ahto crawl does, derives the read
// models when derive is set.
func crawlInto(t testing.TB, s lake.Settings, src string, derive bool) {
	t.Helper()
	l := laketest.OpenWrite(t, s)
	defer func() { _ = l.Close() }()
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{Selection: crawl.Selection{Tags: []string{"*"}}}); err != nil {
		t.Fatal(err)
	}
	if derive {
		if _, err := query.Derive(t.Context(), l); err != nil {
			t.Fatal(err)
		}
	}
}

// crawlParsed crawls and derives src as crawlInto does, then parses it for symbols as
// ahto crawl does, so the symbol tools have definitions to answer.
func crawlParsed(t testing.TB, s lake.Settings, src string) {
	t.Helper()
	crawlInto(t, s, src, true)
	l := laketest.OpenWrite(t, s)
	if _, err := parse.Run(t.Context(), l, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
		_ = l.Close()
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
}

// fixtureServer is a crawled fixture behind a gateway with the source service.
type fixtureServer struct {
	w   string
	s   lake.Settings
	srv *Server
	url string
}

func serve(t *testing.T, w string) *fixtureServer { t.Helper(); return serveLake(t, w, true) }

// serveLake serves w crawled, with the read models derived or not: browse.go reads the
// base tables without them.
func serveLake(t *testing.T, w string, derive bool) *fixtureServer {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, derive)
	return serveSettings(t, w, s)
}

// serveSettings serves the lake of s, already crawled from w.
func serveSettings(t *testing.T, w string, s lake.Settings) *fixtureServer {
	t.Helper()
	return serveWith(t, w, s, nil)
}

// serveWith is serveSettings with more local services and surfaces next to the source
// service, made by with from the source server.
func serveWith(t *testing.T, w string, s lake.Settings, with func(*Server) ([]protocol.Local, []protocol.Surface)) *fixtureServer {
	t.Helper()
	srv, local := startServer(t, s)
	locals, surfaces := []protocol.Local{local}, srv.Surfaces()
	if with != nil {
		more, moreSurfaces := with(srv)
		locals, surfaces = append(locals, more...), append(surfaces, moreSurfaces...)
	}
	hs := gatewayURL(t, "test", locals, surfaces)
	return &fixtureServer{w: w, s: s, srv: srv, url: hs}
}

// startServer opens the server over the lake of s and waits for its heads.
func startServer(t *testing.T, s lake.Settings) (*Server, protocol.Local) {
	t.Helper()
	return startWith(t, s, (*Server).Start)
}

// startWith is startServer with start in place of Start: with StartReader the server does not
// sync by itself, so only the test writes the lake.
func startWith(t *testing.T, s lake.Settings, start func(*Server)) (*Server, protocol.Local) {
	t.Helper()
	srv, err := New(s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	start(srv)
	t.Cleanup(func() { _ = srv.Close() })
	// Start answers at once and gates a cold repository (#1422): the fixtures read the lake,
	// so they wait for the heads as `--warm-wait` used to.
	<-srv.Warmed()
	local, err := srv.Local()
	if err != nil {
		t.Fatal(err)
	}
	return srv, local
}

// immutable is the Cache-Control of an answer named by object or commit id, with sign-in off.
const immutable = protocol.ImmutableCache

// gatewayURL serves a gateway over the local services and surfaces and answers its URL.
// It is the one place the source tests, and the MCP benchmark, build a gateway.
func gatewayURL(t testing.TB, version string, locals []protocol.Local, surfaces []protocol.Surface) string {
	t.Helper()
	return gatewayWith(t, protocol.Settings{}, protocol.Options{Version: version, Local: locals, Surfaces: surfaces})
}

// gatewayWith is gatewayURL for a gateway with its own settings and options (Authorize, for one).
func gatewayWith(t testing.TB, s protocol.Settings, o protocol.Options) string {
	t.Helper()
	o.Logger = zerolog.Nop()
	g, err := protocol.New(t.Context(), s, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	hs := httptest.NewServer(g.Router())
	t.Cleanup(hs.Close)
	return hs.URL
}

// mcpSession opens an MCP session on a gateway's /mcp endpoint (query included, such as
// "?tools=full"). A nil client is the default one. The gateway does not expose its
// *mcp.Server, so the transport is streamable HTTP against the httptest server.
func mcpSession(t testing.TB, base, query string, hc *http.Client) *mcp.ClientSession {
	t.Helper()
	return testmcp.Session(t, base+"/mcp"+query, hc)
}

// fixtureClient is the client of every fixture request. It has its own transport because
// httptest.Server.Close closes the idle connections of http.DefaultTransport, and with
// parallel tests that closed a connection another test had just taken for a request
// ("http: CloseIdleConnections called", #1843).
var fixtureClient = &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}

// answer is the status and headers of an answer whose body was read and closed.
type answer struct {
	StatusCode int
	Header     http.Header
}

// get sends a GET with headers and returns the answer and its body.
func (f *fixtureServer) get(t *testing.T, path string, header ...string) (answer, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.url+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := fixtureClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer{resp.StatusCode, resp.Header}, body
}

// rest calls a REST route and decodes a 200 answer into out.
func (f *fixtureServer) rest(t *testing.T, route string, q url.Values, out proto.Message) answer {
	t.Helper()
	resp, body := f.get(t, route+"?"+q.Encode())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s?%s: %d %s", route, q.Encode(), resp.StatusCode, body)
	}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, out); err != nil {
		t.Fatalf("GET %s: %v: %s", route, err, body)
	}
	return resp
}

// catBlob is the bytes of a blob as git prints them.
func catBlob(t *testing.T, w, oid string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "cat-file", "blob", oid) //nolint:gosec // a test runs git on its fixture
	cmd.Dir = w
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git cat-file blob %s: %v", oid, err)
	}
	return out
}

// lsDir is `git ls-tree` of one directory (the root when empty) as "mode oid path".
func lsDir(t *testing.T, w, commit, dir string) []string {
	t.Helper()
	args := []string{"-c", "core.quotePath=false", "ls-tree", "--format=%(objectmode) %(objectname) %(path)", commit}
	if dir != "" {
		args = append(args, "--", dir+"/")
	}
	if out := gittest.Git(t, w, args...); out != "" {
		return strings.Split(out, "\n")
	}
	return nil
}

// A ListHistory token is the shared page_token: it pages the request that made it, in any
// page size, and any other request refuses it with paging.ErrToken.
func TestListHistoryTokenBound(t *testing.T) {
	t.Parallel()
	w := fixture(t)
	f := serve(t, w)
	ctx := t.Context()
	head := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "main"))
	prev := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "main~1"))
	first, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Commit: head, Limit: 2})
	if err != nil || first.GetNextPageToken() == "" {
		t.Fatalf("first page: %v, token %q", err, first.GetNextPageToken())
	}
	tok := first.GetNextPageToken()
	for _, r := range []*sourcev1.ListHistoryRequest{
		{Commit: head, Limit: 5, PageToken: tok},
		{Commit: head, PageSize: 3, PageToken: tok},
	} {
		if _, err := f.srv.ListHistory(ctx, r); err != nil {
			t.Errorf("another page size %v: %v, want the token accepted", r, err)
		}
	}
	for name, r := range map[string]*sourcev1.ListHistoryRequest{
		"another path":   {Commit: head, Path: "README.md", Limit: 2, PageToken: tok},
		"oldest first":   {Commit: head, OldestFirst: true, Limit: 2, PageToken: tok},
		"another commit": {Commit: prev, Limit: 2, PageToken: tok},
	} {
		if _, err := f.srv.ListHistory(ctx, r); !errors.Is(err, paging.ErrToken) {
			t.Errorf("%s: %v, want paging.ErrToken", name, err)
		}
	}
}

// GetTree and ListHistory equal git ls-tree and git log --first-parent --no-renames for
// every directory and path of the fixture, at commits before, at and after the merge,
// read from the base tables and from the read models.
func TestTreeHistoryMatchGit(t *testing.T) {
	t.Parallel()
	w := fixture(t)
	base, derived := serveLake(t, w, false), serveLake(t, w, true)
	t.Run("base", func(t *testing.T) { treeHistoryMatchGit(t, base) })
	t.Run("derived", func(t *testing.T) { treeHistoryMatchGit(t, derived) })
	// The read models give the answers of the base tables: every directory with its facts,
	// and every file with its owners and co-changed files.
	ctx := t.Context()
	chain := strings.Split(gittest.Git(t, w, "rev-list", "--first-parent", "main"), "\n")
	for _, c := range []string{chain[0], chain[len(chain)/2]} {
		for _, dir := range append([]string{""}, strings.Split(gittest.Git(t, w, "ls-tree", "-r", "-d", "--name-only", c), "\n")...) {
			want, err := base.srv.GetTree(ctx, &sourcev1.GetTreeRequest{Commit: c, Path: dir})
			if err != nil {
				t.Fatal(err)
			}
			got, err := derived.srv.GetTree(ctx, &sourcev1.GetTreeRequest{Commit: c, Path: dir})
			if err != nil || !proto.Equal(got, want) {
				t.Errorf("GetTree %s %q from the read models:\n got %v %v\nwant %v", c, dir, got, err, want)
			}
		}
		for _, p := range strings.Split(gittest.Git(t, w, "-c", "core.quotePath=false", "ls-tree", "-r", "--name-only", c), "\n") {
			want, err := base.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: c, Path: p})
			if err != nil {
				t.Fatal(err)
			}
			got, err := derived.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: c, Path: p})
			if err == nil { // the two lakes name the repository differently
				got.RawUrl, want.RawUrl = "", ""
			}
			if err != nil || !proto.Equal(got, want) {
				t.Errorf("GetFile %s %q from the read models:\n got %v %v\nwant %v", c, p, got, err, want)
			}
		}
	}
}

func treeHistoryMatchGit(t *testing.T, f *fixtureServer) {
	ctx := t.Context()
	chain := strings.Split(gittest.Git(t, f.w, "rev-list", "--first-parent", "main"), "\n")
	commits := []string{chain[0], chain[len(chain)/3], chain[len(chain)/2], chain[len(chain)-1]}
	paths := map[string]bool{}
	for _, p := range strings.Split(gittest.Git(t, f.w, "-c", "core.quotePath=false", "log", "--all", "--name-only", "--format="), "\n") {
		for p != "" && p != "." {
			paths[p] = true
			p = path.Dir(p)
		}
	}
	if len(paths) < 20 {
		t.Fatalf("the fixture has %d paths", len(paths))
	}
	for _, c := range commits {
		dirs := append([]string{""}, strings.Split(gittest.Git(t, f.w, "-c", "core.quotePath=false", "ls-tree", "-r", "-d", "--name-only", c), "\n")...)
		for _, dir := range dirs {
			tree, err := f.srv.GetTree(ctx, &sourcev1.GetTreeRequest{Commit: c, Path: dir})
			if err != nil {
				t.Fatalf("GetTree %s %q: %v", c, dir, err)
			}
			var got []string
			for _, e := range tree.GetEntries() {
				got = append(got, e.GetMode()+" "+e.GetOid()+" "+e.GetPath())
				log := gittest.Log(t, f.w, c, e.GetPath())
				if e.GetCommits() != int64(len(log)) || e.GetLastChange().GetCommit() != log[0] {
					t.Errorf("GetTree %s %q: %s has %d commits, last %s; git log has %d, last %s",
						c, dir, e.GetPath(), e.GetCommits(), e.GetLastChange().GetCommit(), len(log), log[0])
				}
			}
			if want := lsDir(t, f.w, c, dir); !slices.Equal(got, want) {
				t.Errorf("GetTree %s %q:\n got %q\nwant %q", c, dir, got, want)
			}
		}
		for p := range paths {
			var got []string
			token := ""
			for pages := 0; ; pages++ {
				h, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Commit: c, Path: p, PageToken: token, Limit: 7})
				if err != nil {
					t.Fatalf("ListHistory %s %q: %v", c, p, err)
				}
				if len(h.GetCommits()) > 7 || pages > 100 {
					t.Fatalf("ListHistory %s %q: a page of %d", c, p, len(h.GetCommits()))
				}
				for _, s := range h.GetCommits() {
					got = append(got, s.GetCommit())
				}
				if token = h.GetNextPageToken(); token == "" {
					break
				}
			}
			want := gittest.Log(t, f.w, c, p)
			if !slices.Equal(got, want) {
				t.Errorf("ListHistory %s %q: got %d commits, git log %d", c, p, len(got), len(want))
			}
			// oldest first is git log --reverse, paged the same
			got = got[:0]
			for token, pages := "", 0; pages == 0 || token != ""; pages++ {
				h, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Commit: c, Path: p, PageToken: token, PageSize: 3, OldestFirst: true})
				if err != nil || len(h.GetCommits()) > 3 || pages > 100 {
					t.Fatalf("ListHistory oldest first %s %q: %v", c, p, err)
				}
				for _, s := range h.GetCommits() {
					got = append(got, s.GetCommit())
				}
				token = h.GetNextPageToken()
			}
			reversed := slices.Clone(want)
			slices.Reverse(reversed)
			if !slices.Equal(got, reversed) {
				t.Errorf("ListHistory oldest first %s %q: %q, want %q", c, p, got, reversed)
			}
		}
	}

	head := gittest.Git(t, f.w, "rev-parse", "main")
	for rev, want := range map[string]string{"": head, "HEAD": head, "main": head, "side": gittest.Git(t, f.w, "rev-parse", "side"),
		"v1": gittest.Git(t, f.w, "rev-parse", "v1^{commit}"), chain[3]: chain[3]} {
		r, err := f.srv.Resolve(ctx, &sourcev1.ResolveRequest{Rev: rev, Path: "src/lib"})
		if err != nil || r.GetCommit() != want || r.GetKind() != "tree" || r.GetObject() != gittest.Git(t, f.w, "rev-parse", want+":src/lib") {
			t.Errorf("Resolve %q: %v %v, want %s", rev, r, err, want)
		}
	}
	// a short id is a prefix of one commit of the repository, as git takes it
	if tr, err := f.srv.GetTree(ctx, &sourcev1.GetTreeRequest{Commit: strings.ToUpper(head[:7])}); err != nil || tr.GetCommit() != head {
		t.Errorf("GetTree with a short id: %v %v, want %s", tr.GetCommit(), err, head)
	}
	if _, err := f.srv.GetTree(ctx, &sourcev1.GetTreeRequest{Commit: "0000000"}); status.Code(err) != codes.NotFound {
		t.Errorf("GetTree with a prefix of no commit: %v, want NotFound", err)
	}
	// a branch, HEAD or no commit is the commit it names now, as Resolve takes a rev
	for _, rev := range []string{"main", "HEAD", ""} {
		if tr, err := f.srv.GetTree(ctx, &sourcev1.GetTreeRequest{Commit: rev}); err != nil || tr.GetCommit() != head {
			t.Errorf("GetTree with commit %q: %v %v, want %s", rev, tr.GetCommit(), err, head)
		}
	}
	for _, bad := range []string{head[:3], "xyz1234"} {
		if _, err := f.srv.GetTree(ctx, &sourcev1.GetTreeRequest{Commit: bad}); status.Code(err) != codes.NotFound {
			t.Errorf("GetTree with commit %q: %v, want NotFound", bad, err)
		}
	}
	// with content set GetFile carries the text, whole or a range of lines
	file, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: head[:10], Path: "README.md", Content: true})
	if want := gittest.Git(t, f.w, "show", head+":README.md"); err != nil || strings.TrimSpace(file.GetText()) != want ||
		file.GetTotalLines() != 1 || file.GetBinary() || file.GetTruncated() || file.GetCommit() != head {
		t.Errorf("GetFile with content: %q %d %v, want %q", file.GetText(), file.GetTotalLines(), err, want)
	}
	if bare, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: head, Path: "README.md"}); err != nil || bare.GetText() != "" || bare.GetRawUrl() == "" {
		t.Errorf("GetFile without content: %v %v, want no text and a raw_url", bare, err)
	}
	// a range of lines without content still carries the text
	if lines, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: head, Path: "README.md", StartLine: 1, EndLine: 1}); err != nil || lines.GetText() == "" {
		t.Errorf("GetFile lines 1 to 1 without content: %v %v, want the text", lines, err)
	}
	// a match without content carries only the matching lines, numbered, without the owners
	if m, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: head, Path: "README.md", Match: "."}); err != nil ||
		!strings.HasPrefix(m.GetText(), "1:") || len(m.GetOwners()) != 0 || m.GetTotalLines() != 1 {
		t.Errorf("GetFile with a match: %v %v, want line 1 numbered and no authors", m, err)
	}
	if m, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: head, Path: "README.md", Match: "no such words"}); err != nil || m.GetText() != "" {
		t.Errorf("GetFile with a match nothing matches: %q %v", m.GetText(), err)
	}
	if _, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: head, Path: "README.md", Match: "("}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("GetFile with a broken match: %v, want InvalidArgument", err)
	}
	for _, r := range [][2]int32{{2, 0}, {-1, 0}, {3, 2}} {
		if _, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: head, Path: "README.md", Content: true, StartLine: r[0], EndLine: r[1]}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("GetFile lines %v: %v, want InvalidArgument", r, err)
		}
	}
	if _, err := f.srv.GetTree(ctx, &sourcev1.GetTreeRequest{Commit: head, Path: "no/such"}); status.Code(err) != codes.NotFound {
		t.Errorf("GetTree of a missing path: %v, want NotFound", err)
	}
	// the root is every commit of the first-parent chain, however the client spells it
	all := strings.Split(gittest.Git(t, f.w, "log", "--first-parent", "--format=%H", head), "\n")
	for _, root := range []string{"", "/", ".", "./"} {
		h, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Commit: head, Path: root, Limit: 1000})
		var got []string
		for _, s := range h.GetCommits() {
			got = append(got, s.GetCommit())
		}
		if err != nil || !slices.Equal(got, all) {
			t.Errorf("ListHistory of the root %q: %d commits, %v; git log has %d", root, len(got), err, len(all))
		}
	}
	// a window of author time, [since, until), lists only its commits, paged the same
	var dated []string
	at := map[string]int64{}
	for l := range strings.Lines(gittest.Git(t, f.w, "log", "--first-parent", "--format=%H %at", head)) {
		oid, ts, _ := strings.Cut(strings.TrimSpace(l), " ")
		n, err := strconv.ParseInt(ts, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		dated, at[oid] = append(dated, oid), n
	}
	since, until := at[dated[len(dated)*3/4]], at[dated[len(dated)/4]]+1
	var inWindow []string
	for _, oid := range dated {
		if at[oid] >= since && at[oid] < until {
			inWindow = append(inWindow, oid)
		}
	}
	var got []string
	for token, pages := "", 0; pages == 0 || token != ""; pages++ {
		h, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Commit: head, PageToken: token, Limit: 2,
			Since: timestamppb.New(time.Unix(since, 0)), Until: timestamppb.New(time.Unix(until, 0))})
		if err != nil || pages > 100 {
			t.Fatalf("ListHistory in a window: %v", err)
		}
		for _, s := range h.GetCommits() {
			got = append(got, s.GetCommit())
		}
		token = h.GetNextPageToken()
	}
	if len(inWindow) == 0 || !slices.Equal(got, inWindow) {
		t.Errorf("ListHistory in [%d, %d): %q, want %q", since, until, got, inWindow)
	}
	if h, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Commit: head, Since: timestamppb.New(time.Unix(slices.Max(slices.Collect(maps.Values(at)))+1, 0))}); err != nil || len(h.GetCommits()) != 0 {
		t.Errorf("ListHistory after the newest commit: %v %v, want none", h, err)
	}
	if _, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Commit: head, Since: timestamppb.New(time.Unix(until, 0)), Until: timestamppb.New(time.Unix(since, 0))}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("ListHistory with until before since: %v, want InvalidArgument", err)
	}
	if h, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Commit: head, Limit: 1001}); err != nil || len(h.GetCommits()) == 0 {
		t.Errorf("ListHistory limit 1001 is the maximum: %v %v", h, err)
	}
	if _, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Commit: head, Limit: -1}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("ListHistory limit -1: %v, want InvalidArgument", err)
	}
	c, err := f.srv.GetCommit(ctx, &sourcev1.GetCommitRequest{Commit: head})
	if err != nil || c.GetTree() != gittest.Git(t, f.w, "rev-parse", "main^{tree}") || len(c.GetChanges()) != 1 {
		t.Errorf("GetCommit: %v %v", c, err)
	}
	// Line counts are git's numstat of the commit against its first parent.
	if ch := c.GetChanges(); len(ch) == 1 {
		want := strings.TrimRight(gittest.Git(t, f.w, "diff-tree", "-r", "--no-commit-id", "-z", "--numstat", "main^", "main"), "\x00")
		if got := fmt.Sprintf("%d\t%d\t%s", ch[0].GetAdditions(), ch[0].GetDeletions(), ch[0].GetPath()); ch[0].Additions == nil || got != want || ch[0].GetBinary() {
			t.Errorf("GetCommit numstat %q, want %q", got, want)
		}
	}
	merge := gittest.Git(t, f.w, "rev-parse", ":/merge side")
	if c, err := f.srv.GetCommit(ctx, &sourcev1.GetCommitRequest{Commit: merge}); err != nil || len(c.GetParents()) != 2 {
		t.Errorf("GetCommit of the merge: %v %v", c, err)
	}
	repos, err := f.srv.ListRepositories(ctx, &sourcev1.ListRepositoriesRequest{})
	if err != nil || len(repos.GetRepositories()) != 1 || repos.GetRepositories()[0].GetDefaultBranch() != "refs/heads/main" {
		t.Errorf("ListRepositories: %v %v", repos, err)
	}
}

// /raw serves the bytes git has, with Range, ETag and the immutable headers, and never
// a type a browser runs; REST answers of the immutable rpcs carry the same headers.
func TestRawAndCacheHeaders(t *testing.T) {
	t.Parallel()
	f := serve(t, fixture(t))
	head := gittest.Git(t, f.w, "rev-parse", "main")
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()

	for _, line := range gittest.LsTree(t, f.w, head) {
		mode, rest, _ := strings.Cut(line, " ")
		oid, p, _ := strings.Cut(rest, " ")
		if mode == "160000" {
			continue
		}
		var file sourcev1.GetFileResponse
		f.rest(t, "/v1/source/file", url.Values{"commit": {head}, "path": {p}}, &file)
		if want := RawURL(repo, oid, p); file.GetRawUrl() != want {
			t.Fatalf("GetFile %s raw_url %q, want %q", p, file.GetRawUrl(), want)
		}
		resp, body := f.get(t, file.GetRawUrl())
		if want := catBlob(t, f.w, oid); resp.StatusCode != http.StatusOK || !bytes.Equal(body, want) {
			t.Fatalf("/raw of %s: %d, %d bytes, want %d bytes", p, resp.StatusCode, len(body), len(want))
		}
		h := resp.Header
		if h.Get("Cache-Control") != immutable || h.Get("ETag") != `"`+oid+`"` || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("/raw of %s headers: %v", p, h)
		}
		ct := h.Get("Content-Type")
		switch path.Ext(p) {
		case ".html", ".svg", ".js":
			if ct != "text/plain; charset=utf-8" {
				t.Errorf("/raw of %s is %s, want text/plain", p, ct)
			}
		case ".bin":
			if ct != "application/octet-stream" {
				t.Errorf("/raw of %s is %s", p, ct)
			}
		}
	}

	oid := gittest.Git(t, f.w, "rev-parse", head+":src/main.go")
	raw := RawURL(repo, oid, "src/main.go")
	data := catBlob(t, f.w, oid)
	if resp, body := f.get(t, raw, "Range", "bytes=2-6"); resp.StatusCode != http.StatusPartialContent || !bytes.Equal(body, data[2:7]) ||
		resp.Header.Get("Content-Range") != fmt.Sprintf("bytes 2-6/%d", len(data)) {
		t.Errorf("Range: %d %q %q", resp.StatusCode, body, resp.Header.Get("Content-Range"))
	}
	if resp, body := f.get(t, raw, "If-None-Match", `"`+oid+`"`); resp.StatusCode != http.StatusNotModified || len(body) != 0 {
		t.Errorf("If-None-Match: %d", resp.StatusCode)
	}
	post, err := fixtureClient.Post(f.url+raw, "text/plain", nil) //nolint:noctx // a test request
	if err != nil {
		t.Fatal(err)
	}
	_ = post.Body.Close()
	if post.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /raw: %d", post.StatusCode)
	}
	for _, p := range []string{
		RawURL(repo, strings.Repeat("0", 40), ""),                       // not in the repository
		RawURL(repo, gittest.Git(t, f.w, "rev-parse", head+":src"), ""), // a tree
		RawURL("nope", oid, ""),                                         // no such repository
		"/raw/v1/" + url.PathEscape(repo) + "/blob/" + oid[:10],         // not a full id
	} {
		if resp, _ := f.get(t, p); resp.StatusCode/100 != 4 || resp.Header.Get("Cache-Control") == immutable {
			t.Errorf("GET %s: %d %q", p, resp.StatusCode, resp.Header.Get("Cache-Control"))
		}
	}

	q := url.Values{"commit": {head}, "path": {"src"}}
	var tree sourcev1.GetTreeResponse
	resp := f.rest(t, "/v1/source/tree", q, &tree)
	etag := resp.Header.Get("ETag")
	if resp.Header.Get("Cache-Control") != immutable || etag == "" {
		t.Errorf("GetTree headers: %v", resp.Header)
	}
	if resp, _ := f.get(t, "/v1/source/tree?"+q.Encode(), "If-None-Match", etag); resp.StatusCode != http.StatusNotModified {
		t.Errorf("GetTree If-None-Match: %d", resp.StatusCode)
	}
	for _, route := range []string{"/v1/source/file?path=web/index.html&commit=" + head, "/v1/source/history?path=src&commit=" + head, "/v1/source/commit?commit=" + head} {
		if resp, _ := f.get(t, route); resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != immutable {
			t.Errorf("GET %s: %d %v", route, resp.StatusCode, resp.Header)
		}
	}
	var res sourcev1.ResolveResponse
	if resp := f.rest(t, "/v1/source/resolve", url.Values{"rev": {"main"}}, &res); resp.Header.Get("Cache-Control") == immutable || resp.Header.Get("ETag") != "" {
		t.Errorf("Resolve is cached: %v", resp.Header)
	}
	// A branch or a short id moves with the next crawl: answered, never cached.
	for _, rev := range []string{"main", head[:7]} {
		if resp, _ := f.get(t, "/v1/source/tree?commit="+rev); resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") == immutable || resp.Header.Get("ETag") != "" {
			t.Errorf("GetTree of %s: %d %v", rev, resp.StatusCode, resp.Header)
		}
	}
}

// watchStream is a WatchSnapshots stream that hands each message to a channel.
type watchStream struct {
	grpc.ServerStream
	ctx context.Context
	out chan *sourcev1.WatchSnapshotsResponse
}

func (w *watchStream) Context() context.Context { return w.ctx }
func (w *watchStream) Send(m *sourcev1.WatchSnapshotsResponse) error {
	w.out <- m
	return nil
}
func (w *watchStream) SetHeader(metadata.MD) error  { return nil }
func (w *watchStream) SendHeader(metadata.MD) error { return nil }
func (w *watchStream) SetTrailer(metadata.MD)       {}

// A crawl while the server runs: the next Resolve shows the new snapshot, the watch sends
// it, and no call in flight fails.
func TestEngineSwap(t *testing.T) {
	f := serve(t, fixture(t))
	old := gittest.Git(t, f.w, "rev-parse", "main")
	first, err := f.srv.Resolve(t.Context(), &sourcev1.ResolveRequest{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	watch := &watchStream{ctx: ctx, out: make(chan *sourcev1.WatchSnapshotsResponse, 8)}
	go func() { _ = f.srv.WatchSnapshots(&sourcev1.WatchSnapshotsRequest{}, watch) }()
	seq := (<-watch.out).GetManifestSeq()

	repo := first.GetRepo()
	oid := gittest.Git(t, f.w, "rev-parse", old+":README.md")
	routes := []string{
		"/v1/source/tree?commit=" + old + "&path=src",
		"/v1/source/history?commit=" + old + "&path=src&limit=5",
		"/v1/source/resolve?rev=main",
		"/v1/source/file?commit=" + old + "&path=src/main.go",
		RawURL(repo, oid, "README.md"),
	}
	var calls, failed atomic.Int64
	var errs sync.Map
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for n := i; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				req, _ := http.NewRequestWithContext(ctx, http.MethodGet, f.url+routes[n%len(routes)], nil)
				resp, err := fixtureClient.Do(req)
				calls.Add(1)
				if err != nil {
					failed.Add(1)
					errs.Store(err.Error(), true)
					continue
				}
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					failed.Add(1)
					errs.Store(fmt.Sprintf("%d %s", resp.StatusCode, body), true)
				}
			}
		})
	}

	for i := range 5 {
		gittest.Commit(t, f.w, "new.txt", fmt.Sprintf("new %d\n", i), fmt.Sprintf("new %d", i))
	}
	head := gittest.Git(t, f.w, "rev-parse", "main")
	crawlInto(t, f.s, f.w, true)
	deadline := time.Now().Add(15 * time.Second)
	for {
		r, err := f.srv.Resolve(t.Context(), &sourcev1.ResolveRequest{})
		if err == nil && r.GetCommit() == head {
			if r.GetSnapshot() == first.GetSnapshot() {
				t.Errorf("Resolve shows the new commit with the old snapshot %s", r.GetSnapshot())
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Resolve still shows %v %v after the crawl", r, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case m := <-watch.out:
		if m.GetManifestSeq() <= seq {
			t.Errorf("the watch sent manifest %d after %d", m.GetManifestSeq(), seq)
		}
	case <-time.After(5 * time.Second):
		t.Error("the watch sent nothing after the crawl")
	}
	time.Sleep(300 * time.Millisecond)
	close(stop)
	wg.Wait()
	errs.Range(func(k, _ any) bool { t.Errorf("a call failed: %s", k); return true })
	if failed.Load() != 0 || calls.Load() < 50 {
		t.Errorf("%d of %d calls failed", failed.Load(), calls.Load())
	}
	t.Logf("%d calls during the swap", calls.Load())

	// The engine of the new state is locked down too.
	st, release, err := f.srv.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, q := range []string{"SELECT * FROM read_text('/etc/hosts')", "SET enable_external_access = true"} {
		if _, err := st.engine.SQL(t.Context(), q); err == nil {
			t.Errorf("%s: no error on the locked down engine", q)
		}
	}
}

// A state held by warm outlives a newer manifest until warm lets it go, and warm stops
// once a newer manifest replaced its state: before, a scheduled sync that published a
// manifest during warm closed the engine under the stats read ("sql: database is closed").
func TestWarmHoldsState(t *testing.T) {
	f := serve(t, fixture(t))
	st, release, err := f.srv.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release()
	if !f.srv.hold(st) {
		t.Fatal("hold refused the current state")
	}
	gittest.Commit(t, f.w, "new.txt", "new\n", "new")
	crawlInto(t, f.s, f.w, true)
	if err := f.srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.srv.peek() == st {
		t.Fatal("the crawl made no new manifest")
	}
	time.Sleep(200 * time.Millisecond) // time for swap to retire a state nobody holds
	if _, err := st.engine.SQL(t.Context(), "SELECT 1"); err != nil {
		t.Errorf("the held state's engine after the swap: %v", err)
	}
	if f.srv.hold(st) {
		t.Error("hold took a state a newer manifest replaced")
	}
	st.users.Done()
	f.srv.warm(st) // must return at once, without reading the retired state
}

// Without a lake the calls answer Unavailable, and the server picks the lake up once a
// crawl makes it.
func TestNoLake(t *testing.T) {
	t.Parallel()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	srv, err := New(s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	defer func() { _ = srv.Close() }()
	select {
	case <-srv.Warmed(): // no lake: nothing to warm, so `ahto serve` does not wait
	default:
		t.Fatal("Warmed is open although Start found no lake")
	}
	if _, err := srv.Resolve(t.Context(), &sourcev1.ResolveRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("Resolve without a lake: %v", err)
	}
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.txt", "a\n", "a")
	gittest.Git(t, w, "tag", "v1")
	crawlInto(t, s, w, true)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err = srv.Resolve(t.Context(), &sourcev1.ResolveRequest{}); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Resolve after the crawl: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// The state without a lake has no caches to hand on: a call that keeps its answer needs the new state's own.
	for range 2 {
		l, err := srv.ListHistory(t.Context(), &sourcev1.ListHistoryRequest{})
		if err != nil || len(l.GetCommits()) != 1 {
			t.Fatalf("ListHistory after the crawl: %d commits, %v", len(l.GetCommits()), err)
		}
	}
	if st := srv.peek(); st.cache == nil || st.arrows == nil {
		t.Error("the first state with a lake has no caches")
	}
	if _, err := os.Stat(s.Dir); err != nil {
		t.Fatal(err)
	}
}

func TestContentTypeETagLRU(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		path string
		data string
		want string
	}{
		{"a.png", "\x89PNG\r\n\x1a\n", "image/png"},
		{"a.html", "<html><script></script>", "text/plain; charset=utf-8"},
		{"a.svg", "<svg/>", "text/plain; charset=utf-8"},
		{"", "<!DOCTYPE html><p>", "text/plain; charset=utf-8"},
		{"a.go", "package a\n", "text/plain; charset=utf-8"},
		{"a", "\x00\xff\xfe", "application/octet-stream"},
		{"a.pdf", "%PDF-1.7", "application/pdf"},
		{"a.mp4", "\x00\x00", "video/mp4"},
	} {
		if got := contentType(c.path, []byte(c.data)); got != c.want {
			t.Errorf("contentType(%q, %q) = %q, want %q", c.path, c.data, got, c.want)
		}
	}
	for header, want := range map[string]bool{`"x"`: true, `W/"x"`: true, `"y", "x"`: true, "*": true, `"y"`: false, "": false} {
		if matchETag(header, `"x"`) != want {
			t.Errorf("matchETag(%q) != %v", header, want)
		}
	}
	c := newLRU(2, 0)
	c.add("a", 1)
	c.add("b", 2)
	c.get("a")
	c.add("c", 3)
	if _, ok := c.get("b"); ok {
		t.Error("the LRU kept the least recently used entry")
	}
	if v, ok := c.get("a"); !ok || v != 1 {
		t.Error("the LRU dropped a recent entry")
	}
	made := 0
	mk := func() any { made++; return made }
	first, again := c.getOrAdd("d", mk), c.getOrAdd("d", mk)
	if first != 1 || again != 1 || made != 1 {
		t.Errorf("getOrAdd made %d values, want 1", made)
	}
	c.del("d")
	if _, ok := c.get("d"); ok {
		t.Error("del kept the entry")
	}
}

// TestFeedsOf: a security analysis is kept across manifests by commit and feeds, so the
// feeds key moves with the advisory, KEV and EPSS files and with nothing else.
func TestFeedsOf(t *testing.T) {
	t.Parallel()
	m := lake.Manifest{Tables: map[string][]lake.File{
		"advisories": {{Path: "a1"}}, "kev": {{Path: "k1"}}, "epss": {{Path: "e1"}}, "commits": {{Path: "c1"}},
	}}
	base := feedsOf(m)
	m.Tables["commits"] = append(m.Tables["commits"], lake.File{Path: "c2"})
	if feedsOf(m) != base {
		t.Error("a new commits file changed the feeds key")
	}
	for _, table := range []string{"advisory_versions", "kev", "epss"} {
		m.Tables[table] = append(m.Tables[table], lake.File{Path: table + "-new"})
		if next := feedsOf(m); next == base {
			t.Errorf("a new %s file kept the feeds key", table)
		} else {
			base = next
		}
	}
}

// TestWarmedAfterWarmUp: under Start, Warmed closes once the heads of the first manifest
// are loaded.
func TestWarmedAfterWarmUp(t *testing.T) {
	t.Parallel()
	f := serve(t, fixture(t))
	select {
	case <-f.srv.Warmed():
	case <-time.After(30 * time.Second):
		t.Fatal("Warmed did not close after the heads loaded")
	}
	st := f.srv.peek()
	if st == nil || st.engine == nil || len(st.live) == 0 {
		t.Fatal("no warmed state")
	}
	_ = f.srv.Close()
	<-f.srv.Warmed() // Close after the close: no double close
}

// coldServer is a gateway over the crawled lake of w that never Starts: it loads the state
// on refresh and runs no warm-up, so s.kept holds only what a test reads.
func coldServer(t *testing.T, w string) *fixtureServer {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, true)
	srv, err := New(s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	return &fixtureServer{w: w, s: s, srv: srv}
}

// onlyRepo is the one repository of the current state of f.
func (f *fixtureServer) onlyRepo(t *testing.T) (*state, *query.Repo) {
	t.Helper()
	st := f.srv.peek()
	if st == nil || len(st.reposOf()) != 1 {
		t.Fatalf("state %v: want one repository", st)
	}
	return st, st.reposOf()[0]
}

// TestKeptReadAcrossStates: an answer of keptRead is read from s.kept by a call in a state
// whose own cache is cold, and under one key for HEAD, the default and the commit's id (#1368).
func TestKeptReadAcrossStates(t *testing.T) {
	f := coldServer(t, fixture(t))
	ctx := t.Context()
	st, r := f.onlyRepo(t)
	head, err := r.Head(ctx, "commit")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	ask := func(commit string) {
		t.Helper()
		_, err := keptRead(ctx, f.srv, st, r, "KeptTest", &sourcev1.GetFileSummaryRequest{Commit: commit, Top: 10}, true,
			func() (*sourcev1.GetFileSummaryResponse, error) {
				calls++
				return &sourcev1.GetFileSummaryResponse{Files: 7}, nil
			})
		if err != nil {
			t.Fatal(err)
		}
	}
	ask("")
	if err := f.srv.refresh(ctx); err != nil { // a manifest that left the snapshot as it was
		t.Fatal(err)
	}
	st, r = f.onlyRepo(t)
	ask("HEAD")
	ask(string(head))
	if calls != 1 {
		t.Errorf("fn ran %d times, want 1", calls)
	}
}

// TestKeptOnlyArgumentFree: only the call with no argument but the repository is kept across
// manifests; a limit or a page size is cut from it, a path or a different top is answered in the state's cache
// alone, so a client that pages cannot push the scans out of s.kept (#1368).
func TestKeptOnlyArgumentFree(t *testing.T) {
	f := coldServer(t, fixture(t))
	ctx := t.Context()
	_, r := f.onlyRepo(t)
	id := r.Row.RepoID
	kept := func() int { return f.srv.kept.c.Stats().Entries }
	call := func(name string, fn func() error) {
		t.Helper()
		before := kept()
		if err := fn(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := kept() - before; got != 0 {
			t.Errorf("%s added %d kept answers, want 0", name, got)
		}
	}
	// A limit or an active_since over the whole history of the head reads the argument-free
	// answer (a page's totals cost no walk), so that one is kept first and the calls add nothing.
	if _, err := f.srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id}); err != nil {
		t.Fatal(err)
	}
	call("ListAuthors active_since", func() error {
		_, err := f.srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id, Limit: 2, ActiveSince: timestamppb.Now()})
		return err
	})
	call("ListAuthors limit", func() error {
		_, err := f.srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id, Limit: 1})
		return err
	})
	call("ListAuthors path", func() error {
		_, err := f.srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id, Path: "src"})
		return err
	})
	// The first page of the head's history is cut from the kept one, as the authors are.
	if _, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Repo: id}); err != nil {
		t.Fatal(err)
	}
	call("ListHistory page size", func() error {
		_, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Repo: id, PageSize: 3})
		return err
	})
	call("ListHistory page token", func() error {
		first, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Repo: id, PageSize: 3})
		if err != nil {
			return err
		}
		_, err = f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Repo: id, PageSize: 3, PageToken: first.GetNextPageToken()})
		return err
	})
	call("GetFileSummary top 5", func() error {
		_, err := f.srv.GetFileSummary(ctx, &sourcev1.GetFileSummaryRequest{Repo: id, Top: 5})
		return err
	})
	before := kept()
	for name, fn := range map[string]func() error{
		"GetFileSummary": func() error {
			_, err := f.srv.GetFileSummary(ctx, &sourcev1.GetFileSummaryRequest{Repo: id, Top: defaultTop})
			return err
		},
	} {
		if err := fn(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if got := kept() - before; got != 1 {
		t.Errorf("the argument-free calls added %d kept answers, want 1 (ListAuthors and ListHistory were kept above)", got)
	}
}

// TestListHistoryTokenScope: a page token carries the scope of the call that asked, also when
// the first page was kept by an earlier call that named the repository another way (#1368).
func TestListHistoryTokenScope(t *testing.T) {
	f := serve(t, fixture(t))
	ctx := t.Context()
	st, release, err := f.srv.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	id := st.reposOf()[0].Row.RepoID
	byID, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Repo: id, PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	byEmpty, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	if byID.GetNextPageToken() == "" || byID.GetNextPageToken() == byEmpty.GetNextPageToken() {
		t.Fatalf("tokens %q and %q: want two tokens of their own scopes", byID.GetNextPageToken(), byEmpty.GetNextPageToken())
	}
	for _, req := range []*sourcev1.ListHistoryRequest{{Repo: id, PageSize: 1, PageToken: byID.GetNextPageToken()}, {PageSize: 1, PageToken: byEmpty.GetNextPageToken()}} {
		if _, err := f.srv.ListHistory(ctx, req); err != nil {
			t.Errorf("the next page of %v: %v", req, err)
		}
	}
}

// TestReadStatsUsesKeptAnswers: reading the stats of a repository keeps the answers of
// ListAuthors, GetFileSummary and ListHistory, so one read of a snapshot serves the calls and
// the stats (#1368). A fresh server that never Starts, so no warm-up runs beside the test.
func TestReadStatsUsesKeptAnswers(t *testing.T) {
	f := coldServer(t, fixture(t))
	ctx := t.Context()
	st, r := f.onlyRepo(t)
	got, err := f.srv.readStats(ctx, st, r, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	id := r.Row.RepoID
	fail := func() (*sourcev1.GetFileSummaryResponse, error) { t.Fatal("the lake was read again"); return nil, nil }
	fs, err := keptRead(ctx, f.srv, st, r, "GetFileSummary", &sourcev1.GetFileSummaryRequest{Repo: id, Top: defaultTop}, true, fail)
	if err != nil {
		t.Fatal(err)
	}
	if fs.GetFiles() != got.files || fs.GetBytes() != got.bytes || got.files == 0 {
		t.Errorf("kept file summary %d files, %d bytes; stats %d, %d", fs.GetFiles(), fs.GetBytes(), got.files, got.bytes)
	}
	if _, err := keptRead(ctx, f.srv, st, r, "ListAuthors", &sourcev1.ListAuthorsRequest{Repo: id}, true,
		func() (*sourcev1.ListAuthorsResponse, error) { t.Fatal("the lake was read again"); return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := keptRead(ctx, f.srv, st, r, "ListHistory", &sourcev1.ListHistoryRequest{Repo: id}, true,
		func() (*sourcev1.ListHistoryResponse, error) { t.Fatal("the lake was read again"); return nil, nil }); err != nil {
		t.Fatal(err)
	}
}

// TestPageAnswersOutliveManifestsAndRestarts: the calls a repository's page opens with, asked as
// the web app asks them, read what the gateway keeps: after a new manifest about another
// repository, and after a restart from the files beside the lake. Public mode still hides names.
func TestPageAnswersOutliveManifestsAndRestarts(t *testing.T) {
	w := nameRepo(t)
	gittest.Commit(t, w, "src/a.go", "package src\n", "a file")
	f := coldServer(t, w)
	ctx := t.Context()
	_, r := f.onlyRepo(t)
	id := r.Row.RepoID
	other := gittest.Init(t)
	gittest.Commit(t, other, "a.go", "package b\n", "start")
	gittest.Git(t, other, "tag", "v1")
	refresh := func() *state {
		t.Helper()
		gittest.Commit(t, other, "b.go", fmt.Sprintf("package b // %d\n", time.Now().UnixNano()), "the other one")
		crawlInto(t, f.s, other, true)
		if err := f.srv.refresh(ctx); err != nil {
			t.Fatal(err)
		}
		return f.srv.peek()
	}
	st := refresh()
	r = st.repos[id]
	f.srv.warming.Store(true) // a gateway, which may write beside the lake; nothing refreshes yet
	f.srv.repoStats(ctx, st, id)
	f.srv.warmPage(st, id)
	head, err := r.Resolve(ctx, "HEAD", "")
	if err != nil {
		t.Fatal(err)
	}
	c := string(head.Commit)
	page := func(srv *Server) (out []proto.Message) {
		t.Helper()
		add := func(m proto.Message, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, m)
		}
		add(srv.GetTree(ctx, &sourcev1.GetTreeRequest{Repo: id, Commit: c}))
		add(srv.GetFileSummary(ctx, &sourcev1.GetFileSummaryRequest{Repo: id, Commit: c}))
		add(srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Repo: id, Commit: c, PageSize: 2}))
		add(srv.GetActivity(ctx, &sourcev1.GetActivityRequest{Repo: id, Commit: c, Bucket: "month"}))
		add(srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id, Commit: c, Limit: 2, ActiveSince: timestamppb.New(time.Unix(0, 0))}))
		return out
	}
	same := func(name string, got, want []proto.Message) {
		t.Helper()
		for i := range want {
			if !proto.Equal(got[i], want[i]) {
				t.Errorf("%s, call %d: %v, want %v", name, i, got[i], want[i])
			}
		}
	}
	before := f.srv.kept.c.Stats().Entries
	want := page(f.srv)
	if n := f.srv.kept.c.Stats().Entries - before; n != 0 {
		t.Errorf("the page read %d answers the warm-up had not kept", n)
	}

	// The other repository has a new commit: this one's answers stay in the cache.
	f.srv.warming.Store(false)
	now := refresh()
	if now == st {
		t.Fatal("no new manifest")
	}
	hits := now.cache.c.Stats().Hits
	same("after another repository's snapshot", page(f.srv), want)
	if n := now.cache.c.Stats().Hits - hits; n != uint64(len(want)) {
		t.Errorf("%d of %d answers came from the cache", n, len(want))
	}

	// A restart: a new server on the same lake has nothing in memory. Its first reads are the files.
	srv, err := New(f.s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if err := srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	nst := srv.peek()
	nr := nst.repos[id]
	fail := func(name string) error { return errors.New(name + " was read from the lake") }
	if _, err := keptRead(ctx, srv, nst, nr, "GetTree", &sourcev1.GetTreeRequest{Repo: id}, true, func() (*sourcev1.GetTreeResponse, error) { return nil, fail("GetTree") }); err != nil {
		t.Error(err)
	}
	if _, err := keptRead(ctx, srv, nst, nr, "GetFileSummary", &sourcev1.GetFileSummaryRequest{Repo: id, Top: defaultTop}, true, func() (*sourcev1.GetFileSummaryResponse, error) { return nil, fail("GetFileSummary") }); err != nil {
		t.Error(err)
	}
	if _, err := keptRead(ctx, srv, nst, nr, "ListHistory", &sourcev1.ListHistoryRequest{Repo: id}, true, func() (*sourcev1.ListHistoryResponse, error) { return nil, fail("ListHistory") }); err != nil {
		t.Error(err)
	}
	if _, err := keptRead(ctx, srv, nst, nr, "ListAuthors", &sourcev1.ListAuthorsRequest{Repo: id}, true, func() (*sourcev1.ListAuthorsResponse, error) { return nil, fail("ListAuthors") }); err != nil {
		t.Error(err)
	}
	if b, ok := nr.KeptAnswer("stats", c); !ok || len(b) == 0 {
		t.Error("the stats of the files were not kept")
	}
	same("after a restart", page(srv), want)

	srv.SetPublic(true)
	for _, m := range page(srv) {
		if b, _ := protojson.Marshal(m); strings.Contains(string(b), "@example") {
			t.Errorf("public mode answered an address: %s", b)
		}
	}
}

// TestCommitWithoutHead: a call that names a commit needs no head. The default branch was not crawled,
// and two crawled tags leave open which is the head.
func TestCommitWithoutHead(t *testing.T) {
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.go", "package a\n", "one")
	c := strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD"))
	gittest.Git(t, w, "tag", "v1")
	gittest.Commit(t, w, "b.go", "package a\n", "two")
	gittest.Git(t, w, "tag", "v2")
	gittest.Git(t, w, "symbolic-ref", "HEAD", "refs/heads/unborn")
	f := coldServer(t, w)
	_, r := f.onlyRepo(t)
	id, ctx := r.Row.RepoID, t.Context()
	if _, err := commitArg(ctx, r, ""); err == nil {
		t.Fatal("the head resolves, so this test proves nothing")
	}
	_, tree := f.srv.GetTree(ctx, &sourcev1.GetTreeRequest{Repo: id, Commit: c})
	_, history := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Repo: id, Commit: c, PageSize: 5})
	_, activity := f.srv.GetActivity(ctx, &sourcev1.GetActivityRequest{Repo: id, Commit: c, Bucket: "month"})
	_, summary := f.srv.GetFileSummary(ctx, &sourcev1.GetFileSummaryRequest{Repo: id, Commit: c})
	_, authors := f.srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id, Commit: c, Limit: 3})
	if err := errors.Join(tree, history, activity, summary, authors); err != nil {
		t.Error(err)
	}
}

// keptAnswersHash is the hash of the kept answers about one fixed repository, for the number they are
// kept under (query.AnswersVersion).
const keptAnswersHash = "1 fe13c4059c480969"

// TestKeptAnswersVersion fails when a kept answer changes and query.AnswersVersion does not: a gateway
// that updates would go on with the old answer from its files until the repository's next commit.
func TestKeptAnswersVersion(t *testing.T) {
	w := gittest.Init(t)
	for _, c := range [][2]string{{"src/a.go", "package src\n\nfunc A() {}\n"}, {"src/a_test.go", "package src\n"}, {"docs/a.md", "# a\n"}, {"gen/a.pb.go", "// Code generated by protoc. DO NOT EDIT.\npackage gen\n"}, {"go.mod", "module a\n"}} {
		gittest.Commit(t, w, c[0], c[1], "add "+c[0])
	}
	gittest.Git(t, w, "tag", "v1")
	f := coldServer(t, w)
	_, r := f.onlyRepo(t)
	id, ctx := r.Row.RepoID, t.Context()
	h := sha256.New()
	add := func(m proto.Message, err error) {
		t.Helper()
		b, merr := proto.MarshalOptions{Deterministic: true}.Marshal(m)
		if err = errors.Join(err, merr); err != nil {
			t.Fatal(err)
		}
		h.Write(b)
	}
	add(f.srv.GetTree(ctx, &sourcev1.GetTreeRequest{Repo: id}))
	add(f.srv.GetFileSummary(ctx, &sourcev1.GetFileSummaryRequest{Repo: id}))
	history, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Repo: id})
	add(history, err)
	add(f.srv.GetActivity(ctx, &sourcev1.GetActivityRequest{Repo: id, Bucket: "month"}))
	add(f.srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id}))
	head, err := r.Resolve(ctx, "HEAD", "")
	if err != nil {
		t.Fatal(err)
	}
	stats, _, err := r.FileStats(ctx, head.Commit, "", 0)
	if err != nil || len(stats) != 5 {
		t.Fatalf("%d files, %v", len(stats), err)
	}
	b, err := json.Marshal(stats)
	if err != nil {
		t.Fatal(err)
	}
	h.Write(b)
	if got := fmt.Sprintf("%d %x", query.AnswersVersion, h.Sum(nil)[:8]); got != keptAnswersHash {
		t.Errorf("a kept answer changed: raise query.AnswersVersion if it did not, then set keptAnswersHash to its number and this hash: %q, was %q", got, keptAnswersHash)
	}
}

// nameRepo is a repository with two authors that have no name but an email address each,
// and a third with a name: public mode masks both addresses to one text.
func nameRepo(t *testing.T) string {
	t.Helper()
	w := gittest.Init(t)
	for i, a := range []string{"ann@example.com <ann@example.com>", "bob@example.org <bob@example.org>", "Cy Lee <cy@example.net>"} {
		gittest.Git(t, w, "commit", "-q", "--allow-empty", "-m", fmt.Sprintf("by %d", i), "--author="+a)
	}
	gittest.Git(t, w, "tag", "v1")
	return w
}

// TestReadStatsPublicMode: the stats of a repository are what main read from the lake, in
// public mode too: two authors whose names are addresses count as two people, since the kept
// answers are raw and public mode hides names only on the way out (#1368, review point 1).
// The answers of the calls follow public mode, also when it toggles on a state that holds
// them.
func TestReadStatsPublicMode(t *testing.T) {
	f := coldServer(t, nameRepo(t))
	ctx := t.Context()
	st, r := f.onlyRepo(t)
	id := r.Row.RepoID
	f.srv.SetPublic(true)
	pub, err := f.srv.readStats(ctx, st, r, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	f.srv.SetPublic(false)
	raw, err := f.srv.readStats(ctx, st, r, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if pub.people != 3 || raw.people != 3 || pub.changes != raw.changes || !slices.Equal(pub.top, raw.top) || !slices.Equal(pub.names, raw.names) {
		t.Errorf("public stats: %d people, top %v; plain: %d people, top %v; want 3 people and the same names", pub.people, pub.top, raw.people, raw.top)
	}
	names := func() (n []string) {
		t.Helper()
		out, err := f.srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range out.GetAuthors() {
			if a.GetEmail() != "" && f.srv.public.Load() {
				t.Errorf("public mode answered the email %q", a.GetEmail())
			}
			n = append(n, a.GetName())
		}
		slices.Sort(n)
		return n
	}
	author := func() string {
		t.Helper()
		out, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Repo: id, PageSize: 1})
		if err != nil {
			t.Fatal(err)
		}
		return out.GetCommits()[0].GetAuthor()
	}
	plain, plainAuthor := names(), author()
	f.srv.SetPublic(true)
	hid, hidAuthor := names(), author()
	f.srv.SetPublic(false)
	again, againAuthor := names(), author()
	if !slices.Contains(plain, "ann@example.com") || slices.Contains(hid, "ann@example.com") || strings.Contains(hidAuthor, "@example") || !strings.Contains(plainAuthor, "Cy Lee") {
		t.Errorf("plain %v %q; public %v %q", plain, plainAuthor, hid, hidAuthor)
	}
	if !slices.Equal(again, plain) || againAuthor != plainAuthor {
		t.Errorf("after public mode went off: %v %q, want %v %q", again, againAuthor, plain, plainAuthor)
	}
}

// TestKeptFollowsSnapshot: a kept answer is not served once the repository has a new commit
// (a new snapshot and head), and is when a manifest leaves both as they were (#1368).
func TestKeptFollowsSnapshot(t *testing.T) {
	w := nameRepo(t)
	f := coldServer(t, w)
	ctx := t.Context()
	_, r := f.onlyRepo(t)
	id := r.Row.RepoID
	ask := func() (authors, files int64, last string) {
		t.Helper()
		a, err := f.srv.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: id})
		if err != nil {
			t.Fatal(err)
		}
		fs, err := f.srv.GetFileSummary(ctx, &sourcev1.GetFileSummaryRequest{Repo: id})
		if err != nil {
			t.Fatal(err)
		}
		h, err := f.srv.ListHistory(ctx, &sourcev1.ListHistoryRequest{Repo: id})
		if err != nil {
			t.Fatal(err)
		}
		return a.GetTotal(), fs.GetFiles(), h.GetCommits()[0].GetSubject()
	}
	a0, f0, l0 := ask()
	if a0 != 3 || f0 != 0 || l0 != "by 2" {
		t.Fatalf("before: %d authors, %d files, last %q", a0, f0, l0)
	}
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if a, fl, l := ask(); a != a0 || fl != f0 || l != l0 {
		t.Errorf("after a manifest that changed nothing: %d, %d, %q", a, fl, l)
	}
	old := f.srv.peek()
	gittest.Git(t, w, "commit", "-q", "--allow-empty", "-m", "by 3", "--author=Di Ray <di@example.net>")
	gittest.Commit(t, w, "new.txt", "new\n", "a file")
	crawlInto(t, f.s, w, true)
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if f.srv.peek() == old {
		t.Fatal("the crawl made no new manifest")
	}
	_, r = f.onlyRepo(t)
	id = r.Row.RepoID
	if a, fl, l := ask(); a != 5 || fl != 1 || l != "a file" {
		t.Errorf("after a new commit: %d authors, %d files, last %q; want 5, 1, \"a file\"", a, fl, l)
	}
}

// TestColdRepositoryAnswersUnavailable: while the heads of the first manifest load (#1422),
// a call that names a repository whose head is not in answers Unavailable ("still reading"),
// the calls that need no repository head answer, Loading says how far the load is, and the
// repository answers once its head is in.
func TestColdRepositoryAnswersUnavailable(t *testing.T) {
	f := coldServer(t, fixture(t))
	ctx := t.Context()
	st, r := f.onlyRepo(t)
	f.srv.warming.Store(true)
	st.cold.Store(true)
	if got := f.srv.Loading(); !strings.Contains(got, "0 of 1") {
		t.Fatalf("Loading = %q, want the heads load at 0 of 1", got)
	}
	if _, err := f.srv.ListRepositories(ctx, &sourcev1.ListRepositoriesRequest{}); err != nil {
		t.Fatalf("a call that names no repository head must answer while loading: %v", err)
	}
	req := &sourcev1.GetFileRequest{Repo: r.Row.DisplayName, Path: "README.md"}
	_, err := f.srv.GetFile(ctx, req)
	if status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "ask again in a minute") {
		t.Fatalf("a repository still loading: err = %v, want Unavailable (ask again in a minute)", err)
	}
	st.loaded.Store(r.Row.RepoID, struct{}{})
	st.headsLoaded.Add(1)
	if _, err := f.srv.GetFile(ctx, req); err != nil {
		t.Fatalf("a repository whose head is in must answer: %v", err)
	}
	if got := f.srv.Loading(); !strings.Contains(got, "1 of 1") {
		t.Fatalf("Loading = %q, want 1 of 1", got)
	}
	st.cold.Store(false) // what warmHeads does as it ends
	f.srv.warmDone(st)
	if got := f.srv.Loading(); got != "" {
		t.Fatalf("Loading after the heads are in = %q, want empty", got)
	}
}

// TestColdReadsOfEveryRepository: while the heads load, a call that names no repository but
// reads every one does not read a cold repository (#1422, review of #1424): the board lists
// it without stats or totals, a search and the path and symbol lookups answer stillReading
// with a Retry hint and keep nothing, ListOutdated lists it as skipped and SyncVersions
// does not run; once the head is in each answers.
func TestColdReadsOfEveryRepository(t *testing.T) {
	f := coldServer(t, fixture(t))
	ctx := t.Context()
	st, r := f.onlyRepo(t)
	f.srv.warming.Store(true)
	st.cold.Store(true)
	kept := func() int { return f.srv.kept.c.Stats().Entries + st.cache.c.Stats().Entries }
	base := kept()
	wantWait := func(what string, err error) {
		t.Helper()
		if status.Code(err) != codes.Unavailable || !isStillReading(err) {
			t.Errorf("%s while cold: err = %v, want stillReading", what, err)
		}
	}

	out, err := f.srv.ListRepositories(ctx, &sourcev1.ListRepositoriesRequest{Stats: true, Totals: true})
	if err != nil || len(out.GetRepositories()) != 1 {
		t.Fatalf("board while cold: %v, %v", out, err)
	}
	if out.GetTotals() != nil || out.GetRepositories()[0].GetStats().GetHeadCommit() != "" || out.GetRepositories()[0].GetDefaultBranch() != "" {
		t.Errorf("board read a cold repository: totals %v, repo %v", out.GetTotals(), out.GetRepositories()[0])
	}
	if n := kept(); n != base {
		t.Errorf("the board kept %d entries read while cold", n-base)
	}

	_, err = f.srv.Search(ctx, &sourcev1.SearchRequest{Text: "main"})
	wantWait("search of every repository", err)
	_, err = f.srv.repoOf(ctx, "", "", "README.md")
	wantWait("path lookup", err)
	_, err = f.srv.repoOfSymbol(ctx, "", "Main")
	wantWait("symbol lookup", err)
	if n := kept(); n != base {
		t.Errorf("%d results computed while cold were kept", n-base)
	}

	plan, err := f.srv.Deps().ListOutdated(ctx, &depsv1.ListOutdatedRequest{})
	if err != nil || len(plan.GetRepos()) != 1 || len(plan.GetRepos()[0].GetSkipped()) != 1 {
		t.Errorf("ListOutdated while cold: %v, %v", plan, err)
	}
	_, err = f.srv.Deps().SyncVersions(ctx, &depsv1.SyncVersionsRequest{})
	wantWait("SyncVersions", err)

	st.loaded.Store(r.Row.RepoID, struct{}{})
	st.headsLoaded.Add(1)
	if _, err := f.srv.Search(ctx, &sourcev1.SearchRequest{Text: "main"}); err != nil {
		t.Errorf("search once the head is in: %v", err)
	}
	if out, err := f.srv.ListRepositories(ctx, &sourcev1.ListRepositoriesRequest{Stats: true, Totals: true}); err != nil || out.GetTotals() == nil {
		t.Errorf("board once the head is in: %v, %v", out, err)
	}
}

// TestReadyzFollowsServingState: Loading is on while the serving state is cold even after
// Warmed closed (a second manifest arrived during the first load), and its text starts with
// "loading:" for a probe.
func TestReadyzFollowsServingState(t *testing.T) {
	f := coldServer(t, fixture(t))
	st, _ := f.onlyRepo(t)
	f.srv.warming.Store(true)
	f.srv.warmDone(st) // the first state's warm-up ended: Warmed is closed
	if got := f.srv.Loading(); got != "" {
		t.Fatalf("Loading with a warm state = %q", got)
	}
	st.cold.Store(true) // the state now serving is cold again
	if got := f.srv.Loading(); !strings.HasPrefix(got, "loading:") {
		t.Fatalf("Loading with a cold serving state = %q, want a loading: reason", got)
	}
}

// TestReadyzFollowsRealSwap: a manifest that arrives while the first heads still load goes
// through the real swap, which marks the new state cold before it is published, so /readyz
// (Loading) says loading from the moment it serves, and clears once its warm-up ends.
func TestReadyzFollowsRealSwap(t *testing.T) {
	f := coldServer(t, fixture(t))
	ctx := t.Context()
	f.srv.warming.Store(true) // as Start sets it; Warmed stays open
	old := f.srv.peek()
	old.users.Add(1) // holds the old state's retire, so the new warm-up waits for it
	released := false
	release := func() {
		if !released {
			released = true
			old.users.Done()
		}
	}
	defer release()
	gittest.Commit(t, f.w, "swap.txt", "swap\n", "a file for the swap")
	crawlInto(t, f.s, f.w, true)
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st := f.srv.peek()
	if st == old {
		t.Fatal("the crawl made no new manifest")
	}
	if !st.cold.Load() {
		t.Fatal("the swap published a state that is not cold while Warmed is open")
	}
	if got := f.srv.Loading(); !strings.HasPrefix(got, "loading:") {
		t.Fatalf("Loading right after the swap = %q, want a loading: reason", got)
	}
	release()
	select {
	case <-f.srv.Warmed():
	case <-time.After(time.Minute):
		t.Fatal("the new state's warm-up never ended")
	}
	if st.cold.Load() || f.srv.Loading() != "" {
		t.Fatalf("after the warm-up: cold %v, Loading %q", st.cold.Load(), f.srv.Loading())
	}
}

// TestWarmedWaitsForServingState: a warm-up whose state a second manifest replaced during
// the first load ends without closing Warmed, so queryservice.Serve, serve --stdio and the
// bench do not take calls while the serving (cold) state still reads its heads (#1422);
// Warmed closes when the serving state's own warm-up ends.
func TestWarmedWaitsForServingState(t *testing.T) {
	f := coldServer(t, fixture(t))
	ctx := t.Context()
	f.srv.warming.Store(true)
	old := f.srv.peek()
	old.users.Add(1) // holds old's retire, so the new state's warm-up waits for it
	released := false
	release := func() {
		if !released {
			released = true
			old.users.Done()
		}
	}
	defer release()
	gittest.Commit(t, f.w, "mid.txt", "mid\n", "a file mid-load")
	crawlInto(t, f.s, f.w, true)
	if err := f.srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if f.srv.peek() == old {
		t.Fatal("the crawl made no new manifest")
	}
	// The replaced state's warm-up ends (its context is gone): it must not close Warmed.
	old.users.Add(1)
	f.srv.warmHeads(old)
	select {
	case <-f.srv.Warmed():
		t.Fatal("Warmed closed by a replaced warm-up while the serving state is cold")
	default:
	}
	if got := f.srv.Loading(); !strings.HasPrefix(got, "loading:") {
		t.Fatalf("Loading = %q, want a loading: reason", got)
	}
	release()
	select {
	case <-f.srv.Warmed():
	case <-time.After(time.Minute):
		t.Fatal("the serving state's warm-up never closed Warmed")
	}
	if f.srv.Loading() != "" {
		t.Fatalf("Loading after warm = %q", f.srv.Loading())
	}
}

// TestWarmedNotClosedUnderColdSwap: the warm-up of the serving state ends between swap's
// look at Warmed and the publish of the new state. Warmed may close (the serving state was
// warm), but then the new state must not be cold: a cold state published with Warmed already
// closed would open the gate while its heads load (#1424). The hook forces that window.
func TestWarmedNotClosedUnderColdSwap(t *testing.T) {
	f := coldServer(t, fixture(t))
	f.srv.warming.Store(true)
	old := f.srv.peek()
	old.users.Add(1)
	swapHook = func() {
		swapHook = nil
		f.srv.warmHeads(old) // the old state's warm-up ends here
	}
	t.Cleanup(func() { swapHook = nil })
	gittest.Commit(t, f.w, "race.txt", "race\n", "a file mid-swap")
	crawlInto(t, f.s, f.w, true)
	if err := f.srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if swapHook != nil {
		t.Fatal("the hook did not run: no swap")
	}
	cur := f.srv.peek()
	if cur == old {
		t.Fatal("the crawl made no new manifest")
	}
	select {
	case <-f.srv.Warmed():
		if cur.cold.Load() {
			t.Fatal("Warmed closed while the published state is cold")
		}
	default:
	}
}

// TestHeadLoadRestartsCounted: each manifest that replaces a state whose heads still load
// counts one restart (logged as "source: head load restarted by a new manifest").
func TestHeadLoadRestartsCounted(t *testing.T) {
	f := coldServer(t, fixture(t))
	f.srv.warming.Store(true)
	old := f.srv.peek()
	old.cold.Store(true)
	old.users.Add(1) // holds old's retire: the next warm-ups wait, so the states stay cold
	t.Cleanup(old.users.Done)
	for i := 1; i <= 2; i++ {
		gittest.Commit(t, f.w, fmt.Sprintf("r%d.txt", i), "x\n", "restart")
		crawlInto(t, f.s, f.w, true)
		if err := f.srv.refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := f.srv.restarts.Load(); got != int64(i) {
			t.Fatalf("restarts after manifest %d = %d", i, got)
		}
	}
}

// TestColdSQLOverHeads: client SQL that reads head_reach or commits_of answers stillReading
// while the heads load (the table holds rows for the repositories filled so far only); SQL
// over the crawled tables answers.
func TestColdSQLOverHeads(t *testing.T) {
	f := coldServer(t, fixture(t))
	ctx := t.Context()
	st, _ := f.onlyRepo(t)
	f.srv.warming.Store(true)
	st.cold.Store(true)
	for _, q := range []string{"SELECT count(*) FROM head_reach", "SELECT count(*) FROM commits_of(NULL, 'head')"} {
		if _, err := f.srv.RunQuery(ctx, &sourcev1.RunQueryRequest{Sql: q}); !isStillReading(err) {
			t.Errorf("%q while cold: err = %v, want stillReading", q, err)
		}
	}
	if _, err := f.srv.RunQuery(ctx, &sourcev1.RunQueryRequest{Sql: "SELECT count(*) FROM commits"}); err != nil {
		t.Errorf("SQL over the crawled tables while cold: %v", err)
	}
	st.cold.Store(false)
	if _, err := f.srv.RunQuery(ctx, &sourcev1.RunQueryRequest{Sql: "SELECT count(*) FROM commits_of(NULL, 'head')"}); err != nil {
		t.Errorf("head SQL once warm: %v", err)
	}
}

// TestRepoSummaryColdRowSaysLoading: repo_summary lists a repository whose head is loading
// with empty counts and "loading: ..." as last_subject, so it is not read as an empty one.
func TestRepoSummaryColdRowSaysLoading(t *testing.T) {
	f := coldServer(t, fixture(t))
	st, r := f.onlyRepo(t)
	f.srv.warming.Store(true)
	st.cold.Store(true)
	rows, err := callBuiltin(t, f.srv.Builtins(), "", "repo_summary", nil)
	if err != nil || len(rows) != 1 || !strings.HasPrefix(rows[0]["last_subject"], "loading:") || rows[0]["commits"] != "" {
		t.Fatalf("repo_summary while cold: %v, %v", rows, err)
	}
	st.loaded.Store(r.Row.RepoID, struct{}{})
	rows, err = callBuiltin(t, f.srv.Builtins(), "", "repo_summary", nil)
	if err != nil || len(rows) != 1 || strings.HasPrefix(rows[0]["last_subject"], "loading:") || rows[0]["commits"] == "" {
		t.Fatalf("repo_summary once its head is in: %v, %v", rows, err)
	}
}

// TestStartMarksReposLoaded: a Started server loads every head, clears the gate and reports
// nothing loading.
func TestStartMarksReposLoaded(t *testing.T) {
	t.Parallel()
	f := serve(t, fixture(t))
	<-f.srv.Warmed()
	st := f.srv.peek()
	if st.cold.Load() || f.srv.Loading() != "" {
		t.Fatalf("cold = %v, Loading = %q after the heads loaded", st.cold.Load(), f.srv.Loading())
	}
	if int(st.headsLoaded.Load()) != len(st.repos) {
		t.Fatalf("headsLoaded = %d, want %d", st.headsLoaded.Load(), len(st.repos))
	}
}

// syncBuf is a log sink the warm-up goroutines and the test share.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestHeadLoadStepsLogged: the head load logs one info line per repository and step
// (resolve_heads, chain, head_reach, rust) and one summary line, with names and times only
// (#1427).
func TestHeadLoadStepsLogged(t *testing.T) {
	t.Parallel()
	w := fixture(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, true)
	var buf syncBuf
	srv, err := New(s, "test", zerolog.New(&buf))
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	t.Cleanup(func() { _ = srv.Close() })
	select {
	case <-srv.Warmed():
	case <-time.After(30 * time.Second):
		t.Fatal("Warmed did not close")
	}
	out := buf.String()
	for _, step := range []string{"resolve_heads", "chain", "head_reach", "rust"} {
		if !strings.Contains(out, `"step":"`+step+`"`) {
			t.Errorf("no %q head load step line in:\n%s", step, out)
		}
	}
	for _, want := range []string{`"message":"source: head load step"`, `"message":"source: head load steps"`, `"repository":`, `"took":`} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, w) {
		t.Error("a head load line holds a path")
	}
	// The total covers every step (it runs from the start of the head load, not of the last
	// phase), and each line names a repository by its display name, never an id.
	idLike := regexp.MustCompile(`^[0-9a-f-]{16,}$`)
	var sum, total time.Duration
	names := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		switch rec["message"] {
		case "source: head load step":
			took, _ := rec["took"].(float64) // zerolog logs a Dur in ms
			// rust_lock_wait, rust_count and rust_derive are parts of the step rust.
			if step, _ := rec["step"].(string); !strings.HasPrefix(step, "rust_") {
				sum += time.Duration(took * float64(time.Millisecond))
			}
			if n, _ := rec["repository"].(string); n != "" {
				names[n] = true
			}
		case "source: head load steps":
			took, _ := rec["took"].(float64)
			total = time.Duration(took * float64(time.Millisecond))
		}
	}
	if total < sum {
		t.Errorf("summary took %v is below the sum of the steps %v", total, sum)
	}
	if len(names) == 0 {
		t.Fatal("no repository named in the step lines")
	}
	for n := range names {
		if idLike.MatchString(n) || strings.HasPrefix(n, "(unnamed") {
			t.Errorf("a step line names %q, not a display name", n)
		}
	}
}
