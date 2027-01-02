package protocol

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

const (
	infoToken = "info-write-token-0123456789"
	sayBody   = `{"text":"x"}`
)

// GetInfo.writes_need_token follows the one condition the write check uses
// (Gateway.WritesNeedToken): allow_remote on, sign-in off and a token set.
func TestGetInfoWritesNeedToken(t *testing.T) {
	signIn := func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "", nil }
	for _, tc := range []struct {
		name string
		set  Settings
		opts Options
		want bool
	}{
		{"remote, sign-in off, token", Settings{AllowRemote: true, Listen: "0.0.0.0:8080", WriteToken: infoToken}, Options{}, true},
		{"remote on a loopback bind, token", Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: infoToken}, Options{}, true},
		{"allow_remote off, token", Settings{WriteToken: infoToken}, Options{}, false},
		{"allow_remote off, no token", Settings{}, Options{}, false},
		{"sign-in on", Settings{AllowRemote: true, Listen: "0.0.0.0:8080", WriteToken: infoToken}, Options{Identity: Identity{Authorize: signIn}}, false},
		{"remote, sign-in off, no token", Settings{AllowRemote: true, Listen: "0.0.0.0:8080", WriteToken: ""}, Options{}, false},
		{"remote, sign-in on, no token", Settings{AllowRemote: true, Listen: "0.0.0.0:8080", WriteToken: ""}, Options{Identity: Identity{Authorize: signIn}}, false},
		{"public, remote, sign-in off, token", Settings{AllowRemote: true, Listen: "0.0.0.0:8080", WriteToken: infoToken}, Options{Public: true}, true},
		{"public, remote, sign-in on, token", Settings{AllowRemote: true, Listen: "0.0.0.0:8080", WriteToken: infoToken}, Options{Public: true, Identity: Identity{Authorize: signIn}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, url := serveWith(t, tc.set, tc.opts)
			if got := g.WritesNeedToken(); got != tc.want {
				t.Errorf("WritesNeedToken() = %v, want %v", got, tc.want)
			}
			// The REST body omits a false field; what matters is the key with the value.
			_, _, body := send(t, "GET", url+"/v1/base/info", "", WriteHeader, infoToken)
			if has := strings.Contains(body, `"writes_need_token":true`) || strings.Contains(body, `"writesNeedToken":true`); has != tc.want {
				t.Errorf("GetInfo says %v, want %v: %s", has, tc.want, body)
			}
		})
	}
}

// Invoke, with the gRPC surface name, refuses a token that was sent and is wrong as
// write_token_invalid and one not sent as write_token_required (loopback gateway) or
// remote_write (allow_remote).
func TestWriteTokenInvalidVsRequiredGRPC(t *testing.T) {
	for _, tc := range []struct {
		name         string
		set          Settings
		token        string
		wantReason   string
		wantNoReason bool
	}{
		{"loopback, none sent", Settings{WriteToken: infoToken}, "", ReasonWriteToken, false},
		{"loopback, wrong", Settings{WriteToken: infoToken}, "guess", ReasonWriteTokenInvalid, false},
		{"loopback, right", Settings{WriteToken: infoToken}, infoToken, "", true},
		{"remote, none sent", Settings{AllowRemote: true, Listen: "0.0.0.0:1", WriteToken: infoToken}, "", ReasonRemoteWrite, false},
		{"remote, wrong", Settings{AllowRemote: true, Listen: "0.0.0.0:1", WriteToken: infoToken}, "guess", ReasonWriteTokenInvalid, false},
		{"remote, right", Settings{AllowRemote: true, Listen: "0.0.0.0:1", WriteToken: infoToken}, infoToken, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, _ := serveWith(t, tc.set, Options{Local: []Local{echo(t, "echo")}})
			rpc, _ := g.Lookup("echo_say")
			s, err := g.Invoke(WithCaller(t.Context(), &Caller{WriteToken: tc.token}), SurfaceGRPC, rpc, proto.Message(dynamicpb.NewMessage(rpc.Method.Input())))
			if s != nil {
				s.Close()
			}
			if tc.wantNoReason {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if status.Code(err) != codes.PermissionDenied || reasonOf(err) != tc.wantReason {
				t.Errorf("err = %v (reason %q), want %s", err, reasonOf(err), tc.wantReason)
			}
			if strings.Contains(err.Error(), "guess") || strings.Contains(err.Error(), infoToken) {
				t.Errorf("the refusal echoes a token: %v", err)
			}
		})
	}
}

