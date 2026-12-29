package task

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/protocol"
)

// TestREST calls the service through the gateway's REST surface: the literal routes
// (/v1/tasks/tree, /next) are not taken for GetTask's /v1/tasks/{id}.
func TestREST(t *testing.T) {
	t.Parallel()
	local, err := NewServer(openStore(t), nil).Local()
	if err != nil {
		t.Fatal(err)
	}
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{Version: "test", Logger: zerolog.Nop(), Local: []protocol.Local{local}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	hs := httptest.NewServer(g.Router())
	t.Cleanup(hs.Close)

	call := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, hs.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		raw, _ := io.ReadAll(res.Body)
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s %s: %s", method, path, raw)
		}
		return res.StatusCode, out
	}

	code, added := call(http.MethodPost, "/v1/tasks", `{"title":"write the docs","state":"STATE_READY"}`)
	if code != http.StatusOK {
		t.Fatalf("add: %d %v", code, added)
	}
	id := added["task"].(map[string]any)["id"].(string)
	for _, path := range []string{"/v1/tasks/" + id, "/v1/tasks/tree", "/v1/tasks/next", "/v1/tasks/history?task_id=" + id, "/v1/tasks/export"} {
		code, out := call(http.MethodGet, path, "")
		if code != http.StatusOK || !strings.Contains(mustJSON(t, out), id) {
			t.Fatalf("GET %s: %d %v", path, code, out)
		}
	}
	if code, out := call(http.MethodPost, "/v1/tasks/"+id+"/state", `{"state":"STATE_DONE"}`); code != http.StatusBadRequest || !strings.Contains(mustJSON(t, out), ruleEvidence) {
		t.Fatalf("done without evidence: %d %v", code, out)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
