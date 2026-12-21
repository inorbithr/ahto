package protocol

import (
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
)

// TestCallEventLevel: a canceled call (a closed tab ends a watch, Ctrl-C ends them all) is
// info like an answered one; a failed call is a warning.
func TestCallEventLevel(t *testing.T) {
	for code, want := range map[codes.Code]string{
		codes.OK:               "info",
		codes.Canceled:         "info",
		codes.NotFound:         "warn",
		codes.Internal:         "warn",
		codes.DeadlineExceeded: "warn",
	} {
		var out strings.Builder
		callEvent(zerolog.New(&out), code).Msg("call")
		if !strings.Contains(out.String(), `"level":"`+want+`"`) {
			t.Errorf("%s logged %s, want %s", code, out.String(), want)
		}
	}
}

// TestCallLogCarriesTheReason: a failed call's log line names the status reason (a stable
// code), never the message, which may hold what the caller sent.
func TestCallLogCarriesTheReason(t *testing.T) {
	var mu sync.Mutex
	var buf strings.Builder
	w := zerolog.SyncWriter(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }))
	g, err := New(t.Context(), Settings{}, Options{Local: []Local{echo(t, "echo")}, Version: "test", Environment: "development", Logger: zerolog.New(w)})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(g.Router())
	t.Cleanup(func() { srv.Close(); g.Close() })
	rpc(t, srv.URL, `{"jsonrpc":"2.0","id":1,"method":"echo.Say","params":{"text":"reasoned"}}`)
	rpc(t, srv.URL, `{"jsonrpc":"2.0","id":2,"method":"echo.Say","params":{"text":"fail"}}`)
	mu.Lock()
	logged := buf.String()
	mu.Unlock()
	var withReason, without int
	for _, line := range strings.Split(strings.TrimSpace(logged), "\n") {
		if !strings.Contains(line, `"message":"call"`) || !strings.Contains(line, `"code":"failed_precondition"`) {
			continue
		}
		if strings.Contains(line, `"reason":"test_reason"`) {
			withReason++
		} else if !strings.Contains(line, `"reason"`) {
			without++
		}
	}
	if withReason != 1 || without != 1 {
		t.Errorf("call lines with the reason: %d, failed without one: %d, want 1 and 1:\n%s", withReason, without, logged)
	}
	if strings.Contains(logged, "secret words") {
		t.Errorf("the log holds the message:\n%s", logged)
	}
}
