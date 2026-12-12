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

	token, minted, notKept := persistedWriteToken()
	if !minted || token == "" || notKept != nil {
		t.Fatalf("persistedWriteToken() = %q, %v, %v; want a fresh token", token, minted, notKept)
	}
	for _, remote := range []bool{false, true} {
		logs.Reset()
		logWriteTokenMinted(remote, nil)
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
	first, minted, _ := persistedWriteToken()
	if first == "" || !minted {
		t.Fatalf("first = %q, %v", first, minted)
	}
	if again, minted, _ := persistedWriteToken(); again != first || minted {
		t.Fatalf("restart = %q, %v; want %q, false", again, minted, first)
	}
	if fi, err := os.Stat(lakedir.DefaultWriteToken()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v, %v", fi, err)
	}

	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "")
	a, am, _ := persistedWriteToken()
	b, bm, _ := persistedWriteToken()
	if lakedir.DefaultWriteToken() != "" || a == "" || a == b || !am || !bm {
		t.Fatalf("no data dir: %q %v / %q %v", a, am, b, bm)
	}
}

// A data dir the gateway cannot write: the token lasts the run, the log says it is not kept
// and why (never "kept at"), and `ahto write-token` fails with the reason instead of
// printing a token that would not match the gateway's.
func TestWriteTokenNotKept(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	t.Setenv("AHTO_WRITE_TOKEN", "")
	ro := t.TempDir()
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	t.Setenv("XDG_DATA_HOME", ro)

	token, minted, notKept := persistedWriteToken()
	if token == "" || !minted || notKept == nil || !strings.Contains(notKept.Error(), lakedir.DefaultWriteToken()) {
		t.Fatalf("persistedWriteToken() = %q, %v, %v; want a run-only token and the path it could not write", token, minted, notKept)
	}
	var logs bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&logs)
	t.Cleanup(func() { log.Logger = old })
	logWriteTokenMinted(true, notKept)
	if out := logs.String(); !strings.Contains(out, "not kept") || strings.Contains(out, "kept at") || strings.Contains(out, token) {
		t.Errorf("log: %s", out)
	}
	if out, err := runCLI(t, "protocol:\n  allow_remote: true\n", "write-token"); err == nil || out != "" || !strings.Contains(err.Error(), "not kept") || !strings.Contains(err.Error(), "could not write") {
		t.Errorf("write-token: %q, %v", out, err)
	}
}

// A configured write token shorter than 32 characters gets a warning at start; a long one
// does not, and the token text is never in the log.
func TestShortWriteTokenWarns(t *testing.T) {
	short, long := "hunter2-short", strings.Repeat("k", 40)
	for _, c := range []struct {
		token string
		warn  bool
	}{{short, true}, {strings.Repeat("s", 31), true}, {long, false}, {mintToken(), false}} {
		var logs bytes.Buffer
		old := log.Logger
		log.Logger = zerolog.New(&logs)
		warnShortWriteToken(c.token)
		log.Logger = old
		out := logs.String()
		if got := strings.Contains(out, "shorter than 32 characters"); got != c.warn {
			t.Errorf("token of %d chars: warned %v, want %v (%s)", len(c.token), got, c.warn, out)
		}
		if c.token != "" && strings.Contains(out, c.token) {
			t.Errorf("the log holds the token: %s", out)
		}
	}
}
