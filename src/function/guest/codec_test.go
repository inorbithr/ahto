package guest

import (
	"errors"
	"testing"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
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
