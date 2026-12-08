package cli

import (
	"context"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
)

func TestPhoneOrigin(t *testing.T) {
	listed := []string{"http://lan.example:8088", "https://ahto.example", "https://other.example"}
	for _, tc := range []struct {
		name, url, want, wantErr string
		origins                  []string
	}{
		{"the first https origin", "", "https://ahto.example", "", listed},
		{"--url, listed", "https://other.example/", "https://other.example", "", listed},
		{"--url, not listed", "https://evil.example", "", "not an https origin listed", listed},
		{"--url, plain http", "http://lan.example:8088", "", "not an https origin listed", listed},
		{"no https origin", "", "", "no https origin in protocol.origins", []string{"http://lan.example:8088"}},
		{"no origin", "", "", "no https origin in protocol.origins", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := phoneOrigin(tc.origins, tc.url)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want one with %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestPrintQR(t *testing.T) {
	link := phoneLink("https://ahto.example", strings.Repeat("a", 43))
	if link != "https://ahto.example/#invite="+strings.Repeat("a", 43) {
		t.Fatalf("link %q", link)
	}
	var b strings.Builder
	if err := printQR(&b, link); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	// 70 bytes fit version 5 (37 modules) at level M; a quiet zone of 4 on each side, two rows to a line.
	if len(lines) < 20 || len(lines) > 30 {
		t.Fatalf("%d lines", len(lines))
	}
	for _, l := range lines {
		if n := len([]rune(l)); n != len([]rune(lines[0])) || n < 40 {
			t.Fatalf("ragged or narrow line of %d runes", n)
		}
	}
	if !strings.ContainsAny(b.String(), "█▀▄") {
		t.Fatal("no ink")
	}
}

// Without a terminal, nothing is minted and nothing is printed: the QR is a secret.
func TestUIPhoneNeedsTerminalAndOrigin(t *testing.T) {
	orig := stdoutTTY
	t.Cleanup(func() { stdoutTTY = orig })
	run := func(origins []string, tty bool) error {
		stdoutTTY = func() bool { return tty }
		var cfg Settings
		cfg.Protocol.Origins = origins
		cmd := UICommand()
		cmd.Writer = &strings.Builder{}
		root := &ucli.Command{Name: "ahto", Writer: &strings.Builder{}, Commands: []*ucli.Command{cmd}}
		ctx := config.WithContext(context.Background(), cfg)
		// A closed port: reaching it would be a different error than the ones tested.
		return root.Run(ctx, []string{"ahto", "ui", "--phone", "--listen", "127.0.0.1:1"})
	}
	if err := run(nil, true); err == nil || !strings.Contains(err.Error(), "no https origin") {
		t.Errorf("no origin: %v", err)
	}
	if err := run([]string{"https://ahto.example"}, false); err == nil || !strings.Contains(err.Error(), "not a terminal") {
		t.Errorf("no terminal: %v", err)
	}
}
