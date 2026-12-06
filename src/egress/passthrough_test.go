package egress

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func passthrough(t *testing.T, up *httptest.Server) *httptest.Server {
	t.Helper()
	p, err := NewPassthrough(t.Context(), up.URL+"/base", up.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	return srv
}

func TestPassthroughKeepsTheClientsCredential(t *testing.T) {
	srv := passthrough(t, upstream(t, nil))
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/messages", strings.NewReader("{}"))
	req.Header.Set("X-Api-Key", "client-key")
	req.Header.Set("Authorization", "Bearer client-token")
	req.Header.Set("Proxy-Authorization", "Basic x")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	h := resp.Header
	if resp.StatusCode != 200 || h.Get("Got-Key") != "client-key" || h.Get("Got-Authorization") != "Bearer client-token" {
		t.Errorf("status %d, key %q, authorization %q", resp.StatusCode, h.Get("Got-Key"), h.Get("Got-Authorization"))
	}
	if h.Get("Got-Proxy-Authorization") != "" || h.Get("Got-Path") != "/base/v1/messages" {
		t.Errorf("proxy authorization %q, path %q", h.Get("Got-Proxy-Authorization"), h.Get("Got-Path"))
	}
}

// TestPassthroughHandsBackPlainBytes: whatever encoding the client asked for, the
// upstream's gzip is undone on the way back, so a tee reads plain bytes.
func TestPassthroughHandsBackPlainBytes(t *testing.T) {
	srv := passthrough(t, upstream(t, nil))
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/gzip", nil)
	req.Header.Set("Accept-Encoding", "br")
	resp, err := (&http.Transport{DisableCompression: true}).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "unzipped" || resp.Header.Get("Content-Encoding") != "" {
		t.Errorf("body %q, encoding %q", body, resp.Header.Get("Content-Encoding"))
	}
}

func TestPassthroughRefusesDotSegments(t *testing.T) {
	srv := passthrough(t, upstream(t, nil))
	resp, err := http.Get(srv.URL + "/v1/%2e%2e/admin") //nolint:noctx // a test
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("status %d", resp.StatusCode)
	}
}

func TestNewPassthroughChecksTheUpstream(t *testing.T) {
	for _, u := range []string{"http://x", "http://10.0.0.1:1", "ftp://127.0.0.1", "https://", "::"} {
		if _, err := NewPassthrough(t.Context(), u, nil); err == nil {
			t.Errorf("%q: no error", u)
		}
	}
	for _, u := range []string{"https://x", "http://127.0.0.1:1/v1", "http://localhost:1", "http://[::1]:1"} {
		p, err := NewPassthrough(t.Context(), u, nil)
		if err != nil {
			t.Errorf("%q: %v", u, err)
			continue
		}
		p.Close()
	}
}
