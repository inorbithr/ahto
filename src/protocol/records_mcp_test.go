package protocol

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The Idempotency-Key header of a tool call over MCP counts as on REST: a repeat gets the first
// answer and the service runs once; a call without a key, or with another, runs. When the answer
// is no longer kept the tool's error names the reason, and the call does not run again.
func TestRecordKeyOverMCP(t *testing.T) {
	var runs atomic.Int32
	g, url := recordGateway(t, "", 0, Options{}, &runs)
	rpc, _ := g.Lookup("echo.Say")
	call := func(key, want string, ran int32) {
		t.Helper()
		h := []string{"Accept", "application/json, text/event-stream"}
		if key != "" {
			h = append(h, HeaderIdempotencyKey, key)
		}
		code, _, body := send(t, "POST", url+"/mcp", fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":{"text":"a"}}}`, rpc.Tool), h...)
		if code != 200 || !strings.Contains(body, want) || runs.Load() != ran {
			t.Errorf("key %q: %d, ran %d times, want %d and %q: %s", key, code, runs.Load(), ran, want, body)
		}
	}
	call("k", "echo: a", 1)
	call("k", "echo: a", 1)
	call("other", "echo: a", 2)
	call("", "echo: a", 3)
	call("", "echo: a", 4)
	g.rec.mu.Lock()
	g.rec.set.TTL = Keep(time.Millisecond)
	g.rec.mu.Unlock()
	time.Sleep(5 * time.Millisecond)
	call("k", ReasonAnswerExpired, 4)
}
