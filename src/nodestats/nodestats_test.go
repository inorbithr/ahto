package nodestats

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// instant is a Wait that returns at once.
func instant(context.Context, time.Duration) error { return nil }

func collector(t *testing.T) (*Collector, string) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	lake := filepath.Join(dir, "lake-holder-secret")
	if err := os.MkdirAll(lake, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lake, "a.parquet"), make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	tasks := filepath.Join(dir, "tasks-secret.duckdb")
	if err := os.WriteFile(tasks, make([]byte, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tasks+".wal", make([]byte, 20), 0o600); err != nil {
		t.Fatal(err)
	}
	return &Collector{
		Version: "v1.2.3", Started: time.Now().Add(-time.Hour), Signer: key,
		Paths:         map[string]string{"lake": lake, "tasks": tasks, "runs": filepath.Join(dir, "missing.duckdb")},
		FilesystemDir: lake, Fingerprint: func() (string, error) { return "abc123", nil }, Wait: instant,
	}, dir
}

func snapshot(t *testing.T, c *Collector) (*Document, *Body) {
	t.Helper()
	d, err := c.Snapshot(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Verify(d)
	if err != nil {
		t.Fatal(err)
	}
	return d, b
}

// A snapshot has every field its OS supports and none it does not: nothing is zero for
// "could not measure".
func TestSnapshotFieldsFollowTheOS(t *testing.T) {
	c, _ := collector(t)
	d, b := snapshot(t, c)
	var raw map[string]any
	if err := json.Unmarshal([]byte(d.Body), &raw); err != nil {
		t.Fatal(err)
	}
	has := func(section, field string) bool {
		m, _ := raw[section].(map[string]any)
		_, ok := m[field]
		return ok
	}

	always := [][2]string{{"build", "go_version"}, {"build", "os"}, {"build", "arch"}, {"build", "version"}, {"build", "started_at"},
		{"cpu", "logical"}, {"memory", "go_bytes"}, {"memory", "heap_live_bytes"}, {"disk", "stores"}}
	for _, f := range always {
		if !has(f[0], f[1]) {
			t.Errorf("%s.%s is missing", f[0], f[1])
		}
	}
	unix := runtime.GOOS != "windows" && runtime.GOOS != "plan9" && runtime.GOOS != "js" && runtime.GOOS != "wasip1"
	want := map[[2]string]bool{
		{"cpu", "process_seconds"}:            unix,
		{"cpu", "process_cores"}:              unix,
		{"memory", "peak_rss_bytes"}:          unix,
		{"disk", "filesystem_bytes"}:          unix,
		{"disk", "filesystem_free_bytes"}:     unix,
		{"cpu", "load_1m"}:                    runtime.GOOS == "linux" || runtime.GOOS == "darwin",
		{"memory", "machine_bytes"}:           runtime.GOOS == "linux" || runtime.GOOS == "darwin",
		{"memory", "machine_available_bytes"}: runtime.GOOS == "linux",
	}
	for f, on := range want {
		if has(f[0], f[1]) != on {
			t.Errorf("%s.%s present = %v, want %v on %s", f[0], f[1], !on, on, runtime.GOOS)
		}
	}
	if b.Disk.Stores["lake"] != 4096 || b.Disk.Stores["tasks"] != 120 {
		t.Errorf("store sizes %v, want lake 4096 and tasks 120 with its wal", b.Disk.Stores)
	}
	if _, ok := b.Disk.Stores["runs"]; ok {
		t.Error("a store that is not there has a size")
	}
}

// One changed byte, or a signature made for another purpose, fails the check.
func TestVerifyRejects(t *testing.T) {
	c, _ := collector(t)
	d, _ := snapshot(t, c)

	bad := *d
	bad.Body = strings.Replace(d.Body, `"os":"`, `"os":"x`, 1)
	if _, err := Verify(&bad); err == nil {
		t.Error("a body changed by one byte verifies")
	}

	// The invite's signature domain, over the same body.
	digest := sha256.Sum256(append([]byte("ahto/p2p-invite/v1\n"), d.Body...))
	sig, err := c.Signer.Sign(rand.Reader, digest[:], crypto.Hash(0))
	if err != nil {
		t.Fatal(err)
	}
	other := *d
	other.Signature = base64.StdEncoding.EncodeToString(sig)
	if _, err := Verify(&other); err == nil {
		t.Error("a signature over the invite prefix verifies")
	}

	wrong := *d
	wrong.Schema = "ahto.node.stats/v0"
	if _, err := Verify(&wrong); err == nil {
		t.Error("another schema verifies")
	}
}

func TestWindowIsClamped(t *testing.T) {
	for in, want := range map[int32]int{0: DefaultWindow, -5: MinWindow, 1: 1, 30: 30, 60: 60, 61: MaxWindow, 1 << 30: MaxWindow} {
		if got := Window(in); got != want {
			t.Errorf("Window(%d) = %d, want %d", in, got, want)
		}
	}
}

// A second call during a wait shares that wait: one measurement, one answer.
func TestConcurrentCallsShareOneWait(t *testing.T) {
	c, _ := collector(t)
	var waits atomic.Int32
	release := make(chan struct{})
	c.Wait = func(ctx context.Context, _ time.Duration) error {
		waits.Add(1)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	var wg sync.WaitGroup
	docs := make([]*Document, 3)
	for i := range docs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := c.Snapshot(t.Context(), 10)
			if err != nil {
				t.Error(err)
			}
			docs[i] = d
		}()
	}
	for deadline := time.Now().Add(5 * time.Second); waits.Load() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no call reached the wait")
		}
	}
	time.Sleep(100 * time.Millisecond) // let the others join the flight
	close(release)
	wg.Wait()
	if n := waits.Load(); n != 1 {
		t.Errorf("%d waits for three concurrent calls", n)
	}
	if docs[0] == nil || docs[1] == nil || docs[0].Signature != docs[1].Signature || docs[1].Signature != docs[2].Signature {
		t.Error("the calls did not share one answer")
	}
}

