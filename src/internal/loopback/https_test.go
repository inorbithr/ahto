package loopback

import (
	"net/url"
	"testing"
)

func TestHTTPSOrLocal(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"https://api.example.com/v1", true},
		{"https://127.0.0.1:8443", true},
		{"http://127.0.0.1:11434/v1", true},
		{"http://localhost:11434", true},
		{"http://[::1]:8080/x", true},
		{"http://api.example.com", false},
		{"http://127.0.0.1@evil.example.test", false},
		{"http://127.0.0.1.example.test", false},
		{"http://10.0.0.1", false},
		{"https://", false},
		{"http:///path", false},
		{"https:///path", false},
		{"ftp://127.0.0.1", false},
		{"ftp://example.com", false},
		{"file:///etc/passwd", false},
	} {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatalf("%s: %v", tc.raw, err)
		}
		if got := HTTPSOrLocal(u); got != tc.want {
			t.Errorf("HTTPSOrLocal(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
