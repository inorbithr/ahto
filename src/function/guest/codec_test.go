package guest

import (
	"errors"
	"testing"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// The hand-written codec must agree with the generated code both ways.
func TestCodecMatchesGenerated(t *testing.T) {
	in := &functionv1.RunRequest{
		Function: "todo_count", Version: "sha256:ab", Trigger: functionv1.Trigger_TRIGGER_BLOB,
		Repository: "github.com/golang/go", CommitOid: "c0", Args: map[string]string{"a": "1", "b": ""},
		Rows: &functionv1.Batch{Rows: 2, Columns: []*functionv1.Column{
			{Name: "blob_oid", Type: functionv1.ColumnType_COLUMN_TYPE_VARCHAR, Strings: []string{"x", ""}},
			{Name: "n", Type: functionv1.ColumnType_COLUMN_TYPE_INT64, Ints: []int64{-1, 1 << 40}, Nulls: []bool{false, true}},
			{Name: "f", Type: functionv1.ColumnType_COLUMN_TYPE_FLOAT64, Floats: []float64{1.5, -0}},
			{Name: "b", Type: functionv1.ColumnType_COLUMN_TYPE_BOOLEAN, Bools: []bool{true, false}},
			{Name: "d", Type: functionv1.ColumnType_COLUMN_TYPE_BLOB, Blobs: [][]byte{{1, 2}, {}}},
			{Name: "u", Type: functionv1.ColumnType_COLUMN_TYPE_UINT64, Uints: []uint64{1 << 63, 1<<64 - 1}},
		}},
	}
	b, err := proto.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req, err := ReadRequest(b)
	if err != nil {
		t.Fatal(err)
	}
	if req.Function != "todo_count" || req.Trigger != 2 || req.Args["a"] != "1" || req.Rows.Rows != 2 {
		t.Fatalf("request: %+v", req)
	}
	if got := req.Rows.Ints("n"); got[0] != -1 || got[1] != 1<<40 {
		t.Fatalf("ints: %v", got)
	}
	if got := req.Rows.Uints("u"); len(got) != 2 || got[0] != 1<<63 || got[1] != 1<<64-1 || req.Rows.Column("u").Len() != 2 || req.Rows.Column("u").Type.String() != "uint64" {
		t.Fatalf("uints: %v", got)
	}
	if got := req.Rows.Column("n").Nulls; !got[1] {
		t.Fatalf("nulls: %v", got)
	}

	// Write the rows back as a response and read it with the generated code.
	out := AppendResponse(nil, req.Rows, nil)
	var resp functionv1.RunResponse
	if err := proto.Unmarshal(out, &resp); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(resp.GetRows(), in.GetRows()) {
		t.Fatalf("rows differ:\n got %v\nwant %v", resp.GetRows(), in.GetRows())
	}

	e := AppendResponse(nil, nil, &Error{Code: "c", Message: "m", InputID: "i"})
	if err := proto.Unmarshal(e, &resp); err != nil || resp.GetError().GetInputId() != "i" {
		t.Fatalf("error: %v %v", err, resp.GetError())
	}

	// Host replies.
	rb, _ := proto.Marshal(&functionv1.ReadBlobResponse{Data: []byte("hi")})
	if data, err := readReadBlobResponse(rb); err != nil || string(data) != "hi" {
		t.Fatalf("read_blob: %q %v", data, err)
	}
	rb, _ = proto.Marshal(&functionv1.ReadBlobResponse{Error: &functionv1.Error{Code: "permission_denied"}})
	var herr *Error
	if _, err := readReadBlobResponse(rb); !errors.As(err, &herr) || herr.Code != "permission_denied" {
		t.Fatalf("read_blob error: %v", err)
	}
	var br functionv1.ReadBlobRequest
	if err := proto.Unmarshal(appendReadBlobRequest(nil, "abc"), &br); err != nil || br.GetBlobOid() != "abc" {
		t.Fatalf("read_blob request: %v %v", err, &br)
	}
	var qr functionv1.QueryRequest
	if err := proto.Unmarshal(appendQueryRequest(nil, "select 1", 10), &qr); err != nil || qr.GetRowLimit() != 10 {
		t.Fatalf("query request: %v %v", err, &qr)
	}
	qb, _ := proto.Marshal(&functionv1.QueryResponse{Rows: in.GetRows()})
	if rows, err := readQueryResponse(qb); err != nil || rows.Rows != 2 || len(rows.Blobs("d")) != 2 {
		t.Fatalf("query: %+v %v", rows, err)
	}
}

func TestRunHandler(t *testing.T) {
	Handle(func(req *Request, _ Host) (*Batch, error) {
		if req.Args["fail"] != "" {
			return nil, &Error{Code: req.Args["fail"], Message: "asked"}
		}
		if req.Args["panic"] != "" {
			panic("boom")
		}
		return (&Batch{}).AddStrings("blob_oid", req.Rows.Strings("blob_oid")), nil
	})
	defer Handle(nil)
	run := func(args map[string]string) *functionv1.RunResponse {
		b, _ := proto.Marshal(&functionv1.RunRequest{Args: args, Rows: &functionv1.Batch{Rows: 1, Columns: []*functionv1.Column{
			{Name: "blob_oid", Type: functionv1.ColumnType_COLUMN_TYPE_VARCHAR, Strings: []string{"x"}},
		}}})
		var resp functionv1.RunResponse
		if err := proto.Unmarshal(Run(b, nil), &resp); err != nil {
			t.Fatal(err)
		}
		return &resp
	}
	if r := run(nil); r.GetRows().GetColumns()[0].GetStrings()[0] != "x" {
		t.Fatalf("ok: %v", r)
	}
	if r := run(map[string]string{"fail": "mine"}); r.GetError().GetCode() != "mine" {
		t.Fatalf("fail: %v", r)
	}
	if r := run(map[string]string{"panic": "1"}); r.GetError().GetCode() != "panic" {
		t.Fatalf("panic: %v", r)
	}
}

// A module built before a column type existed reads a column of it as that type's number
// with no values, and reads every other column as before: the codec skips a field it does
// not know. Type 8 and field 10 stand in for the uint64 type (7) and its values (9), which
// a module built before them does not know: the skip is the same code path.
func TestCodecSkipsUnknownColumn(t *testing.T) {
	col := (&Column{Name: "n", Type: Int64, Ints: []int64{5}}).append(nil)
	future := appendString(nil, 1, "h")
	future = appendVarint(future, 2, 8)
	future = appendMessage(future, 10, func(b []byte) []byte { return protowire.AppendVarint(b, 1<<64-1) })
	b := appendVarint(nil, 1, 1)
	b = appendMessage(b, 2, func(b []byte) []byte { return append(b, future...) })
	b = appendMessage(b, 2, func(b []byte) []byte { return append(b, col...) })
	got, err := ReadBatch(b)
	if err != nil {
		t.Fatal(err)
	}
	h, n := got.Column("h"), got.Column("n")
	if h == nil || h.Type.String() != "column_type(8)" || h.Len() != 0 || len(h.Ints) != 0 || len(h.Uints) != 0 {
		t.Fatalf("unknown column: %+v", h)
	}
	if n == nil || len(n.Ints) != 1 || n.Ints[0] != 5 || got.Rows != 1 {
		t.Fatalf("known column: %+v rows %d", n, got.Rows)
	}
}
