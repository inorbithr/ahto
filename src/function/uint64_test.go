package function

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protojson"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/function/guest"
	"github.com/inorbithr/ahto/src/protocol"
)

// bigValues are the values of the uint64 test built-in: 2^63, 2^64-1, 2^53, 2^53+1 and a
// null. A uint64 above 2^63-1 used to travel as an int64 and came back negative.
var bigValues = []uint64{1 << 63, math.MaxUint64, 1 << 53, 1<<53 + 1, 0}

// bigs is a built-in that answers bigValues in one uint64 column n, the last row null,
// as a DuckDB UBIGINT reaches a built-in through Arrow.
func bigs() Builtin {
	return Builtin{
		Name: "bigs", Title: "Big numbers", Description: "uint64 values for tests", Category: CategoryQuality,
		Columns: []Col{{Name: "n", Type: Uint}}, NoRepository: true,
		Run: func(context.Context, BuiltinCall) (array.RecordReader, error) {
			schema := arrow.NewSchema([]arrow.Field{{Name: "n", Type: arrow.PrimitiveTypes.Uint64, Nullable: true}}, nil)
			b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
			defer b.Release()
			col := b.Field(0).(*array.Uint64Builder)
			col.AppendValues(bigValues, []bool{true, true, true, true, false})
			rec := b.NewRecordBatch()
			defer rec.Release()
			return array.NewRecordReader(schema, []arrow.RecordBatch{rec})
		},
	}
}

// serveGateway runs a gateway with s's service and surfaces on a loopback port, as
// "ahto serve" does (gRPC needs the real server), and returns its address.
func serveGateway(t *testing.T, s *Server) string {
	t.Helper()
	local, err := s.Local()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	g, err := protocol.New(ctx, protocol.Settings{}, protocol.Options{Version: "test", Environment: "development", Logger: zerolog.Nop(),
		Local: []protocol.Local{local}, Surfaces: s.Surfaces()})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	lis, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- protocol.ServeListener(ctx, g, lis) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
		g.Close()
	})
	return lis.Addr().String()
}

