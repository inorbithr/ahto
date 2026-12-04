package source

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/syncer"
)

// deliver posts a GitHub delivery to the webhook route, signed with secret unless sig is
// set, and returns the status and the answer.
func (f *fixtureServer) deliver(t *testing.T, method, event, sig string, secret, body []byte) (int, hookAnswer, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, f.url+hookPath, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if sig == "" && secret != nil {
		m := hmac.New(sha256.New, secret)
		m.Write(body)
		sig = "sha256=" + hex.EncodeToString(m.Sum(nil))
	}
	if sig != "" {
		req.Header.Set("X-Hub-Signature-256", sig)
	}
	req.Header.Set("X-GitHub-Event", event)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var a hookAnswer
	_ = json.Unmarshal(b, &a)
	return resp.StatusCode, a, b
}

// TestHook drives the GitHub webhook route: off without a secret, then signatures,
// events, a repository the lake does not hold and one it does.
func TestHook(t *testing.T) {
	t.Parallel()
	w := fixture(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)

	off := serveSettings(t, w, s)
	if code, _, _ := off.deliver(t, http.MethodPost, "push", "", []byte("x"), []byte(`{}`)); code != http.StatusNotFound {
		t.Fatalf("the route without a secret answered %d, want 404", code)
	}

	secret := []byte("a test secret")
	s.Webhook.SecretFile = filepath.Join(t.TempDir(), "hook.secret")
	if err := os.WriteFile(s.Webhook.SecretFile, append(secret, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	f := serveSettings(t, w, s)

	push := func(cloneURL string) []byte {
		b, _ := json.Marshal(map[string]any{"ref": "refs/heads/main", "repository": map[string]string{"full_name": "x/y", "clone_url": cloneURL}})
		return b
	}
	for name, c := range map[string]struct {
		method, event, sig string
		secret, body       []byte
		code               int
		status             string
	}{
		"get":           {http.MethodGet, "push", "", secret, nil, http.StatusMethodNotAllowed, ""},
		"unsigned":      {http.MethodPost, "push", "", nil, push("https://github.com/x/y"), http.StatusUnauthorized, ""},
		"wrong secret":  {http.MethodPost, "push", "", []byte("other"), push("https://github.com/x/y"), http.StatusUnauthorized, ""},
		"not hex":       {http.MethodPost, "push", "sha256=zz", nil, push("https://github.com/x/y"), http.StatusUnauthorized, ""},
		"ping":          {http.MethodPost, "ping", "", secret, []byte(`{"zen":"hi"}`), http.StatusOK, "ignored"},
		"not held":      {http.MethodPost, "push", "", secret, push("https://github.com/x/y"), http.StatusOK, "ignored"},
		"no repository": {http.MethodPost, "release", "", secret, []byte(`{"action":"published"}`), http.StatusBadRequest, ""},
	} {
		code, a, b := f.deliver(t, c.method, c.event, c.sig, c.secret, c.body)
		if code != c.code || a.Status != c.status {
			t.Errorf("%s: %d %s, want %d %q", name, code, b, c.code, c.status)
		}
	}

	code, a, b := f.deliver(t, http.MethodPost, "push", "", secret, push("file://"+w))
	if code != http.StatusAccepted || a.Status != "queued" || a.Job == "" {
		t.Fatalf("a push for the crawled folder: %d %s", code, b)
	}
	j := f.waitJob(t, a.Job)
	if j.GetTrigger() != syncer.TriggerWebhook || j.GetState() != syncer.StateDone {
		t.Fatalf("the webhook's job finished as %v", j)
	}

	// A secret file that is set and empty, or missing, stops the server from starting.
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{empty, filepath.Join(t.TempDir(), "missing")} {
		bad := s
		bad.Webhook.SecretFile = p
		if srv, err := New(bad, "test", zerolog.Nop()); err == nil || !strings.Contains(err.Error(), "lake.webhook.secret_file") {
			if srv != nil {
				_ = srv.Close()
			}
			t.Errorf("secret file %s: err = %v", filepath.Base(p), err)
		}
	}
}
