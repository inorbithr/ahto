package cli

import (
	"context"
	"encoding/csv"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/light"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/records"
	"github.com/inorbithr/ahto/src/source"
	"github.com/inorbithr/ahto/src/testmcp"
)

// The engine is what the light build's Client stands in for, and the names agree.
var (
	_ light.Selector      = (*query.Engine)(nil)
	_ light.ArrowSelector = (*query.Engine)(nil)
)

// ahto-light against a real query service on a real lake (atlas/prd/0011, item 4): the
// rows equal `ahto query sql`, a bad statement and a missing token are refused as the
// service refuses them, and RunQuery, StreamQuery, the Arrow route and the MCP tool
// answer over it.
func TestLightOverQueryService(t *testing.T) {
	if light.Name != source.Name {
		t.Fatalf("light.Name %q != source.Name %q", light.Name, source.Name)
	}
	ahto, lakeDir, _ := lakeCLI(t)
	const token = "s3cret"
	addr := startQueryService(t, lakeDir, token)
	cl, err := light.Dial(light.Options{Addr: addr, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()

	const q = "SELECT commit_oid, parent_count FROM commits ORDER BY commit_oid"
	want, err := csv.NewReader(strings.NewReader(ahto("query", "sql", "-o", "csv", q))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	res, truncated, err := light.Select(t.Context(), cl, q, 1000)
	if err != nil || truncated {
		t.Fatalf("select: %v truncated=%v", err, truncated)
	}
	if len(res.Rows) != len(want)-1 || len(res.Rows) == 0 {
		t.Fatalf("got %d rows, want %d", len(res.Rows), len(want)-1)
	}
	for i, row := range res.Rows {
		if got := fmtRow(row); got != strings.Join(want[i+1], ",") {
			t.Errorf("row %d: %s, want %s", i, got, strings.Join(want[i+1], ","))
		}
	}
	// The read stops at rows and says there was more.
	if cut, _, _ := cutRows(t, cl, q, 1); !cut {
		t.Error("a one-row read of many was not truncated")
	}
	if _, _, err := light.Select(t.Context(), cl, "DROP TABLE commits", 10); err == nil {
		t.Error("a DROP was accepted")
	}
	bad, _ := light.Dial(light.Options{Addr: addr})
	defer func() { _ = bad.Close() }()
	if _, _, err := light.Select(t.Context(), bad, "SELECT 1", 10); status.Code(err) != codes.Unauthenticated {
		t.Errorf("no token: %v, want Unauthenticated", err)
	}

	// SourceService over the client.
	svc := light.NewService(cl)
	rq, err := svc.RunQuery(t.Context(), &sourcev1.RunQueryRequest{Sql: q})
	if err != nil || len(rq.Rows) != len(res.Rows) || rq.Truncated {
		t.Fatalf("RunQuery: %v rows=%d", err, len(rq.GetRows()))
	}
	if _, err := svc.RunQuery(t.Context(), &sourcev1.RunQueryRequest{Sql: q, Limit: -1}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("RunQuery limit -1: %v", err)
	}
	if _, err := svc.RunQuery(t.Context(), &sourcev1.RunQueryRequest{Sql: "DELETE FROM commits"}); err == nil {
		t.Error("RunQuery accepted a DELETE")
	}

	// The gateway: MCP tool and the Arrow route.
	g, err := light.NewGateway(t.Context(), cl, "127.0.0.1:0", "test", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- protocol.ServeListener(ctx, g, lis) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Log("serve:", err)
		}
	}()
	base := "http://" + lis.Addr().String()

	sess := testmcp.Session(t, base+"/mcp", nil)
	out, err := sess.CallTool(t.Context(), &mcp.CallToolParams{Name: "source_run_query", Arguments: map[string]any{"sql": "SELECT count(*) AS n FROM commits"}})
	if err != nil || out.IsError {
		t.Fatalf("source_run_query: %v %+v", err, out)
	}
	if txt := out.Content[0].(*mcp.TextContent).Text; !strings.Contains(txt, `"n"`) {
		t.Errorf("source_run_query answered %s", txt)
	}
	tools, err := sess.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if strings.HasPrefix(tl.Name, "source_") && !slices.Contains(lightTools, tl.Name) {
			t.Errorf("the light gateway offers %s", tl.Name)
		}
	}

	resp, err := http.Get(base + "/arrow/v1/any/query?sql=" + "SELECT+1+AS+one") //nolint:noctx // test
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	rdr, err := ipc.NewReader(resp.Body)
	if err != nil {
		t.Fatalf("arrow route: %v (status %d)", err, resp.StatusCode)
	}
	defer rdr.Release()
	if !rdr.Next() || rdr.RecordBatch().NumRows() != 1 {
		t.Errorf("arrow route gave no row: %v", rdr.Err())
	}
}

// lightTools are the source_* tools the light gateway offers: the SQL ones, and one per
// rpc light.Typed names (#830), derived so there is one list.
var lightTools = lightToolNames()

func lightToolNames() []string {
	names := []string{"source_run_query", "source_stream_query"}
	for _, rpc := range light.Typed {
		var sb strings.Builder
		sb.WriteString("source_")
		for i, r := range rpc {
			if unicode.IsUpper(r) {
				if i > 0 {
					sb.WriteByte('_')
				}
				r = unicode.ToLower(r)
			}
			sb.WriteRune(r)
		}
		names = append(names, sb.String())
	}
	return names
}

// The typed calls of #830: the light gateway's tools answer what the full build's service
// answers, over one DoAction each, with the token checked and a bad request refused.
func TestLightTypedCalls(t *testing.T) {
	_, lakeDir, work := lakeCLI(t)
	const token = "s3cret"
	addr := startQueryService(t, lakeDir, token)
	cl, err := light.Dial(light.Options{Addr: addr, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	ctx := t.Context()

	svc := light.NewService(cl)
	repos, err := svc.ListRepositories(ctx, &sourcev1.ListRepositoriesRequest{})
	if err != nil || len(repos.GetRepositories()) != 1 {
		t.Fatalf("ListRepositories: %v %v", err, repos)
	}
	repo := repos.GetRepositories()[0].GetId()
	sch, err := svc.GetSchema(ctx, &sourcev1.GetSchemaRequest{Table: "commits"})
	if err != nil || len(sch.GetTables()) != 1 || sch.GetTables()[0].GetName() != "commits" {
		t.Fatalf("GetSchema: %v %v", err, sch)
	}
	if _, err := svc.GetSchema(ctx, &sourcev1.GetSchemaRequest{Table: "nope"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("GetSchema of a missing table: %v, want InvalidArgument", err)
	}
	refs, err := svc.ListRefs(ctx, &sourcev1.ListRefsRequest{Repo: repo})
	if err != nil || len(refs.GetRefs()) == 0 {
		t.Fatalf("ListRefs: %v %v", err, refs)
	}
	if _, err := svc.Resolve(ctx, &sourcev1.ResolveRequest{Repo: repo, Rev: "HEAD"}); err != nil {
		t.Errorf("Resolve: %v", err)
	}
	file := strings.Fields(gittest.Git(t, work, "ls-files"))[0]
	bl, err := svc.GetBlame(ctx, &sourcev1.GetBlameRequest{Repo: repo, Path: file})
	if err != nil || bl.GetTotalLines() == 0 || len(bl.GetHunks()) == 0 {
		t.Fatalf("GetBlame %s: %v %v", file, err, bl)
	}
	if _, err := svc.GetBlame(ctx, &sourcev1.GetBlameRequest{Repo: repo, Path: file, StartLine: 5, EndLine: 2}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("GetBlame of a bad range: %v, want InvalidArgument", err)
	}

	// No token, no call; an rpc outside the list is refused by the service.
	bad, _ := light.Dial(light.Options{Addr: addr})
	defer func() { _ = bad.Close() }()
	if _, err := light.NewService(bad).ListRepositories(ctx, &sourcev1.ListRepositoriesRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Errorf("typed call without a token: %v, want Unauthenticated", err)
	}
	if err := cl.Call(ctx, "AddRepository", &sourcev1.AddRepositoryRequest{Url: "x"}, &sourcev1.AddRepositoryResponse{}); status.Code(err) != codes.Unimplemented {
		t.Errorf("a write rpc as a typed call: %v, want Unimplemented", err)
	}

	// The MCP tools of the light gateway.
	g, err := light.NewGateway(ctx, cl, "127.0.0.1:0", "test", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- protocol.ServeListener(sctx, g, lis) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Log(err)
		}
	}()
	sess := testmcp.Session(t, "http://"+lis.Addr().String()+"/mcp", nil)
	for tool, args := range map[string]map[string]any{
		"source_list_repositories": {},
		"source_get_schema":        {"table": "commits"},
		"source_get_blame":         {"repo": repo, "path": file, "authors_only": true},
	} {
		out, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || out.IsError {
			t.Errorf("%s: %v %+v", tool, err, out)
		}
	}
}

// The read rpcs added to the typed calls (#830): each answers over one DoAction what the
// full build's service answers, and each refuses an unknown repository with the same
// status as a call in process, with no path in the message.
func TestLightTypedReadRpcs(t *testing.T) {
	_, lakeDir, _ := lakeCLI(t)
	const token = "s3cret"
	addr := startQueryService(t, lakeDir, token)
	cl, err := light.Dial(light.Options{Addr: addr, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	ctx := t.Context()
	svc := light.NewService(cl)

	repos, err := svc.ListRepositories(ctx, &sourcev1.ListRepositoriesRequest{})
	if err != nil || len(repos.GetRepositories()) != 1 {
		t.Fatalf("ListRepositories: %v %v", err, repos)
	}
	repo := repos.GetRepositories()[0].GetId()
	file := "sub/b.go" // historyFixture's Go file: GetSyntax parses only code

	type call struct {
		name string
		ok   func(repo string) error
		// check reads what the good call answered.
		check func() bool
	}
	var (
		tree   *sourcev1.GetTreeResponse
		fl     *sourcev1.GetFileResponse
		hist   *sourcev1.ListHistoryResponse
		cmt    *sourcev1.GetCommitResponse
		find   *sourcev1.FindFilesResponse
		stats  *sourcev1.ListFileStatsResponse
		auths  *sourcev1.ListAuthorsResponse
		search *sourcev1.SearchResponse
		syn    *sourcev1.GetSyntaxResponse
		rev    *sourcev1.GetReviewResponse
		act    *sourcev1.GetActivityResponse
		sum    *sourcev1.GetFileSummaryResponse
		keep   *sourcev1.GetUpkeepResponse
		syn    *sourcev1.GetSyntaxResponse
		rev    *sourcev1.GetReviewResponse
		act    *sourcev1.GetActivityResponse
		sum    *sourcev1.GetFileSummaryResponse
		keep   *sourcev1.GetUpkeepResponse
	)
	calls := []call{
		{"GetTree", func(r string) (err error) { tree, err = svc.GetTree(ctx, &sourcev1.GetTreeRequest{Repo: r}); return }, func() bool { return len(tree.GetEntries()) > 0 }},
		{"GetFile", func(r string) (err error) {
			fl, err = svc.GetFile(ctx, &sourcev1.GetFileRequest{Repo: r, Path: file})
			return
		}, func() bool { return fl.GetEntry().GetPath() == file }},
		{"GetSyntax", func(r string) (err error) {
			syn, err = svc.GetSyntax(ctx, &sourcev1.GetSyntaxRequest{Repo: r, Path: file})
			return
		}, func() bool {
			return syn.GetStatus() == "ok" && syn.GetPath() == file && syn.GetLanguage() != "" && len(syn.GetNodes()) > 0 && syn.GetNodes()[0].GetKind() == "File"
		}},
		{"ListHistory", func(r string) (err error) {
			hist, err = svc.ListHistory(ctx, &sourcev1.ListHistoryRequest{Repo: r})
			return
		}, func() bool { return len(hist.GetCommits()) > 0 }},
		{"GetCommit", func(r string) (err error) { cmt, err = svc.GetCommit(ctx, &sourcev1.GetCommitRequest{Repo: r}); return }, func() bool { return cmt.GetCommit() != "" }},
		{"GetReview", func(r string) (err error) { rev, err = svc.GetReview(ctx, &sourcev1.GetReviewRequest{Repo: r}); return },
			// A local fixture has no forge: the answer is a response with no review.
			func() bool { return rev != nil && rev.GetReview() == nil }},
		{"FindFiles", func(r string) (err error) {
			find, err = svc.FindFiles(ctx, &sourcev1.FindFilesRequest{Repo: r})
			return
		}, func() bool { return len(find.GetFiles()) > 0 }},
		{"GetActivity", func(r string) (err error) {
			act, err = svc.GetActivity(ctx, &sourcev1.GetActivityRequest{Repo: r})
			return
		}, func() bool { return len(act.GetBuckets()) > 0 && act.GetBuckets()[0].GetCommits() > 0 }},
		{"ListFileStats", func(r string) (err error) {
			stats, err = svc.ListFileStats(ctx, &sourcev1.ListFileStatsRequest{Repo: r})
			return
		}, func() bool { return len(stats.GetFiles()) > 0 }},
		{"GetFileSummary", func(r string) (err error) {
			sum, err = svc.GetFileSummary(ctx, &sourcev1.GetFileSummaryRequest{Repo: r, Path: file})
			return
		}, func() bool { return sum.GetFiles() == 1 && sum.GetLines() > 0 }},
		{"ListAuthors", func(r string) (err error) {
			auths, err = svc.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: r})
			return
		}, func() bool { return len(auths.GetAuthors()) > 0 }},
		{"GetUpkeep", func(r string) (err error) {
			keep, err = svc.GetUpkeep(ctx, &sourcev1.GetUpkeepRequest{Repo: r, Path: file})
			return
		}, func() bool { return keep.GetLastChange() != nil && keep.GetAuthors() > 0 }},
		{"Search", func(r string) (err error) {
			search, err = svc.Search(ctx, &sourcev1.SearchRequest{Repo: r, Text: "package"})
			return
		}, func() bool {
			return len(search.GetGroups()) > 0 && search.GetGroups()[0].GetTotal() > 0
		}},
	}
	for _, c := range calls {
		if err := c.ok(repo); err != nil {
			t.Errorf("%s: %v", c.name, err)
		} else if c.check != nil && !c.check() {
			t.Errorf("%s: empty answer", c.name)
		}
		err := c.ok("no-such-repo")
		if err == nil {
			t.Errorf("%s of an unknown repository answered", c.name)
			continue
		}
		if code := status.Code(err); code != codes.NotFound {
			t.Errorf("%s of an unknown repository: %v, want not_found", c.name, err)
		}
		if strings.Contains(err.Error(), lakeDir) {
			t.Errorf("%s: the error names the lake path: %v", c.name, err)
		}
	}
}

func cutRows(t *testing.T, s light.Selector, sql string, rows int) (bool, int, error) {
	t.Helper()
	res, cut, err := light.Select(t.Context(), s, sql, rows)
	return cut, len(res.Rows), err
}

func fmtRow(row []any) string {
	parts := make([]string, len(row))
	for i, v := range row {
		parts[i] = strings.TrimSpace(records.Cell(v))
	}
	return strings.Join(parts, ",")
}

// The command line of the light build: the same text as `ahto query sql` for NULL, times
// and bytes, a limit check before any call, the health check, the plain-token warning, and
// the variable names of the client equal the ones of the full build.
func TestLightCommandLine(t *testing.T) {
	ahto, lakeDir, _ := lakeCLI(t)
	const token = "s3cret"
	addr := startQueryService(t, lakeDir, token)
	t.Setenv(light.EnvToken, token)

	run := func(args ...string) (string, string, error) {
		var out, errw strings.Builder
		err := light.Run(t.Context(), append([]string{"ahto"}, args...), "test", &out, &errw)
		return out.String(), errw.String(), err
	}
	const q = "SELECT NULL AS n, TIMESTAMP '2026-01-02 03:04:05' AS t, 'ab'::BLOB AS b, 1 AS i"
	got, _, err := run("query", "sql", "--service", addr, q)
	if err != nil {
		t.Fatal(err)
	}
	if want := ahto("query", "sql", q); got != want {
		t.Errorf("light text:\n%s\nfull text:\n%s", got, want)
	}
	if !strings.Contains(got, "NULL") {
		t.Errorf("NULL is not printed as NULL:\n%s", got)
	}

	for _, n := range []string{"-1", "100001"} {
		if _, _, err := run("query", "sql", "--service", "127.0.0.1:1", "--limit", n, "SELECT 1"); err == nil || !strings.Contains(err.Error(), "row limit") {
			t.Errorf("--limit %s: %v, want the row limit error before any call", n, err)
		}
	}

	if out, _, err := run("health", "--service", addr); err != nil || !strings.Contains(out, "ok") {
		t.Errorf("health: %q %v", out, err)
	}
	if _, _, err := run("health", "--service", "127.0.0.1:1"); err == nil {
		t.Error("health of nothing passed")
	}

	var w strings.Builder
	light.WarnPlainToken(&w, "example.com:8815", token, false)
	if !strings.Contains(w.String(), "plain text") {
		t.Errorf("no warning for a remote plain token: %q", w.String())
	}
	for _, c := range []struct {
		addr, tok string
		tls       bool
	}{{"127.0.0.1:8815", token, false}, {"example.com:8815", token, true}, {"example.com:8815", "", false}} {
		w.Reset()
		light.WarnPlainToken(&w, c.addr, c.tok, c.tls)
		if w.Len() != 0 {
			t.Errorf("warned for %+v: %q", c, w.String())
		}
	}

	// The client reads the variables the server side of the full build reads.
	for name, v := range map[string]string{
		EnvPrefix + "QUERY_SERVICE_ADDR":       light.EnvAddr,
		EnvPrefix + "QUERY_SERVICE_TOKEN":      light.EnvToken,
		EnvPrefix + "QUERY_SERVICE_TOKEN_FILE": light.EnvTokenFile,
		EnvPrefix + "QUERY_SERVICE_CA":         light.EnvCA,
	} {
		if name != v {
			t.Errorf("light variable %q, want %q", v, name)
		}
	}
}

// A timestamp, a blob and a NULL come back from the light source_run_query as the full
// build answers them (jsonval.Value): the time in RFC 3339 UTC, the bytes in base64, null.
func TestLightRunQueryValues(t *testing.T) {
	_, lakeDir, _ := lakeCLI(t)
	addr := startQueryService(t, lakeDir, "")
	cl, err := light.Dial(light.Options{Addr: addr})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	rq, err := light.NewService(cl).RunQuery(t.Context(), &sourcev1.RunQueryRequest{
		Sql: "SELECT NULL AS n, TIMESTAMP '2026-01-02 03:04:05' AS t, 'ab'::BLOB AS b, 7 AS i"})
	if err != nil || len(rq.GetRows()) != 1 {
		t.Fatalf("RunQuery: %v", err)
	}
	vs := rq.GetRows()[0].GetValues()
	if vs[0].GetNullValue() != 0 || vs[0].GetKind() == nil {
		t.Errorf("NULL: %v", vs[0])
	}
	if got := vs[1].GetStringValue(); got != "2026-01-02T03:04:05Z" {
		t.Errorf("timestamp: %v", vs[1])
	}
	if got := vs[2].GetStringValue(); got != "YWI=" {
		t.Errorf("blob: %v", vs[2])
	}
	if vs[3].GetNumberValue() != 7 {
		t.Errorf("int: %v", vs[3])
	}
}