// restColumn is the values and nulls of the first column of a Batch in protojson: the
// value list it uses, each value as its JSON text.
func restColumn(t *testing.T, answer []byte) (typ string, values []string, nulls []bool) {
	t.Helper()
	var got struct {
		Rows struct {
			Columns []map[string]json.RawMessage `json:"columns"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(answer, &got); err != nil || len(got.Rows.Columns) != 1 {
		t.Fatalf("answer: %v: %s", err, answer)
	}
	c := got.Rows.Columns[0]
	_ = json.Unmarshal(c["type"], &typ)
	_ = json.Unmarshal(c["nulls"], &nulls)
	for _, list := range []string{"ints", "uints"} {
		var vs []json.RawMessage
		_ = json.Unmarshal(c[list], &vs)
		for _, v := range vs {
			values = append(values, string(v))
		}
	}
	return typ, values, nulls
}

// TestUint64Surfaces calls a built-in that answers uint64 values through REST, gRPC and
// MCP: each reads them back exactly. REST and gRPC answer a uint64 column with its values
// as proto3 JSON writes a uint64, decimal strings; MCP answers numbers up to 2^53 and
// decimal strings beyond.
func TestUint64Surfaces(t *testing.T) {
	s, err := NewServer(ServerOptions{Dir: t.TempDir(), Builtins: []Builtin{bigs()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	addr := serveGateway(t, s)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	wantType := "COLUMN_TYPE_UINT64"
	wantValues := []string{`"9223372036854775808"`, `"18446744073709551615"`, `"9007199254740992"`, `"9007199254740993"`, `"0"`}
	wantNulls := []bool{false, false, false, false, true}
	check := func(surface string, answer []byte) {
		t.Helper()
		typ, values, nulls := restColumn(t, answer)
		if typ != wantType || !slices.Equal(values, wantValues) || !slices.Equal(nulls, wantNulls) {
			t.Errorf("%s: %s %v %v, want %s %v %v", surface, typ, values, nulls, wantType, wantValues, wantNulls)
		}
	}

	// REST.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/v1/functions/bigs/call", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("REST: %d %s", res.StatusCode, body)
	}
	check("REST", body)

	// gRPC, read back as the same proto3 JSON.
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	out, err := functionv1.NewFunctionServiceClient(conn).Call(ctx, &functionv1.CallRequest{Name: "bigs"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := protojson.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	check("gRPC", b)

	// MCP: the rows as source_run_query answers them.
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: "http://" + addr + "/mcp", DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	tool, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "function_call", Arguments: map[string]any{"name": "bigs"}})
	if err != nil {
		t.Fatal(err)
	}
	text := tool.Content[0].(*mcp.TextContent).Text
	want := `"rows":[["9223372036854775808"],["18446744073709551615"],[9007199254740992],["9007199254740993"],[null]]`
	if tool.IsError || !strings.Contains(text, want) {
		t.Errorf("MCP: %s\nwant %s", text, want)
	}
	// A JSON reader keeps 2^53 a number and the rest exact strings.
	var rows struct {
		Rows [][]any `json:"rows"`
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.UseNumber()
	if err := dec.Decode(&rows); err != nil || len(rows.Rows) != len(bigValues) {
		t.Fatalf("MCP rows: %v: %s", err, text)
	}
	if n, ok := rows.Rows[2][0].(json.Number); !ok || n.String() != "9007199254740992" {
		t.Errorf("MCP 2^53: %#v, want a number", rows.Rows[2][0])
	}
}

// uintSQL answers every query with its values in one uint64 column u, as DuckDB answers a
// UBIGINT.
type uintSQL []uint64

func (s uintSQL) QueryArrow(context.Context, string, ...any) (array.RecordReader, error) {
	schema := arrow.NewSchema([]arrow.Field{{Name: "u", Type: arrow.PrimitiveTypes.Uint64}}, nil)
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	b.Field(0).(*array.Uint64Builder).AppendValues(s, nil) //nolint:forcetypeassert // the schema's builder
	rec := b.NewRecordBatch()
	defer rec.Release()
	return array.NewRecordReader(schema, []arrow.RecordBatch{rec})
}

// TestOldModuleUint64 runs a module built before the guest package read uint64 columns,
// the probe with its ahto_reads_uint64 export renamed. Such a module skips a uint64
// column's values, so it used to read a UBIGINT query column as empty. It now gets the
// column as int64 when every value fits, and its run fails naming the column when one
// does not, even though the module ignores the query's error.
func TestOldModuleUint64(t *testing.T) {
	ctx := context.Background()
	current := module(t, "./testdata/probe")
	old := bytes.ReplaceAll(current, []byte(readsUint64Export), []byte("ahto_reads_uint6x"))
	if bytes.Equal(old, current) {
		t.Fatal("the probe has no " + readsUint64Export + " export")
	}
	for _, tc := range []struct {
		name     string
		values   []uint64
		wantRow  string
		wantCode string
	}{
		{"fits in int64", []uint64{1, 2, math.MaxInt64 - 3}, "blob_oid=a n=" + strconv.FormatInt(math.MaxInt64, 10), ""},
		{"above 2^63-1", []uint64{1, 1 << 63}, "", CodeTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := NewMemoryCache()
			defer cache.Close()
			r, err := New(Options{Blobs: &blobs{m: map[string][]byte{"a": nil}}, Cache: cache, SQL: uintSQL(tc.values)})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = r.Close(ctx) }()
			m := manifest(t, probeManifest, nil)
			fn, err := r.Compile(ctx, m, old)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = fn.Close(ctx) }()
			if fn.readsUint64 {
				t.Fatal("the renamed export still counts as reading uint64")
			}
			resp, err := r.Run(ctx, fn, &functionv1.RunRequest{Input: input(t, "a"), Args: map[string]string{"mode": "sum", "sql": "select u"}})
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantCode == "" {
				if resp.GetError() != nil || rows(t, resp.GetOutput())[0] != tc.wantRow {
					t.Fatalf("got %v %q, want %q", resp.GetError(), rows(t, resp.GetOutput()), tc.wantRow)
				}
				return
			}
			if e := resp.GetError(); e.GetCode() != tc.wantCode || !strings.Contains(e.GetMessage(), "column u holds 9223372036854775808") {
				t.Fatalf("got error %v and rows %q, want %s naming column u", e, rows(t, resp.GetOutput()), tc.wantCode)
			}
		})
	}

	t.Run("compile", func(t *testing.T) {
		r, err := New(Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close(ctx) }()
		fn, err := r.Compile(ctx, manifest(t, probeManifest, nil), current)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = fn.Close(ctx) }()
		if !fn.readsUint64 {
			t.Error("a module from the current guest package does not count as reading uint64")
		}
		// A uint64 input or output column needs a module that reads it.
		withUint := func(m *Manifest) { m.Output.Columns[1].Type = guest.Uint64 }
		_, err = r.Compile(ctx, manifest(t, probeManifest, withUint), old)
		if err == nil || !strings.Contains(err.Error(), "column n is uint64") {
			t.Errorf("an old module with a uint64 column compiled: %v", err)
		}
	})
}
