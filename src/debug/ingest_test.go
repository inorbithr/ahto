package debug

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
)

// remotePost sends one OTLP trace as a remote client would: a DNS Host and, when auth is
// not empty, an Authorization header.
func remotePost(t *testing.T, base, path, auth string) int {
	t.Helper()
	h := []string{"Host", "ahto.example:4318"}
	if auth != "" {
		h = append(h, "Authorization", auth)
	}
	code, _ := post(t, base+path, "application/json", []byte(traceJSON), false, h...)
	return code
}

// TestRemoteIngest: a remote sender is refused by default (the loopback receiver), accepted
// by the ingest with the right token, refused with a wrong or missing one, the ingest has
// write routes only, and what it took reads back through the (loopback) debug service.
func TestRemoteIngest(t *testing.T) {
	st := openStore(t)
	loop := httptest.NewServer(st.Handler())
	t.Cleanup(loop.Close)
	if code := remotePost(t, loop.URL, "/v1/traces", "Bearer s3cret-token-0123456"); code != http.StatusForbidden {
		t.Fatalf("default receiver, remote Host: %d", code)
	}
	hs := httptest.NewServer(st.IngestHandler("s3cret-token-0123456", nil))
	t.Cleanup(hs.Close)
	for name, auth := range map[string]string{"none": "", "wrong": "Bearer nope", "scheme": "Basic s3cret-token-0123456"} {
		if code := remotePost(t, hs.URL, "/v1/traces", auth); code != http.StatusUnauthorized {
			t.Fatalf("%s credential: %d", name, code)
		}
	}
	if code := remotePost(t, hs.URL, "/v1/traces", "Bearer s3cret-token-0123456"); code != http.StatusOK {
		t.Fatalf("right token: %d", code)
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, hs.URL+"/v1/probes?service=shop&version=v1", nil)
	req.Header.Set("Authorization", "Bearer s3cret-token-0123456")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode == http.StatusOK {
		t.Fatal("the ingest answered a read")
	}
	found, err := NewServer(st, nil, nil).FindTraces(t.Context(), &debugv1.FindTracesRequest{})
	if err != nil || len(found.GetTraces()) != 1 {
		t.Fatalf("stored %v %v", found, err)
	}
}

