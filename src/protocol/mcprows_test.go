package protocol

import (
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// dynamic is m as the gateway holds an answer: a dynamic message of the same type.
func dynamic(t *testing.T, m proto.Message) proto.Message {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	d := dynamicpb.NewMessage(m.ProtoReflect().Descriptor())
	if err := proto.Unmarshal(b, d); err != nil {
		t.Fatal(err)
	}
	return d
}

func mcpAnswer(t *testing.T, m proto.Message) string {
	t.Helper()
	raw, err := mcpJSON(dynamic(t, m))
	if err != nil {
		t.Fatal(err)
	}
	return string(prune(raw))
}

// An integer is a number up to 2^53 either way and a string beyond; a float that is not
// finite is a string.
func TestMCPRowsNumbers(t *testing.T) {
	const edge = int64(1) << 53
	got := mcpAnswer(t, &functionv1.CallResponse{Rows: &functionv1.Batch{Rows: 5, Columns: []*functionv1.Column{
		{Name: "n", Type: functionv1.ColumnType_COLUMN_TYPE_INT64, Ints: []int64{edge, edge + 1, -edge, -edge - 1, 42}},
		{Name: "f", Type: functionv1.ColumnType_COLUMN_TYPE_FLOAT64, Floats: []float64{0.5, 1e300, -2, 0, 3}},
		{Name: "u", Type: functionv1.ColumnType_COLUMN_TYPE_UINT64, Uints: []uint64{1 << 53, 1<<53 + 1, 1 << 63, 1<<64 - 1, 0}},
	}}})
	want := `{"columns":["n","f","u"],"rows":[[9007199254740992,0.5,9007199254740992],["9007199254740993",1e+300,"9007199254740993"],` +
		`[-9007199254740992,-2,"9223372036854775808"],["-9007199254740993",0,"18446744073709551615"],[42,3,0]]}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// A null is null in its place, as is a value a column lacks; text, booleans and blobs
// keep their JSON form, and the other fields of the answer keep theirs.
func TestMCPRowsNulls(t *testing.T) {
	got := mcpAnswer(t, &functionv1.CallResponse{
		Rows: &functionv1.Batch{Rows: 3, Columns: []*functionv1.Column{
			{Name: "path", Type: functionv1.ColumnType_COLUMN_TYPE_VARCHAR, Strings: []string{"a.go", "", "<b>"}, Nulls: []bool{false, true, false}},
			{Name: "ok", Type: functionv1.ColumnType_COLUMN_TYPE_BOOLEAN, Bools: []bool{true, false}},
			{Name: "data", Type: functionv1.ColumnType_COLUMN_TYPE_BLOB, Blobs: [][]byte{{1, 2}, nil, {}}, Nulls: []bool{false, false, true}},
		}},
		Logs: []string{"one line"},
	})
	want := `{"columns":["path","ok","data"],"rows":[["a.go",true,"AQI="],[null,false,""],["<b>"]],"logs":["one line"]}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// On MCP the run keeps its id and duration_ms, and its status only when it failed; REST keeps the whole
// run, as do function_get_run and function_list_runs on MCP.
func TestMCPRowsRun(t *testing.T) {
	run := &functionv1.FunctionRun{Id: "7", Function: "hot_files", Version: "builtin", Status: "ok", RowsIn: 0, RowsOut: 3, DurationMs: 12}
	ok := &functionv1.CallResponse{Rows: &functionv1.Batch{}, Run: run}
	if got := mcpAnswer(t, ok); got != `{"run":{"id":"7","duration_ms":12}}` {
		t.Errorf("ok: %s", got)
	}
	failed := proto.Clone(ok).(*functionv1.CallResponse)
	failed.Run.Status, failed.Run.Error = "failed", &functionv1.Error{Message: "boom"}
	failed.Error = &functionv1.Error{Message: "boom"}
	if got := mcpAnswer(t, failed); got != `{"error":{"message":"boom"},"run":{"id":"7","duration_ms":12,"status":"failed"}}` {
		t.Errorf("failed: %s", got)
	}
	// A test run has no id: an ok one leaves the run out.
	if got := mcpAnswer(t, &functionv1.TestResponse{Run: &functionv1.FunctionRun{Status: "ok", RowsOut: 1}}); got != `{}` {
		t.Errorf("test: %s", got)
	}
	for name, m := range map[string]proto.Message{"rest": ok, "get_run": &functionv1.GetRunResponse{Run: run}} {
		var raw []byte
		var err error
		if name == "rest" {
			raw, err = transcode.ToJSON(dynamic(t, m))
		} else {
			raw, err = mcpJSON(dynamic(t, m))
		}
		if err != nil || !strings.Contains(string(raw), `"function":"hot_files"`) || !strings.Contains(string(raw), `"duration_ms":"12"`) {
			t.Errorf("%s: %s %v", name, raw, err)
		}
	}
}

// fit cuts the rows by whole rows and says how many it left out; skip reads on.
func TestMCPRowsFit(t *testing.T) {
	const n = 200
	col := &functionv1.Column{Name: "path", Type: functionv1.ColumnType_COLUMN_TYPE_VARCHAR}
	ints := &functionv1.Column{Name: "changes", Type: functionv1.ColumnType_COLUMN_TYPE_INT64}
	for i := range n {
		col.Strings = append(col.Strings, "src/some/longer/path/file"+strings.Repeat("x", i%7)+".go")
		ints.Ints = append(ints.Ints, int64(i))
	}
	m := &functionv1.CallResponse{Rows: &functionv1.Batch{Rows: n, Columns: []*functionv1.Column{col, ints}}, Run: &functionv1.FunctionRun{Id: "1", Status: "ok"}}
	raw, err := mcpJSON(dynamic(t, m))
	if err != nil {
		t.Fatal(err)
	}
	raw = prune(raw)
	seen := 0
	for skip := 0; ; {
		var got struct {
			Columns   []string            `json:"columns"`
			Rows      [][]any             `json:"rows"`
			Run       struct{ ID string } `json:"run"`
			Truncated *Truncated          `json:"_truncated"`
		}
		part := fit(raw, 2048, skip)
		if err := json.Unmarshal(part, &got); err != nil {
			t.Fatalf("skip %d: %v %s", skip, err, part)
		}
		if len(part) > 2048 || len(got.Columns) != 2 || got.Run.ID != "1" || len(got.Rows) == 0 {
			t.Fatalf("skip %d: %d bytes %s", skip, len(part), part)
		}
		for _, row := range got.Rows {
			if len(row) != 2 || row[1] != float64(seen) {
				t.Fatalf("skip %d: row %v is not row %d", skip, row, seen)
			}
			seen++
		}
		tr := got.Truncated
		if tr == nil || tr.Field != "rows" || tr.Unit != "items" || tr.Total != n || tr.Skipped != skip || tr.Returned != len(got.Rows) {
			t.Fatalf("skip %d: _truncated %+v", skip, tr)
		}
		if tr.NextSkip == 0 {
			break
		}
		skip = tr.NextSkip
	}
	if seen != n {
		t.Errorf("read %d rows of %d", seen, n)
	}
}

// A column that is null in every row is not listed, and a row ends after its last value
// that is not null; a zero is a value, so a line 0 and a count 0 stay.
func TestMCPRowsLeaveOutNulls(t *testing.T) {
	got := mcpAnswer(t, &functionv1.CallResponse{Rows: &functionv1.Batch{Rows: 3, Columns: []*functionv1.Column{
		{Name: "section", Type: functionv1.ColumnType_COLUMN_TYPE_VARCHAR, Strings: []string{"a", "b", "c"}},
		{Name: "path", Type: functionv1.ColumnType_COLUMN_TYPE_VARCHAR, Strings: []string{"x.go", "", "y.go"}, Nulls: []bool{false, true, false}},
		{Name: "line", Type: functionv1.ColumnType_COLUMN_TYPE_INT64, Ints: []int64{0, 0, 7}, Nulls: []bool{false, true, false}},
		{Name: "matched", Type: functionv1.ColumnType_COLUMN_TYPE_VARCHAR, Strings: []string{"", "", ""}, Nulls: []bool{true, true, true}},
	}}})
	want := `{"columns":["section","path","line"],"rows":[["a","x.go",0],["b"],["c","y.go",7]]}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// With no rows every column is listed: nothing says it is null.
	got = mcpAnswer(t, &functionv1.CallResponse{Rows: &functionv1.Batch{Columns: []*functionv1.Column{{Name: "p", Type: functionv1.ColumnType_COLUMN_TYPE_VARCHAR}}}})
	if got != `{"columns":["p"]}` {
		t.Errorf("no rows: %s", got)
	}
}
