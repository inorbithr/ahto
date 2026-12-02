package function

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/third_party/enry"
)

// TestBenchTodoCount measures todo_count over every blob of one tree of a mirror, once in
// wazero and once as plain Go, and logs blobs/s, MB/s and the time of each stage
// (atlas/rfc/0007, Built). It reads the blobs with git.Stream into memory first, so the
// two runs count the same bytes and neither pays for git. It runs only when
// AHTO_FUNCTION_BENCH_GITDIR names a git directory; AHTO_FUNCTION_BENCH_REV picks the
// tree (default HEAD).
//
//	AHTO_FUNCTION_BENCH_GITDIR=<lake>/git/<mirror>.git go test -run TestBenchTodoCount -v ./src/function
func TestBenchTodoCount(t *testing.T) {
	gitDir := os.Getenv("AHTO_FUNCTION_BENCH_GITDIR")
	if gitDir == "" {
		t.Skip("set AHTO_FUNCTION_BENCH_GITDIR to a git directory to run the benchmark")
	}
	rev := os.Getenv("AHTO_FUNCTION_BENCH_REV")
	if rev == "" {
		rev = "HEAD"
	}
	ctx := context.Background()
	var gs git.Settings
	gs.SetDefaults()
	runner, err := git.NewRunner(gs, git.Target{})
	if err != nil {
		t.Fatal(err)
	}

	m := manifest(t, string(mustRead(t, exampleTC+"/"+ManifestFile)), nil)
	limit := int64(m.Input.Match.MaxBytes)

	// The blobs the manifest matches: its languages by extension, at most max_bytes.
	start := time.Now()
	tree, err := runner.Run(ctx, gitDir, nil, "ls-tree", "-r", "--format=%(objecttype) %(objectname) %(objectsize) %(path)", rev)
	if err != nil {
		t.Fatal(err)
	}
	var oids []git.OID
	seen := map[git.OID]bool{}
	sc := bufio.NewScanner(bytes.NewReader(tree))
	for sc.Scan() {
		f := strings.SplitN(sc.Text(), " ", 4)
		if len(f) != 4 || f[0] != "blob" {
			continue
		}
		size, _ := strconv.ParseInt(f[2], 10, 64)
		lang, _ := enry.GetLanguageByExtension(f[3])
		if size > limit || !slices.Contains(m.Input.Match.Language, strings.ToLower(lang)) || seen[git.OID(f[1])] {
			continue
		}
		seen[git.OID(f[1])] = true
		oids = append(oids, git.OID(f[1]))
	}
	stream, err := runner.OpenStream(ctx, gitDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	data := &blobs{m: make(map[string][]byte, len(oids))}
	var total int64
	err = stream.Each(ctx, slices.Values(oids), func(git.ObjectInfo) bool { return true }, func(info git.ObjectInfo, b []byte) error {
		data.m[string(info.OID)] = bytes.Clone(b)
		total += int64(len(b))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	read := time.Since(start)
	mb := float64(total) / (1 << 20)
	t.Logf("tree %s: %d blobs, %.1f MiB, listed and read with git.Stream in %v (%.0f blobs/s)", rev, len(oids), mb, read.Round(time.Millisecond), float64(len(oids))/read.Seconds())

	// Plain Go: the same loop the module runs.
	start = time.Now()
	var todos, fixmes int
	for _, b := range data.m {
		todos += bytes.Count(b, []byte("TODO"))
		fixmes += bytes.Count(b, []byte("FIXME"))
	}
	native := time.Since(start)
	t.Logf("native Go: %v, %.0f blobs/s, %.0f MiB/s, %d TODO, %d FIXME", native.Round(time.Microsecond), float64(len(oids))/native.Seconds(), mb/native.Seconds(), todos, fixmes)

	// wazero: compile once, then one Run over every blob in batches of batch_rows.
	r, err := New(Options{Blobs: data})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close(ctx) }()
	wasm := module(t, exampleTC)
	start = time.Now()
	fn, err := r.Compile(ctx, m, wasm)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fn.Close(ctx) }()
	compiled := time.Since(start)

	ids := make([]string, len(oids))
	for i, o := range oids {
		ids[i] = string(o)
	}
	in := input(t, ids...)
	start = time.Now()
	resp, err := r.Run(ctx, fn, &functionv1.RunRequest{Input: in})
	if err != nil {
		t.Fatal(err)
	}
	ran := time.Since(start)
	if resp.GetError() != nil {
		t.Fatalf("run: %v", resp.GetError())
	}
	var wt, wf int
	for _, row := range rows(t, resp.GetOutput()) {
		for _, kv := range strings.Fields(row) {
			k, v, _ := strings.Cut(kv, "=")
			n, _ := strconv.Atoi(v)
			switch k {
			case "todos":
				wt += n
			case "fixmes":
				wf += n
			}
		}
	}
	if wt != todos || wf != fixmes {
		t.Errorf("wazero counted %d TODO, %d FIXME; native %d, %d", wt, wf, todos, fixmes)
	}
	batches := (len(oids) + m.Limits.BatchRows - 1) / m.Limits.BatchRows
	t.Logf("module: %d bytes (%.1f MB), compiled in %v", len(wasm), float64(len(wasm))/1e6, compiled.Round(time.Millisecond))
	t.Logf("wazero: %v for %d batches of %d rows, %.0f blobs/s, %.0f MiB/s, %.1fx native", ran.Round(time.Millisecond), batches, m.Limits.BatchRows, float64(len(oids))/ran.Seconds(), mb/ran.Seconds(), ran.Seconds()/native.Seconds())

	// The fixed cost of one batch: a fresh instance, _initialize, one call, nothing read.
	probe := manifest(t, probeManifest, func(m *Manifest) { m.Limits.BatchRows = 1 })
	pf := compile(t, r, probe, "./testdata/probe")
	const n = 200
	small := make([]string, n)
	for i := range small {
		small[i] = strconv.Itoa(i)
	}
	start = time.Now()
	resp, err = r.Run(ctx, pf, &functionv1.RunRequest{Input: input(t, small...)})
	if err != nil || resp.GetError() != nil {
		t.Fatalf("probe: %v %v", err, resp.GetError())
	}
	t.Logf("overhead: %v per batch of one row (%d batches)", (time.Since(start) / n).Round(time.Microsecond), n)
}

func mustRead(tb testing.TB, path string) []byte {
	tb.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // a test reads its own fixtures
	if err != nil {
		tb.Fatal(err)
	}
	return b
}
