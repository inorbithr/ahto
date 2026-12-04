package debug

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
)

// remotePost sends one OTLP trace as a remote client would: a DNS Host and, when auth is
// not empty, an Authorization header.
func remotePost(t *testing.T, base, path, auth string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+path, strings.NewReader(traceJSON))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "ahto.example:4318"
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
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
	hs := httptest.NewServer(st.IngestHandler("s3cret-token-0123456"))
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
	st0 := openStore(t)
	if _, err := st0.ListenIngest(t.Context(), Ingest{Listen: "127.0.0.1:0", TokenFile: file + "-short"}); err == nil {
		t.Error("the intake started with a short token")
	}
	st := openStore(t)
	addr, err := st.ListenIngest(t.Context(), Ingest{Listen: "127.0.0.1:0", TokenFile: file})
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
	hs := httptest.NewServer(st.IngestHandler(tok))
	t.Cleanup(hs.Close)
	do := func(method, path, enc string, body []byte) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, hs.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		if enc != "" {
			req.Header.Set("Content-Encoding", enc)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	gz := func(b []byte) []byte {
		var buf bytes.Buffer
		w := gzip.NewWriter(&buf)
		_, _ = w.Write(b)
		_ = w.Close()
		return buf.Bytes()
	}
	if code := do(http.MethodPost, "/v1/traces", "", bytes.Repeat([]byte(" "), maxBody+1)); code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: %d", code)
	}
	if code := do(http.MethodPost, "/v1/traces", "gzip", gz([]byte(traceJSON))); code != http.StatusOK {
		t.Errorf("gzip body: %d", code)
	}
	if code := do(http.MethodPost, "/v1/traces", "gzip", gz(bytes.Repeat([]byte(" "), maxBody+1))); code != http.StatusRequestEntityTooLarge {
		t.Errorf("gzip body over the limit when unpacked: %d", code)
	}
	if code := do(http.MethodPost, "/v1/traces", "gzip", []byte("not gzip")); code != http.StatusBadRequest {
		t.Errorf("bad gzip: %d", code)
	}
	for _, m := range []string{http.MethodGet, http.MethodPut} {
		if code := do(m, "/v1/traces", "", []byte(traceJSON)); code != http.StatusMethodNotAllowed {
			t.Errorf("%s /v1/traces: %d", m, code)
		}
	}
}