func TestIngestSettings(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "token")
	if err := os.WriteFile(file, []byte("  filetoken-0123456789\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INGEST_TEST_TOKEN", "envtoken-0123456789")
	for name, c := range map[string]struct {
		in   Ingest
		want string // the token, or "" for an invalid setting
	}{
		"off":         {Ingest{}, "-"},
		"file":        {Ingest{Listen: "0.0.0.0:4318", TokenFile: file}, "filetoken-0123456789"},
		"env":         {Ingest{Listen: "0.0.0.0:4318", TokenEnv: "INGEST_TEST_TOKEN"}, "envtoken-0123456789"},
		"no token":    {Ingest{Listen: "0.0.0.0:4318"}, ""},
		"both":        {Ingest{Listen: ":4318", TokenFile: file, TokenEnv: "X"}, ""},
		"token alone": {Ingest{TokenEnv: "X"}, ""},
		"bad addr":    {Ingest{Listen: "4318", TokenFile: file}, ""},
	} {
		err := c.in.validate()
		if c.want == "" {
			if err == nil {
				t.Errorf("%s: accepted", name)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if c.want == "-" {
			continue
		}
		if tok, err := c.in.Token(); err != nil || tok != c.want {
			t.Errorf("%s: token %q %v", name, tok, err)
		}
	}
	if _, err := (Ingest{Listen: "127.0.0.1:0", TokenEnv: "INGEST_TEST_UNSET"}).Token(); err == nil {
		t.Error("an empty variable gave a token")
	}
	// A short token is refused, and the error names where it came from, never the value.
	t.Setenv("INGEST_TEST_SHORT", "short-secret")
	_, err := (Ingest{Listen: "127.0.0.1:0", TokenEnv: "INGEST_TEST_SHORT"}).Token()
	if err == nil || !strings.Contains(err.Error(), "INGEST_TEST_SHORT") || strings.Contains(err.Error(), "short-secret") {
		t.Errorf("short token: %v", err)
	}
	if err := os.WriteFile(file+"-short", []byte("tiny\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Ingest{Listen: "127.0.0.1:0", TokenFile: file + "-short"}).Token(); err == nil || strings.Contains(err.Error(), "tiny") {
		t.Errorf("short token file: %v", err)
	}
	st := openStore(t)
	addr, err := st.ListenIngest(t.Context(), Ingest{Listen: "127.0.0.1:0", TokenFile: file}, "filetoken-0123456789", nil)
	if err != nil {
		t.Fatal(err)
	}
	if code := remotePost(t, "http://"+addr, "/v1/traces", "Bearer filetoken-0123456789"); code != http.StatusOK {
		t.Fatalf("listener: %d", code)
	}
}

// TestIngestRefuses: an oversized body is 413, a gzip body is taken (and a gzip bomb is
// 413 too), and GET or PUT on a write route is refused, even with the right token.
func TestIngestRefuses(t *testing.T) {
	st := openStore(t)
	const tok = "s3cret-token-0123456"
	hs := httptest.NewServer(st.IngestHandler(tok, nil))
	t.Cleanup(hs.Close)
	auth := []string{"Authorization", "Bearer " + tok}
	big := bytes.Repeat([]byte(" "), maxBody+1)
	send := func(body []byte, gz bool, h ...string) int {
		t.Helper()
		code, _ := post(t, hs.URL+"/v1/traces", "application/json", body, gz, append(auth, h...)...)
		return code
	}
	if code := send(big, false); code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: %d", code)
	}
	// The Content-Type is checked before the length: a wrong type over the limit is 415.
	if code, _ := post(t, hs.URL+"/v1/traces", "text/plain", big, false, auth...); code != http.StatusUnsupportedMediaType {
		t.Errorf("oversized body of the wrong type: %d", code)
	}
	if code := send([]byte(traceJSON), true); code != http.StatusOK {
		t.Errorf("gzip body: %d", code)
	}
	if code := send(big, true); code != http.StatusRequestEntityTooLarge {
		t.Errorf("gzip body over the limit when unpacked: %d", code)
	}
	if code := send([]byte("not gzip"), false, "Content-Encoding", "gzip"); code != http.StatusBadRequest {
		t.Errorf("bad gzip: %d", code)
	}
	for _, m := range []string{http.MethodGet, http.MethodPut} {
		req, err := http.NewRequestWithContext(t.Context(), m, hs.URL+"/v1/traces", strings.NewReader(traceJSON))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(auth[0], auth[1])
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s /v1/traces: %d", m, res.StatusCode)
		}
	}
}

// TestIngestCounts: accepted exports and 401s are counted by route (a scan path is "other"),
// and the 401 alert flips once the minute passes the limit and resets in the next minute.
func TestIngestCounts(t *testing.T) {
	st := openStore(t)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	stats := &IngestStats{limit: 3, now: func() time.Time { return now }}
	hs := httptest.NewServer(st.ingestHandler("s3cret-token-0123456", stats, func(tok string) bool { return tok == TokenPrefix+"ok" }))
	t.Cleanup(hs.Close)
	if got := stats.Snapshot(); got != nil {
		t.Fatalf("no request yet, got %+v", got)
	}
	good := "Bearer s3cret-token-0123456"
	if code := remotePost(t, hs.URL, "/v1/traces", good); code != http.StatusOK {
		t.Fatalf("good trace: %d", code)
	}
	for range 2 {
		if code := remotePost(t, hs.URL, "/v1/traces", "Bearer "+TokenPrefix+"ok"); code != http.StatusOK {
			t.Fatalf("sender trace: %d", code)
		}
	}
	for range 3 {
		remotePost(t, hs.URL, "/v1/traces", "Bearer nope")
	}
	remotePost(t, hs.URL, "/wp-login.php", "")
	s := stats.Snapshot()
	if tr := s.Routes["/v1/traces"]; tr.Accepted != 3 || tr.AcceptedShared != 1 || tr.AcceptedSender != 2 || tr.Unauthorized != 3 {
		t.Errorf("traces: %+v", tr)
	}
	if o := s.Routes["other"]; o.Unauthorized != 1 {
		t.Errorf("other: %+v", o)
	}
	if !s.Alerting || s.Unauthorized1m != 4 || s.AlertPerMinute != 3 {
		t.Errorf("alert: %+v", s)
	}
	now = now.Add(2 * time.Minute)
	if s := stats.Snapshot(); s.Alerting || s.Unauthorized1m != 0 {
		t.Errorf("after the minute: %+v", s)
	}
	remotePost(t, hs.URL, "/v1/logs", "")
	if s := stats.Snapshot(); s.Alerting || s.Unauthorized1m != 1 {
		t.Errorf("new minute: %+v", s)
	}
}
