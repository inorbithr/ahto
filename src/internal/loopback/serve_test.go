package loopback

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestServe(t *testing.T) {
	if _, err := Serve(t.Context(), "x-listen", "0.0.0.0:0", http.NotFoundHandler(), 0); err == nil || !strings.Contains(err.Error(), "--x-listen 0.0.0.0:0 is not a loopback") {
		t.Fatalf("every address: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	addr, err := Serve(ctx, "x-listen", "127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	get := func(host string) (int, string) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := get(addr); code != http.StatusOK || body != "ok" {
		t.Errorf("loopback host: %d %q", code, body)
	}
	if code, _ := get("localhost"); code != http.StatusOK {
		t.Errorf("localhost: %d", code)
	}
	if code, _ := get("x.example:80"); code != http.StatusForbidden {
		t.Errorf("a DNS name reached the handler: %d", code)
	}
	cancel()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if code, _ := get(addr); code == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("still serving after ctx ended")
		}
	}
}
