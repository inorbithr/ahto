package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/runs"
	"github.com/inorbithr/ahto/src/task"
)

// loopback is one request from this machine.
func loopback(t *testing.T, h http.Handler, method, path, body string) reply {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, "http://127.0.0.1"+path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:1234" // httptest's default 192.0.2.1 is not loopback
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Ahto-Write", testWriteToken) // a write needs the token; harmless on reads
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()
	return read(path, res)
}

// `ahto serve` opens the run table: at start it marks lost the run the last process left
// running, an ask through REST is a row that ends finished with its events, and the run
// and its events read back through the same REST API.
func TestServeRecordsRuns(t *testing.T) {
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello.\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":1}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(chat.Close)

	dir := t.TempDir()
	tasksPath := filepath.Join(dir, "tasks.duckdb")
	runsPath := filepath.Join(dir, "runs", "runs.duckdb")

	// The node's peer id is the task store's; a run of it left running by a crash.
	ts, err := task.Open(t.Context(), task.Settings{Path: tasksPath}, task.Options{})
	if err != nil {
		t.Fatal(err)
	}
	peer := ts.PeerID()
	_ = ts.Close()
	st, err := runs.Open(t.Context(), runs.Settings{Path: runsPath}, runs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	stale, err := st.Create(t.Context(), runs.New{Agent: "ollama"})
	if err == nil {
		_, err = st.Assign(t.Context(), stale.ID, peer, time.Hour)
	}
	if err == nil {
		_, err = st.Start(t.Context(), stale.ID, peer, time.Hour)
	}
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.Create(t.Context(), runs.New{Agent: "ollama"})
	if err == nil {
		_, err = st.Assign(t.Context(), other.ID, "local", time.Hour)
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	cfgPath := filepath.Join(dir, "ahto.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf(`tasks:
  path: %s
runs:
  path: %s
  expire_every: 100ms
debug:
  path: %s
agents:
  enabled: true
  default: ollama
  ollama:
    enabled: true
    base_url: %s/v1
    model: m1
`, tasksPath, runsPath, filepath.Join(dir, "debug.duckdb"), chat.URL))

	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "serve", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			g, _, closeAll, err := gateway(ctx, cmd, nil, nil)
			if err != nil {
				return err
			}
			defer closeAll()
			h := g.Router()

			var got agentv1.GetRunResponse
			decode(t, loopback(t, h, http.MethodGet, "/v1/agents/runs/"+stale.ID, ""), &got)
			if r := got.GetRun(); r.GetState() != string(runs.Lost) || !strings.Contains(r.GetError(), "restarted") {
				t.Errorf("the run left running at start: %v %q", r.GetState(), r.GetError())
			}
			// A run under another peer id (say "local", from a start whose task store
			// was held) is lost too: serve holds the file, so no one else runs it.
			decode(t, loopback(t, h, http.MethodGet, "/v1/agents/runs/"+other.ID, ""), &got)
			if s := got.GetRun().GetState(); s != string(runs.Lost) {
				t.Errorf("another peer's run left live at start: %v", s)
			}

			var ask agentv1.AskResponse
			decode(t, loopback(t, h, http.MethodPost, "/v1/agents/ollama/ask", `{"prompt":"Say hello."}`), &ask)
			if ask.GetText() != "Hello." || ask.GetRunId() == "" {
				t.Fatalf("ask: %q, run %q", ask.GetText(), ask.GetRunId())
			}
			decode(t, loopback(t, h, http.MethodGet, "/v1/agents/runs/"+ask.GetRunId(), ""), &got)
			r := got.GetRun()
			if r.GetState() != string(runs.Finished) || r.GetPeer() != peer || r.GetAgent() != "ollama" || r.GetExitCode() != 0 || r.GetEndedAt() == nil {
				t.Errorf("the asked run: %v", r)
			}

			var evs agentv1.ListRunEventsResponse
			decode(t, loopback(t, h, http.MethodGet, "/v1/agents/runs/"+ask.GetRunId()+"/events", ""), &evs)
			var kinds []string
			for _, e := range evs.GetEvents() {
				k := e.GetKind()
				if e.GetTo() != "" {
					k += ":" + e.GetTo()
				}
				kinds = append(kinds, k)
			}
			if got, want := strings.Join(kinds, ","), "state:queued,state:assigned,state:running,prompt,usage,text,answer,state:finished"; got != want {
				t.Errorf("events\n got %s\nwant %s", got, want)
			}

			var list agentv1.ListRunsResponse
			decode(t, loopback(t, h, http.MethodGet, "/v1/agents/runs?states=finished&states=lost", ""), &list)
			if n := len(list.GetRuns()); n != 3 || list.GetRuns()[0].GetId() != ask.GetRunId() {
				t.Errorf("finished and lost runs, newest first: %v", list.GetRuns())
			}
			// The REST stream of a run starts with a state event that carries the run's id,
			// the same JSON as every other message of the stream; Ask's events have none.
			for _, e := range ask.GetEvents() {
				if e.GetKind() == "state" {
					t.Errorf("ask returned a state event: %v", e)
				}
			}
			sse := string(loopback(t, h, http.MethodPost, "/v1/agents/ollama/runs", `{"prompt":"Say hello."}`).body)
			first, _, _ := strings.Cut(sse, "\n\n")
			var msg struct {
				Event struct {
					Kind  string `json:"kind"`
					State struct {
						State, Phase, Model string
					} `json:"state"`
				} `json:"event"`
				RunID string `json:"run_id"`
			}
			if !strings.HasPrefix(first, "event: message\ndata: ") {
				t.Fatalf("the first SSE event is %q", first)
			}
			decodeJSON(t, []byte(strings.TrimPrefix(first, "event: message\ndata: ")), &msg)
			if msg.Event.Kind != "state" || msg.RunID == "" || msg.Event.State.State != "running" || msg.Event.State.Phase != "starting" || msg.Event.State.Model != "m1" {
				t.Errorf("the first SSE event: %s", first)
			}
			// A local run the agent refuses (mistral is off) keeps its HTTP status: no state
			// line is written before the refusal, so the answer is a plain problem, not a 200.
			if r := loopback(t, h, http.MethodPost, "/v1/agents/mistral/runs", `{"prompt":"x"}`); r.code != http.StatusBadRequest || strings.Contains(string(r.body), "event:") || strings.Contains(string(r.body), `"state"`) {
				t.Errorf("a refused local run: %d %s", r.code, r.body)
			}
			// MCP agent_run is the collected messages: the first item is the state event.
			mreq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1/mcp",
				strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"agent_run","arguments":{"name":"ollama","prompt":"Say hello."}}}`))
			mreq.RemoteAddr = "127.0.0.1:1234"
			mreq.Header.Set("Content-Type", "application/json")
			mreq.Header.Set("Accept", "application/json, text/event-stream")
			mreq.Header.Set("Ahto-Write", testWriteToken)
			mrec := httptest.NewRecorder()
			h.ServeHTTP(mrec, mreq)
			mbody := mrec.Body.String()
			i, j := strings.Index(mbody, `\"kind\":\"state\"`), strings.Index(mbody, `\"kind\":\"prompt\"`)
			if i < 0 || (j >= 0 && j < i) || !strings.Contains(mbody, "run_id") {
				t.Errorf("agent_run did not put the state event first: %s", mbody)
			}
			if c := loopback(t, h, http.MethodGet, "/v1/agents/runs/nope", "").code; c != http.StatusNotFound {
				t.Errorf("a missing run: %d", c)
			}
			// A remote caller is refused, as for agent_run.
			if c := remote(t, h, http.MethodGet, "/v1/agents/runs", "", "").code; c == http.StatusOK {
				t.Errorf("a remote caller listed runs")
			}
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error", "--lake", filepath.Join(dir, "lake")}); err != nil {
		t.Fatal(err)
	}

	// Shut down, the table is closed: it opens again here.
	st, err = runs.Open(t.Context(), runs.Settings{Path: runsPath}, runs.Options{})
	if err != nil {
		t.Fatalf("the run table stayed held after shutdown: %v", err)
	}
	_ = st.Close()
}

