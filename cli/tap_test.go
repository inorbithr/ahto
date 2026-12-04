package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/agenttap"
)

// TestTapRoutes: the provider routes follow each agent's base URL, and every agent whose
// model is on this machine, built-in or custom, gets local/<name>; a remote custom agent
// does not.
func TestTapRoutes(t *testing.T) {
	var s agent.Settings
	s.SetDefaults()
	s.Claude.BaseURL = "https://x"
	s.Custom = map[string]agent.Config{
		"lab":    {BaseURL: "http://localhost:8000/v1"},
		"remote": {BaseURL: "https://x/v1"},
	}
	got := map[string]string{}
	var names []string
	for _, r := range tapRoutes(&s) {
		got[r.Name] = r.Upstream
		names = append(names, r.Name)
	}
	want := map[string]string{
		"anthropic":    "https://x",
		"openai":       agent.OpenAIAPI,
		"codex":        agent.ChatGPTAPI,
		"xai":          agent.XAIAPI + "/v1",
		"local/ollama": s.Ollama.BaseURL,
		"local/lab":    "http://localhost:8000/v1",
	}
	if len(got) != len(want) || len(names) != len(want) {
		t.Fatalf("routes %v, want %v", names, want)
	}
	for n, u := range want {
		if got[n] != u {
			t.Errorf("%s = %q, want %q", n, got[n], u)
		}
	}
	if i, j := slices.Index(names, "local/ollama"), slices.Index(names, "local/lab"); i > j {
		t.Errorf("order %v: built-in agents come before custom ones", names)
	}
	if _, err := agenttap.NewTap(t.Context(), agenttap.NewRing(8), tapRoutes(&s), agenttap.Options{}); err != nil {
		t.Errorf("the tap refuses its own routes: %v", err)
	}
}

// TestTapListen: off answers no tap; on a free loopback port the tap answers its address
// and passes a call through to the agent's local model, recording it; a public address asked for by name
// is an error.
func TestTapListen(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer up.Close()
	var s agent.Settings
	s.SetDefaults()
	s.Ollama.BaseURL = up.URL

	start := func(args ...string) (*agenttap.Tap, func(), error) {
		var (
			tap  *agenttap.Tap
			stop func()
			err  error
		)
		cmd := &ucli.Command{
			Name: "serve",
			Flags: []ucli.Flag{
				&ucli.StringFlag{Name: "tap-listen", Value: agenttap.DefaultListen},
				&ucli.BoolFlag{Name: "tap-bodies"},
				&ucli.BoolFlag{Name: "stdio"},
			},
			Action: func(ctx context.Context, cmd *ucli.Command) error {
				tap, stop, err = tapListen(ctx, cmd, &s)
				return nil
			},
		}
		if rerr := cmd.Run(t.Context(), append([]string{"serve"}, args...)); rerr != nil {
			t.Fatal(rerr)
		}
		return tap, stop, err
	}
	for _, off := range [][]string{{"--tap-listen", "off"}, {"--tap-listen", ""}, {"--stdio"}} {
		if tap, _, err := start(off...); tap != nil || err != nil {
			t.Errorf("%v: tap %v, err %v", off, tap != nil, err)
		}
	}
	if _, _, err := start("--tap-listen", "0.0.0.0:0"); err == nil {
		t.Error("a public address was accepted")
	}

	tap, stop, err := start("--tap-listen", "127.0.0.1:0")
	if err != nil || tap == nil {
		t.Fatalf("tap %v, err %v", tap != nil, err)
	}
	defer stop()
	if tap.Addr() == "" {
		t.Fatal("no address")
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+tap.Addr()+"/tap/local/ollama/v1/chat/completions", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	for deadline := time.Now().Add(5 * time.Second); tap.Ring().Last() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the call was not recorded")
		}
	}
}
