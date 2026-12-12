package hidden

import "testing"

func TestOnPublic(t *testing.T) {
	for _, c := range []struct {
		key, value string
		hidden     bool
	}{
		{"protocol.listen", "127.0.0.1:8080", true},
		{"p2p.listen", "[:4001]", true},
		{"lake.dir", "", true},
		{"p2p.dir", "", true},
		{"tasks.path", "", true},
		{"debug.path", "", true},
		{"runs.path", "", true},
		{"lake.webhook.secret_file", "", true},
		{"tasks.issues.token.env", "GH_TOKEN", true},
		{"tasks.issues.token.command", "gh auth token", true},
		{"debug.ingest.token_file", "", true},
		{"debug.ingest.token_env", "", true},
		{"anything.else", "/var/lib/ahto", true},
		{"anything.else", "[/a, /b]", true},
		{"anything.else", `C:\data`, true},
		{"log.level", "info", false},
		{"public", "true", false},
		{"lake.max_file_rows", "100", false},
		{"adapters.main", "https://a.example/path", false},
	} {
		if got := OnPublic(c.key, c.value) != ""; got != c.hidden {
			t.Errorf("OnPublic(%q, %q) hidden = %v, want %v", c.key, c.value, got, c.hidden)
		}
	}
}
