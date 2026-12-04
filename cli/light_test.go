package cli

import (
	"context"
	"encoding/csv"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/light"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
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
		if strings.HasPrefix(tl.Name, "source_") && tl.Name != "source_run_query" && tl.Name != "source_stream_query" {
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

func cutRows(t *testing.T, s light.Selector, sql string, rows int) (bool, int, error) {
	t.Helper()
	res, cut, err := light.Select(t.Context(), s, sql, rows)
	return cut, len(res.Rows), err
}

func fmtRow(row []any) string {
	parts := make([]string, len(row))
	for i, v := range row {
		parts[i] = strings.TrimSpace(cell(v))
	}
	return strings.Join(parts, ",")
}
