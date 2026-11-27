package cli

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/cas/gocacheprog"
)

// `ahto cas gocacheprog` answers the protocol on stdout only: the first line names the
// commands, a put and a get round trip, close ends it, and the stats file has the counts.
// Logs go to stderr, so the protocol stream holds nothing else.
func TestCasGoCacheProg(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ahto.yaml")
	writeConfig(t, cfgPath, "{}\n")
	body := []byte("compiled object")
	oid := sha256.Sum256(body)
	act := sha256.Sum256([]byte("action"))
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	_ = enc.Encode(gocacheprog.Request{ID: 1, Command: "put", ActionID: act[:], OutputID: oid[:], BodySize: int64(len(body))})
	_ = enc.Encode(body)
	_ = enc.Encode(gocacheprog.Request{ID: 2, Command: "close"})

	run := func(in *bytes.Buffer, stats string) (string, string) {
		var out, errOut bytes.Buffer
		cmd := New("test")
		cmd.Reader, cmd.Writer, cmd.ErrWriter = in, &out, &errOut
		args := []string{"ahto", "--config", cfgPath, "--log-level", "info", "cas", "gocacheprog", "--dir", filepath.Join(dir, "store"), "--stats", stats}
		if err := cmd.Run(t.Context(), args); err != nil {
			t.Fatalf("run: %v", err)
		}
		return out.String(), errOut.String()
	}
	stats := filepath.Join(dir, "stats.json")
	out, errOut := run(&in, stats)
	var rs []gocacheprog.Response
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		var r gocacheprog.Response
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("stdout holds a line that is not protocol: %q", sc.Text())
		}
		rs = append(rs, r)
	}
	if len(rs) != 3 || rs[0].KnownCommands == nil || rs[1].ID != 1 && rs[2].ID != 1 {
		t.Fatalf("responses %+v", rs)
	}
	if !strings.Contains(errOut, "gocacheprog done") {
		t.Errorf("stderr %q", errOut)
	}
	if b, err := os.ReadFile(stats); err != nil || !strings.Contains(string(b), `"puts": 1`) {
		t.Errorf("stats %q %v", b, err)
	}

	// A second process on the same directory gets a hit.
	in.Reset()
	_ = enc.Encode(gocacheprog.Request{ID: 1, Command: "get", ActionID: act[:]})
	_ = enc.Encode(gocacheprog.Request{ID: 2, Command: "close"})
	out, _ = run(&in, stats)
	if !strings.Contains(out, `"Size":15`) || strings.Contains(out, `"Miss"`) {
		t.Errorf("get after restart: %q", out)
	}
}

// The command needs a directory.
func TestCasGoCacheProgNeedsDir(t *testing.T) {
	p2pEnv(t)
	t.Setenv(EnvPrefix+"CAS_DIR", "x")
	if err := os.Unsetenv(EnvPrefix + "CAS_DIR"); err != nil { // Setenv first, so the test restores it
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "ahto.yaml")
	writeConfig(t, cfgPath, "{}\n")
	var out, errOut bytes.Buffer
	cmd := New("test")
	cmd.Reader, cmd.Writer, cmd.ErrWriter = strings.NewReader(""), &out, &errOut
	if err := cmd.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error", "cas", "gocacheprog"}); err == nil {
		t.Fatal("ran without --dir")
	}
}
