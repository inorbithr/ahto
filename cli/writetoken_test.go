package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/lake/lakedir"
)

// ahto write-token prints the token a loopback gateway without identity requires, from the
// same order the gateway resolves it in, so a client registered with it may write: the
// config's value, then $AHTO_WRITE_TOKEN, then the one kept beside the lake, minted once.
// A gateway open to remote callers uses the same minted token (atlas/adr/0071).
func TestWriteTokenCommand(t *testing.T) {
	out, err := runCLI(t, "", "write-token")
	if err != nil || out != testWriteToken+"\n" {
		t.Fatalf("from $AHTO_WRITE_TOKEN: %q, %v", out, err)
	}
	out, err = runCLI(t, "protocol:\n  write_token: from-config\n", "write-token")
	if err != nil || out != "from-config\n" {
		t.Fatalf("from the config: %q, %v", out, err)
	}

	t.Setenv("AHTO_WRITE_TOKEN", "")
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	first, err := runCLI(t, "", "write-token")
	if err != nil || len(strings.TrimSpace(first)) != 64 {
		t.Fatalf("minted: %q, %v", first, err)
	}
	path := lakedir.WriteToken(lakedir.Default())
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("kept at %s: %v, %v", path, fi, err)
	}
	if got := lakedir.ReadWriteToken(lakedir.Default()); got+"\n" != first {
		t.Fatalf("kept %q, printed %q", got, first)
	}
	if again, err := runCLI(t, "", "write-token"); err != nil || again != first {
		t.Fatalf("second run: %q, %v; want %q", again, err, first)
	}
	if out, err := runCLI(t, "protocol:\n  allow_remote: true\n", "write-token"); err != nil || out != first {
		t.Fatalf("allow_remote: %q, %v; want the kept token %q", out, err, first)
	}
}

// A minted write token is never logged: the log says one was created, where it is kept
// and that `ahto write-token` prints it, but never the value (it gates writes, ADR 0027).
func TestMintedWriteTokenIsNotLogged(t *testing.T) {
	t.Setenv("AHTO_WRITE_TOKEN", "")
	var logs bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&logs)
	t.Cleanup(func() { log.Logger = old })

	token, minted := persistedWriteToken()
	if !minted || token == "" {
		t.Fatalf("persistedWriteToken() = %q, %v; want a fresh token", token, minted)
	}
	for _, remote := range []bool{false, true} {
		logs.Reset()
		logWriteTokenMinted(remote)
		out := logs.String()
		if strings.Contains(out, token) {
			t.Fatalf("the log holds the token value: %s", out)
		}
		for _, want := range []string{"created a write token", lakedir.WriteToken(lakedir.Default()), "ahto write-token"} {
			if !strings.Contains(out, want) {
				t.Errorf("remote %v: log %q lacks %q", remote, out, want)
			}
		}
	}
}

// persistedWriteToken keeps the token across a restart (the second call reads it and
// says it minted nothing) in a 0600 file at the default path; with no data dir each call
// mints a fresh in-memory token and writes nothing.
func TestPersistedWriteToken(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	first, minted := persistedWriteToken()
	if first == "" || !minted {
		t.Fatalf("first = %q, %v", first, minted)
	}
	if again, minted := persistedWriteToken(); again != first || minted {
		t.Fatalf("restart = %q, %v; want %q, false", again, minted, first)
	}
	if fi, err := os.Stat(lakedir.DefaultWriteToken()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v, %v", fi, err)
	}

	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "")
	a, am := persistedWriteToken()
	b, bm := persistedWriteToken()
	if lakedir.DefaultWriteToken() != "" || a == "" || a == b || !am || !bm {
		t.Fatalf("no data dir: %q %v / %q %v", a, am, b, bm)
	}
}
