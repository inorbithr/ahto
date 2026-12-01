package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/lake/lakedir"
)

// ahto write-token prints the token a loopback gateway without identity requires, from the
// same order the gateway resolves it in, so a client registered with it may write: the
// config's value, then $AHTO_WRITE_TOKEN, then the one kept beside the lake, minted once.
// A gateway open to remote callers uses none and it prints nothing.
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
	if out, err := runCLI(t, "protocol:\n  allow_remote: true\n", "write-token"); err != nil || out != "" {
		t.Fatalf("allow_remote: %q, %v", out, err)
	}
}
