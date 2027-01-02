package protocol

import (
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// TestWriteGate: with identity off and a write token set, a write (a non-read-only rpc)
// is refused on every surface unless it presents the token in the Ahto-Write header, a
// read is never gated, a call the program makes itself (no Caller) passes, and with
// identity on (Identity.Authorize set) the gate is off because identity decides each call.
func TestWriteGate(t *testing.T) {
	const token = "s3cret-write-token"
	ctx := t.Context()

	invoke := func(g *Gateway, r *transcode.Rpc, c *Caller) error {
		in := ctx
		if c != nil {
			in = WithCaller(ctx, c)
		}
		req := proto.Message(dynamicpb.NewMessage(r.Method.Input()))
		s, err := g.Invoke(in, "rest", r, req)
		if s != nil {
			s.Close()
		}
		return err
	}
	denied := func(err error) bool { return status.Code(err) == codes.PermissionDenied }

	// Identity off, a write token set: the gate is live.
	g, err := New(ctx, Settings{WriteToken: token}, Options{Logger: zerolog.Nop(), Local: []Local{echo(t, "echo"), find(t)}})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if got := g.WriteToken(); got != token { // what an in-process client such as the bench sends
		t.Errorf("WriteToken() = %q, want the settings' token", got)
	}
	write, ok := g.Lookup("echo_say") // POST, a write
	if !ok {
		t.Fatal("echo_say not found")
	}
	read, ok := g.Lookup("find_find") // GET, read-only
	if !ok {
		t.Fatal("find_find not found")
	}

	// A write with no token, or the wrong token, is refused before it reaches a backend.
	if err := invoke(g, write, &Caller{Loopback: true}); !denied(err) {
		t.Errorf("write without the token: got %v, want PermissionDenied", err)
	} else if msg := status.Convert(err).Message(); !strings.Contains(msg, "ahto write-token") {
		t.Errorf("the refusal does not name the fix: %v", err)
	} else if !strings.Contains(msg, "ahto <url> --header") {
		// --header is variadic in claude mcp add: before the name it swallows the name and URL.
		t.Errorf("the refusal puts --header before the name and URL: %v", err)
	}
	if err := invoke(g, write, &Caller{Loopback: true, WriteToken: "nope"}); !denied(err) {
		t.Errorf("write with a wrong token: got %v, want PermissionDenied", err)
	}
	// The same write with the token passes the gate (it reaches the backend; not denied).
	if err := invoke(g, write, &Caller{Loopback: true, WriteToken: token}); denied(err) {
		t.Errorf("write with the token was still denied: %v", err)
	}
	// A read is never gated, with or without a token.
	if err := invoke(g, read, &Caller{Loopback: true}); denied(err) {
		t.Errorf("read without a token was denied: %v", err)
	}
	// A call the program makes itself has no Caller and passes.
	if err := invoke(g, write, nil); denied(err) {
		t.Errorf("a self-call write was denied: %v", err)
	}

	// Fail-before: with no token (identity off, none set) a write is NOT gated. This is
	// the hole the token closes; the assertion documents it.
	open, err := New(ctx, Settings{}, Options{Logger: zerolog.Nop(), Local: []Local{echo(t, "echo")}})
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()
	if w, ok := open.Lookup("echo_say"); ok {
		if err := invoke(open, w, &Caller{Loopback: true}); denied(err) {
			t.Errorf("with no write token a write must pass: %v", err)
		}
	}

	// Identity on: the gate is off, so a write without a token passes.
	auth := func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "", nil }
	ident, err := New(ctx, Settings{WriteToken: token}, Options{Logger: zerolog.Nop(), Identity: Identity{Authorize: auth}, Local: []Local{echo(t, "echo")}})
	if err != nil {
		t.Fatal(err)
	}
	defer ident.Close()
	if w, ok := ident.Lookup("echo_say"); ok {
		if err := invoke(ident, w, &Caller{Loopback: true}); denied(err) {
			t.Errorf("with identity on a write must not be token-gated: %v", err)
		}
	}
}
