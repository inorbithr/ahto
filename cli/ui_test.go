package cli

import (
	"errors"
	"strings"
	"testing"
)

func TestURLDialAddr(t *testing.T) {
	for _, tc := range []struct {
		name, in, want, wantErr string
	}{
		{"with a port", "http://127.0.0.1:8088/mcp", "127.0.0.1:8088", ""},
		{"http without a port", "http://gw.example.com/mcp", "gw.example.com:80", ""},
		{"https without a port", "https://gw.example.com/mcp", "gw.example.com:443", ""},
		{"https with a port", "https://gw.example.com:9443/mcp", "gw.example.com:9443", ""},
		{"ipv6 with a port", "http://[::1]:8088/mcp", "[::1]:8088", ""},
		{"ipv6 without a port", "http://[::1]/mcp", "[::1]:80", ""},
		{"ipv6 https without a port", "https://[2001:db8::1]/mcp", "[2001:db8::1]:443", ""},
		{"no host", "http:///mcp", "", "has no host"},
		{"a path only", "/mcp", "", "has no host"},
		{"empty", "", "", "has no host"},
		{"bad url", "http://127.0.0.1:bad/mcp", "", "is not a URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := urlDialAddr(tc.in)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("urlDialAddr(%q) error = %v, want one with %q", tc.in, err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("urlDialAddr(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
			}
		})
	}
}

func TestListenTarget(t *testing.T) {
	for in, want := range map[string]string{"": "127.0.0.1:8080", ":9000": "127.0.0.1:9000", "0.0.0.0:9000": "127.0.0.1:9000", "10.0.0.5:9000": "10.0.0.5:9000"} {
		if got := listenTarget(in); got != want {
			t.Errorf("listenTarget(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPresentLink(t *testing.T) {
	const link = "http://127.0.0.1:8088/#abc123"
	orig := openBrowser
	t.Cleanup(func() { openBrowser = orig })

	t.Run("print only prints a QR and opens nothing", func(t *testing.T) {
		openBrowser = func(string) error { t.Fatal("opened a browser"); return nil }
		var b strings.Builder
		presentLink(&b, link, true, false)
		if !strings.Contains(b.String(), "scan to sign in") || !strings.ContainsAny(b.String(), "█▀▄") {
			t.Errorf("no QR in %q", b.String())
		}
	})
	t.Run("no QR when stdout is not a terminal", func(t *testing.T) {
		openBrowser = func(string) error { return nil }
		var b strings.Builder
		presentLink(&b, link, false, true)
		if strings.Contains(b.String(), "scan to sign in") || strings.ContainsAny(b.String(), "█▀▄") {
			t.Errorf("QR printed to a non-terminal: %q", b.String())
		}
	})
	t.Run("opens the link", func(t *testing.T) {
		var got string
		openBrowser = func(l string) error { got = l; return nil }
		presentLink(&strings.Builder{}, link, true, true)
		if got != link {
			t.Errorf("opened %q, want %q", got, link)
		}
	})
	t.Run("a failed open is a note, not an error", func(t *testing.T) {
		openBrowser = func(string) error { return errors.New("no xdg-open") }
		var b strings.Builder
		presentLink(&b, link, true, true)
		if !strings.Contains(b.String(), "could not open a browser: no xdg-open") {
			t.Errorf("no note in %q", b.String())
		}
	})
	t.Run("not a terminal means no auto-open", func(t *testing.T) {
		if canOpenBrowser() {
			t.Skip("tests run on a terminal")
		}
	})
}