// The body names no path, host, user or address, and the document no network or peer.
func TestNoIdentifyingDetail(t *testing.T) {
	c, dir := collector(t)
	d, _ := snapshot(t, c)
	text := d.Body
	host, _ := os.Hostname()
	user := os.Getenv("USER")
	for _, s := range []string{dir, "lake-holder-secret", "tasks-secret", host, user, "127.0.0.1", "/ip4/", "12D3Koo"} {
		if s != "" && len(s) > 2 && strings.Contains(text, s) {
			t.Errorf("the body contains %q", s)
		}
	}
	for _, s := range []string{os.TempDir(), "/home/", "/Users/"} {
		if strings.Contains(text, s) {
			t.Errorf("the body contains the path %q", s)
		}
	}
	raw, _ := json.Marshal(d)
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for k := range fields {
		switch k {
		case "schema", "body", "fingerprint", "key", "signature":
		default:
			t.Errorf("the document has a %q field", k)
		}
	}
}

// A store whose walk runs out of time is left out and named; the others stay.
func TestSlowStoreIsListed(t *testing.T) {
	c, _ := collector(t)
	d := c.disk(t.Context())
	if len(d.TimedOut) != 0 || d.Stores["lake"] == 0 {
		t.Fatalf("a quick walk: %+v", d)
	}
	c.Limit = time.Nanosecond // every walk is out of time before it starts
	d = c.disk(t.Context())
	if _, ok := d.Stores["lake"]; ok {
		t.Errorf("a store that timed out has a size: %+v", d)
	}
	if strings.Join(d.TimedOut, ",") != "lake" || d.Stores["tasks"] != 120 {
		t.Errorf("timed out %v, tasks %d: want the folder named and the single file still measured", d.TimedOut, d.Stores["tasks"])
	}
}
