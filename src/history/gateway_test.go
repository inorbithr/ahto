package history_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/history"
	"github.com/inorbithr/ahto/src/protocol"
)

func zstdOf(b []byte) ([]byte, error) {
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderCRC(true))
	if err != nil {
		return nil, err
	}
	defer func() { _ = enc.Close() }()
	return enc.EncodeAll(b, nil), nil
}

// Every history rpc is refused to a caller that is not this machine, and on it without the
// write token; no MCP tool and no GraphQL field names one.
func TestGateway(t *testing.T) {
	s := settings(t)
	st := open(t, s, &clock{start})
	defer func() { _ = st.Close() }()
	local, err := history.NewServer(st, s).Local()
	if err != nil {
		t.Fatal(err)
	}
	g, err := protocol.New(t.Context(), protocol.Settings{AllowRemote: true, Listen: "0.0.0.0:8080", WriteToken: "t"},
		protocol.Options{Version: "test", Environment: "development", Logger: zerolog.Nop(), Local: []protocol.Local{local}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	h := g.Router()
	calls := []struct{ method, path, body string }{
		{"GET", "/v1/history/status", ""},
		{"POST", "/v1/history/parts:has", `{}`},
		{"POST", "/v1/history/batch", `{"events":[{"id":"e1","sessionId":"s1","text":"x"}]}`},
		{"GET", "/v1/history/sessions", ""},
		{"GET", "/v1/history/sessions/s1/events", ""},
		{"GET", "/v1/history/parts/" + strings.Repeat("0", 64), ""},
		{"POST", "/v1/history:forget", `{"everything":true,"confirm":"forget-all"}`},
	}
	do := func(method, path, body, remote, token string) (int, string) {
		r := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewBufferString(body))
		r.RemoteAddr, r.Host = remote, "127.0.0.1:8080"
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set(protocol.WriteHeader, token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	for _, c := range calls {
		for _, token := range []string{"", "t"} {
			if code, body := do(c.method, c.path, c.body, "203.0.113.9:5000", token); code != http.StatusForbidden {
				t.Errorf("remote %s %s token %q = %d %s", c.method, c.path, token, code, body)
			}
		}
		if code, body := do(c.method, c.path, c.body, "127.0.0.1:5000", ""); code != http.StatusForbidden {
			t.Errorf("loopback without the token %s %s = %d %s", c.method, c.path, code, body)
		}
	}
	if code, body := do("POST", "/v1/history/batch", calls[2].body, "127.0.0.1:5000", "t"); code != http.StatusOK || !strings.Contains(body, `"keptEvents":1`) && !strings.Contains(body, `"kept_events":1`) {
		t.Errorf("this machine with the token = %d %s", code, body)
	}
	for _, tool := range g.Tools() {
		if strings.Contains(strings.ToLower(tool.Name), "history_") && strings.Contains(tool.Name, "Batch") || strings.HasPrefix(tool.Name, "history_") {
			t.Errorf("MCP tool %s", tool.Name)
		}
	}
	code, body := do("POST", "/graphql", `{"query":"{__schema{queryType{fields{name}} mutationType{fields{name}}}}"}`, "127.0.0.1:5000", "t")
	if strings.Contains(body, "HistoryBatch") || strings.Contains(body, "HistorySessions") {
		t.Errorf("GraphQL (%d) offers history: %s", code, body)
	}
}