// The same two reasons over HTTP/JSON.
func TestWriteTokenInvalidVsRequiredHTTP(t *testing.T) {
	_, url := serveWith(t, Settings{WriteToken: infoToken}, Options{Local: []Local{echo(t, "echo")}})
	code, _, body := send(t, "POST", url+"/v1/echo/say", sayBody)
	if code != http.StatusForbidden || !strings.Contains(body, `"reason":"write_token_required"`) {
		t.Errorf("none sent: %d %s", code, body)
	}
	code, _, body = send(t, "POST", url+"/v1/echo/say", sayBody, WriteHeader, "guess")
	if code != http.StatusForbidden || !strings.Contains(body, `"reason":"write_token_invalid"`) || strings.Contains(body, "guess") {
		t.Errorf("wrong: %d %s", code, body)
	}
	if code, _, body = send(t, "POST", url+"/v1/echo/say", sayBody, WriteHeader, infoToken); code != 200 {
		t.Errorf("right: %d %s", code, body)
	}
}

// And over /ws: an auth frame with a wrong token answers write_token_invalid, a write with no
// auth frame stays write_token_required.
func TestWriteTokenInvalidVsRequiredWS(t *testing.T) {
	_, url := serveWith(t, Settings{WriteToken: infoToken}, Options{Local: []Local{echo(t, "echo")}})
	write := `{"type":"call","id":"w","rpc":"echo.Say","body":{"text":"x"}}`
	send, recv := wsRaw(t, url)
	send(write)
	if got := recv(); !strings.Contains(got, `"reason":"write_token_required"`) {
		t.Errorf("none sent: %s", got)
	}
	send2, recv2 := wsRaw(t, url)
	send2(`{"type":"auth","token":"guess"}`)
	if got := recv2(); !strings.Contains(got, `"reason":"write_token_invalid"`) || strings.Contains(got, "guess") {
		t.Errorf("wrong: %s", got)
	}
}

// Wrong tokens past the limit get 429 with Retry-After; a correct token passes at once, also
// right after the limit is spent, and another client is not affected. Over HTTP.
func TestWriteTokenWrongAttemptLimit(t *testing.T) {
	_, url := serveWith(t, Settings{AllowRemote: true, Listen: "0.0.0.0:1", WriteToken: infoToken,
		Limits: Limits{WrongToken: Rate{PerSecond: 0.01, Burst: 3}}}, Options{Local: []Local{echo(t, "echo")}})
	post := func(ip, token string) (int, http.Header, string) {
		return send(t, "POST", url+"/v1/echo/say", sayBody, proxied, ip, WriteHeader, token)
	}
	for i := range 3 {
		if code, _, body := post("203.0.113.9", "guess"); code != http.StatusForbidden || !strings.Contains(body, "write_token_invalid") {
			t.Fatalf("wrong %d: %d %s", i, code, body)
		}
	}
	code, h, body := post("203.0.113.9", "guess")
	if code != http.StatusTooManyRequests || h.Get("Retry-After") == "" || !strings.Contains(body, "try again in") {
		t.Errorf("over the limit: %d %q %s", code, h.Get("Retry-After"), body)
	}
	if code, _, body := post("203.0.113.9", infoToken); code != 200 {
		t.Errorf("a correct token with the limit spent: %d %s", code, body)
	}
	if code, _, _ := post("203.0.113.9", "guess"); code != http.StatusTooManyRequests {
		t.Errorf("a wrong token after a correct one: %d, want 429", code)
	}
	if code, _, body := post("203.0.113.10", infoToken); code != 200 {
		t.Errorf("another client: %d %s", code, body)
	}
}

