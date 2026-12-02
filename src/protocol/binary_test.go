package protocol

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
)

// A call frame with a format gets the Binary of its rpc: binary frames with the call id
// in front, data frames for the messages it sends, in the order it sent them, then end. A
// format the rpc lacks is refused; "json" and no format are the rpc's own answer.
func TestWebSocketBinary(t *testing.T) {
	_, url := serveWith(t, Settings{}, Options{Binary: []Binary{{
		Rpc:    basev1.BaseService_Ping_FullMethodName,
		Format: "test",
		Serve: func(_ context.Context, req proto.Message, out BinaryOut) error {
			_, _ = out.Write([]byte("ab"))
			_, _ = out.Write([]byte("c"))
			if err := out.Send(&basev1.PingResponse{Message: req.(*basev1.PingRequest).GetMessage()}); err != nil {
				return err
			}
			_, _ = out.Write([]byte("de"))
			return nil
		},
	}}})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c := dial(ctx, t, url+"/ws", "")
	send := func(f Frame) {
		t.Helper()
		raw, _ := json.Marshal(f)
		if err := c.Write(ctx, websocket.MessageText, raw); err != nil {
			t.Fatal(err)
		}
	}
	// recv is a text frame as JSON, a binary frame as "bin <id> <bytes>".
	recv := func() string {
		t.Helper()
		kind, raw, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.MessageBinary {
			n := int(binary.BigEndian.Uint16(raw))
			return "bin " + string(raw[2:2+n]) + " " + string(raw[2+n:])
		}
		var f Frame
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		if f.Error != nil {
			return f.Type + " " + f.ID + " " + f.Error.Code
		}
		return f.Type + " " + f.ID + " " + strings.ReplaceAll(string(f.Body), " ", "")
	}
	body := json.RawMessage(`{"message":"hi"}`)

	send(Frame{Type: FrameCall, ID: "call-1", Rpc: "base.Ping", Format: "test", Body: body})
	var got []string
	for range 4 {
		got = append(got, recv())
	}
	want := []string{`bin call-1 abc`, `data call-1 {"message":"hi","time":""}`, `bin call-1 de`, `end call-1 `}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("binary call:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// A key does not apply to a binary format: the call is refused and does not run.
	send(Frame{Type: FrameCall, ID: "1k", Rpc: "base.Ping", Format: "test", IdempotencyKey: "k1", Body: body})
	if f := recv(); f != "error 1k invalid_argument" {
		t.Fatalf("a binary format with a key: %s", f)
	}

	send(Frame{Type: FrameCall, ID: "2", Rpc: "base.Ping", Format: "arrow", Body: body})
	if f := recv(); f != "error 2 invalid_argument" {
		t.Fatalf("a format the rpc lacks: %s", f)
	}
	send(Frame{Type: FrameCall, ID: "3", Rpc: "base.Ping", Format: "json", Body: body})
	if f := recv(); !strings.HasPrefix(f, `data 3 {"message":"hi"`) {
		t.Fatalf("format json: %s", f)
	}
}