// Any command but serve keeps no run table: the run rpcs answer UNAVAILABLE.
func TestRunsOnlyInServe(t *testing.T) {
	serveSettings(t, nil, func(h http.Handler) {
		if r := loopback(t, h, http.MethodGet, "/v1/agents/runs", ""); r.code != http.StatusServiceUnavailable || !strings.Contains(string(r.body), "ahto serve") {
			t.Errorf("runs outside serve: %d %s", r.code, r.body)
		}
	})
}

// TestRunsPathOutsideLake proves the settings refuse a run table inside lake.dir, which
// the query engine reads, and take one beside it.
func TestRunsPathOutsideLake(t *testing.T) {
	var s Settings
	s.SetDefaults(config.Development)
	s.Lake.Dir = filepath.Join(t.TempDir(), "lake")
	for _, c := range []struct {
		path string
		bad  bool
	}{
		{filepath.Join(s.Lake.Dir, "runs.duckdb"), true},
		{filepath.Join(s.Lake.Dir, "private", "runs", "runs.duckdb"), true},
		{filepath.Join(filepath.Dir(s.Lake.Dir), "runs", "runs.duckdb"), false},
	} {
		s.Runs.Path = c.path
		err := s.Validate()
		if bad := err != nil && strings.Contains(err.Error(), "inside lake.dir"); bad != c.bad {
			t.Errorf("runs.path %s: %v", c.path, err)
		}
	}
}