// A correct token never takes from the wrong-token budget: many correct calls, then the
// full burst of wrong ones is still allowed. Over HTTP, gRPC (Invoke) and the /ws auth frame.
func TestWriteTokenCorrectNeverConsumes(t *testing.T) {
	s := Settings{AllowRemote: true, Listen: "0.0.0.0:1", WriteToken: infoToken,
		Limits: Limits{WrongToken: Rate{PerSecond: 0.01, Burst: 5}}}
	opts := func() Options { return Options{Local: []Local{echo(t, "echo")}} }

	t.Run("http", func(t *testing.T) {
		_, url := serveWith(t, s, opts())
		for range 30 {
			if code, _, body := send(t, "POST", url+"/v1/echo/say", sayBody, proxied, "203.0.113.9", WriteHeader, infoToken); code != 200 {
				t.Fatalf("correct: %d %s", code, body)
			}
		}
		for i := range 5 {
			if code, _, _ := send(t, "POST", url+"/v1/echo/say", sayBody, proxied, "203.0.113.9", WriteHeader, "guess"); code != http.StatusForbidden {
				t.Fatalf("wrong %d: %d, want 403", i, code)
			}
		}
		if code, h, _ := send(t, "POST", url+"/v1/echo/say", sayBody, proxied, "203.0.113.9", WriteHeader, "guess"); code != http.StatusTooManyRequests || h.Get("Retry-After") == "" {
			t.Errorf("6th wrong: %d %q, want 429 with Retry-After", code, h.Get("Retry-After"))
		}
		if code, _, _ := send(t, "POST", url+"/v1/echo/say", sayBody, proxied, "203.0.113.9", WriteHeader, infoToken); code != 200 {
			t.Errorf("correct after the limit: %d", code)
		}
	})

	t.Run("grpc", func(t *testing.T) {
		g, err := New(t.Context(), s, opts())
		if err != nil {
			t.Fatal(err)
		}
		defer g.Close()
		rpc, _ := g.Lookup("echo_say")
		call := func(tok string) (string, error) {
			h := http.Header{}
			ctx := withVisit(WithCaller(t.Context(), &Caller{WriteToken: tok}), &visit{client: "203.0.113.9", header: h})
			st, err := g.Invoke(ctx, SurfaceGRPC, rpc, proto.Message(dynamicpb.NewMessage(rpc.Method.Input())))
			if st != nil {
				st.Close()
			}
			return h.Get("Retry-After"), err
		}
		for range 30 {
			if _, err := call(infoToken); err != nil {
				t.Fatalf("correct: %v", err)
			}
		}
		for i := range 5 {
			if _, err := call("guess"); status.Code(err) != codes.PermissionDenied {
				t.Fatalf("wrong %d: %v", i, err)
			}
		}
		if ra, err := call("guess"); status.Code(err) != codes.ResourceExhausted || ra == "" || !strings.Contains(err.Error(), "try again in") {
			t.Errorf("6th wrong: %v retry-after %q", err, ra)
		}
		if _, err := call(infoToken); err != nil {
			t.Errorf("correct after the limit: %v", err)
		}
	})

	t.Run("ws", func(t *testing.T) {
		_, url := serveWith(t, s, opts())
		auth := func(tok string) string {
			send, recv := wsRaw(t, url, proxied, "203.0.113.9")
			send(`{"type":"auth","token":"` + tok + `"}`)
			send(`{"type":"call","id":"w","rpc":"echo.Say","body":{"text":"x"}}`)
			return recv()
		}
		for range 10 {
			if got := auth(infoToken); strings.Contains(got, "write_token") || strings.Contains(got, "resource_exhausted") || strings.Contains(got, "too many") {
				t.Fatalf("correct: %s", got)
			}
		}
		for i := range 5 {
			if got := auth("guess"); !strings.Contains(got, `"reason":"write_token_invalid"`) {
				t.Fatalf("wrong %d: %s", i, got)
			}
		}
		if got := auth("guess"); !strings.Contains(got, "too many wrong write tokens") || !strings.Contains(got, "try again in") {
			t.Errorf("6th wrong: %s", got)
		}
		if got := auth(infoToken); strings.Contains(got, "write_token") || strings.Contains(got, "too many") {
			t.Errorf("correct after the limit: %s", got)
		}
	})
}

// Neither the gateway's token nor a wrong one reaches the log.
func TestWriteTokenNeverLogged(t *testing.T) {
	var logs bytes.Buffer
	ctx := t.Context()
	g, err := New(ctx, Settings{AllowRemote: true, Listen: "0.0.0.0:1", WriteToken: infoToken}, Options{
		Logger: zerolog.New(&logs).Level(zerolog.TraceLevel), Local: []Local{echo(t, "echo")}})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	rpc, _ := g.Lookup("echo_say")
	for _, tok := range []string{"wrong-token-4711", infoToken, ""} {
		s, _ := g.Invoke(WithCaller(ctx, &Caller{WriteToken: tok}), SurfaceREST, rpc, proto.Message(dynamicpb.NewMessage(rpc.Method.Input())))
		if s != nil {
			s.Close()
		}
	}
	if strings.Contains(logs.String(), infoToken) || strings.Contains(logs.String(), "wrong-token-4711") {
		t.Errorf("a token is in the log: %s", logs.String())
	}
}
