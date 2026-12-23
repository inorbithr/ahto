package bundle

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/filelock"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// lakeRig is a real crawled lake, published by the real Publisher to the fake bucket, and
// a public read server over that bucket. mutate changes what a GET of a key returns.
type lakeRig struct {
	*rig
	src    string
	pub2   ed25519.PublicKey
	public *httptest.Server
	mutate func(key string, body []byte) []byte
	cut    func(key string) bool
	// over replaces what a key serves; a nil body hides the key.
	over map[string][]byte
	dest string
}

func newLakeRig(t *testing.T) *lakeRig {
	t.Helper()
	gittest.RequireGit(t)
	src := gittest.Init(t)
	gittest.Commit(t, src, "README.md", "hello\nworld", "first")
	gittest.Commit(t, src, "sub/a.txt", "a\n", "second")
	gittest.Commit(t, src, "sub/b.txt", "b\n", "third")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, src)

	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Build(l.Dir(), l.Current(), Meta{Name: "demo", AhtoVersion: "test", CrawledAt: time.Now()})
	_ = l.Close()
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t)
	r.dir, r.m = s.Dir, m
	if _, err := r.publisher().Publish(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	lr := &lakeRig{rig: r, src: src, dest: filepath.Join(t.TempDir(), "bundles", "demo")}
	lr.pub2, _, _ = ed25519.GenerateKey(rand.Reader)
	lr.public = httptest.NewServer(http.HandlerFunc(lr.serve))
	t.Cleanup(lr.public.Close)
	return lr
}

func crawlInto(t *testing.T, s lake.Settings, src string) crawl.Result {
	t.Helper()
	l := laketest.OpenWrite(t, s)
	defer func() { _ = l.Close() }()
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (lr *lakeRig) serve(w http.ResponseWriter, req *http.Request) {
	key := strings.TrimPrefix(req.URL.Path, "/")
	body, ok := lr.obj(key)
	if o, set := lr.over[key]; set {
		body, ok = o, o != nil
	}
	if !ok {
		http.NotFound(w, req)
		return
	}
	if lr.mutate != nil {
		body = lr.mutate(key, body)
	}
	if lr.cut != nil && lr.cut(key) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body[:len(body)/2])
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	_, _ = w.Write(body)
}

func (lr *lakeRig) fetcher() *Fetcher {
	return &Fetcher{
		Base: lr.public.URL, Prefix: "crawls", Trusted: []ed25519.PublicKey{lr.pub}, Dest: lr.dest,
		Jobs: 3, Attempts: 2, Sleep: func(time.Duration) {}, Out: &bytes.Buffer{},
	}
}

// sentinel puts a lake-like folder at dest, to prove a refused fetch leaves it alone.
func (lr *lakeRig) sentinel(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(lr.dest, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lr.dest, "mine"), []byte("existing lake"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (lr *lakeRig) untouched(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(lr.dest, "mine"))
	if err != nil || string(b) != "existing lake" {
		t.Fatalf("the existing lake changed: %q %v", b, err)
	}
	ents, _ := os.ReadDir(filepath.Dir(lr.dest))
	var names []string
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".lock") { // the lock file stays, empty
			names = append(names, e.Name())
		}
	}
	if len(names) != 1 {
		t.Fatalf("a refused fetch left files beside the lake: %v", names)
	}
}

func TestFetchInstallsAVerifiedLake(t *testing.T) {
	lr := newLakeRig(t)
	lr.sentinel(t) // an older lake at the place is replaced as a whole
	removed := `[{"repo_id":"r","identity_key":"example.com/o/r","display_name":"example.com/o/r"}]`
	if err := os.WriteFile(filepath.Join(lr.dest, "forgotten.json"), []byte(removed), 0o600); err != nil {
		t.Fatal(err)
	}
	// The older lake holds a repository the bundle does not: its name stays known too.
	own := gittest.Init(t)
	gittest.Commit(t, own, "own.txt", "own\n", "own")
	var before lake.Settings
	before.SetDefaults()
	before.Dir = lr.dest
	ownID := crawlInto(t, before, own).RepoID
	res, err := lr.fetcher().Fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(lr.dest, "forgotten.json")); err != nil || !strings.Contains(string(got), `"example.com/o/r"`) || !strings.Contains(string(got), ownID) {
		t.Fatalf("the list of removed names after an install: %v %q", err, got)
	}
	if res.Files != len(lr.m.Files) || res.Bytes != lr.m.BytesTotal {
		t.Fatalf("result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(lr.dest, "mine")); err == nil {
		t.Fatal("the old lake's file is still there")
	}
	var s lake.Settings
	s.SetDefaults()
	s.Dir = lr.dest
	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if c := l.Verify(); len(c.Problems) != 0 || c.Files == 0 {
		t.Fatalf("installed lake check = %+v", c)
	}
	ents, _ := os.ReadDir(filepath.Dir(lr.dest))
	if len(ents) != 2 { // the lake and the empty lock file
		t.Fatalf("staging or backup left behind: %v", ents)
	}
}

func TestFetchRefusals(t *testing.T) {
	flip := func(b []byte) []byte { c := append([]byte(nil), b...); c[len(c)/2] ^= 0xff; return c }
	for _, tc := range []struct {
		name string
		want string
		set  func(t *testing.T, lr *lakeRig, f *Fetcher)
	}{
		{"bad signature", "signature does not match", func(_ *testing.T, lr *lakeRig, f *Fetcher) {
			f.Trusted = []ed25519.PublicKey{lr.pub2}
		}},
		{"wrong manifest hash", "latest.json says", func(t *testing.T, lr *lakeRig, _ *Fetcher) {
			// A pointer signed by the right key that names a different manifest hash.
			l, err := VerifyLatest([]ed25519.PublicKey{lr.pub}, latestBytes(lr.rig))
			if err != nil {
				t.Fatal(err)
			}
			l.ManifestSHA256 = strings.Repeat("0", 64)
			b, _ := SignLatest(lr.pk, l)
			lr.over = map[string][]byte{"crawls/latest.json": b}
		}},
		{"manifest edited after signing", "signature does not match", func(t *testing.T, lr *lakeRig, _ *Fetcher) {
			body, _ := lr.obj("crawls/run1/manifest.json")
			edited := strings.Replace(string(body), `"demo"`, `"evil"`, 1)
			l, _ := VerifyLatest([]ed25519.PublicKey{lr.pub}, latestBytes(lr.rig))
			l.ManifestSHA256 = sha(edited)
			b, _ := SignLatest(lr.pk, l) // the pointer is honest about the edited bytes
			lr.over = map[string][]byte{"crawls/latest.json": b, "crawls/run1/manifest.json": []byte(edited)}
		}},
		{"corrupted object, same size", "sha256", func(_ *testing.T, lr *lakeRig, _ *Fetcher) {
			bad := ObjectKey(dataFile(lr).SHA256)
			lr.mutate = func(k string, b []byte) []byte {
				if k == bad {
					return flip(b)
				}
				return b
			}
		}},
		{"truncated object", "bytes, the manifest says", func(_ *testing.T, lr *lakeRig, _ *Fetcher) {
			bad := ObjectKey(dataFile(lr).SHA256)
			lr.mutate = func(k string, b []byte) []byte {
				if k == bad {
					return b[:len(b)-1]
				}
				return b
			}
		}},
		{"interrupted download", "unexpected EOF", func(_ *testing.T, lr *lakeRig, _ *Fetcher) {
			bad := ObjectKey(dataFile(lr).SHA256)
			lr.cut = func(k string) bool { return k == bad }
		}},
		{"object missing", "HTTP 404", func(_ *testing.T, lr *lakeRig, _ *Fetcher) {
			bad := ObjectKey(dataFile(lr).SHA256)
			lr.over = map[string][]byte{bad: nil}
		}},
		{"unsigned manifest", "bundle", func(_ *testing.T, lr *lakeRig, _ *Fetcher) {
			lr.mutate = func(k string, b []byte) []byte {
				if strings.HasSuffix(k, "manifest.sig") {
					return nil
				}
				return b
			}
		}},
		{"no latest.json", "HTTP 404", func(_ *testing.T, _ *lakeRig, f *Fetcher) { f.Prefix = "nothing-here" }},
		{"no trusted key", "no trusted key", func(_ *testing.T, _ *lakeRig, f *Fetcher) { f.Trusted = nil }},
		{"plain http to a remote host", "must be https", func(_ *testing.T, _ *lakeRig, f *Fetcher) { f.Base = "http://lake.example.com" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lr := newLakeRig(t)
			lr.sentinel(t)
			f := lr.fetcher()
			tc.set(t, lr, f)
			_, err := f.Fetch(t.Context())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one with %q", err, tc.want)
			}
			lr.untouched(t)
		})
	}
}

// The free-space rule is bytes + bytes/10: free exactly at the total or 9 percent over is
// refused, 10 percent over passes, and a zero or negative total skips the check.
func TestCheckSpaceBoundaries(t *testing.T) {
	const total = 1000
	for _, tc := range []struct {
		name  string
		bytes int64
		free  uint64
		ok    bool // does the system report free space
		fail  bool
	}{
		{"free exactly at total", total, 1000, true, true},
		{"free at total plus 9 percent", total, 1090, true, true},
		{"free one under total plus 10 percent", total, 1099, true, true},
		{"free at total plus 10 percent", total, 1100, true, false},
		{"free far above", total, 1 << 40, true, false},
		{"zero total", 0, 0, true, false},
		{"negative total", -5, 0, true, false},
		{"free space not reported", total, 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &Fetcher{Free: func(string) (uint64, bool) { return tc.free, tc.ok }}
			err := f.checkSpace(t.TempDir(), tc.bytes)
			if (err != nil) != tc.fail {
				t.Fatalf("checkSpace(%d) with %d free = %v, want failure %v", tc.bytes, tc.free, err, tc.fail)
			}
		})
	}
}

// A manifest signed by a key other than the trusted (build) key is refused, and nothing is
// installed.
func TestFetchRefusesAWronglySignedManifest(t *testing.T) {
	lr := newLakeRig(t)
	lr.sentinel(t)
	f := lr.fetcher()
	f.Trusted = []ed25519.PublicKey{lr.pub2} // a build key that did not sign this bundle
	_, err := f.Fetch(t.Context())
	if err == nil || !strings.Contains(err.Error(), "signature does not match") {
		t.Fatalf("error = %v, want a refusal naming the signature", err)
	}
	lr.untouched(t)
}

// A volume with too little room is refused before the first object is requested; a system
// that does not report free space goes on.
func TestFetchChecksFreeSpace(t *testing.T) {
	lr := newLakeRig(t)
	lr.sentinel(t)
	var objects atomic.Int32
	lr.mutate = func(k string, b []byte) []byte {
		if strings.HasPrefix(k, "objects/") {
			objects.Add(1)
		}
		return b
	}
	f := lr.fetcher()
	f.Free = func(string) (uint64, bool) { return uint64(lr.m.BytesTotal) - 1, true }
	_, err := f.Fetch(t.Context())
	if err == nil || !strings.Contains(err.Error(), "not enough free disk space") {
		t.Fatalf("error = %v", err)
	}
	if n := objects.Load(); n != 0 {
		t.Errorf("%d objects were requested before the refusal", n)
	}
	lr.untouched(t)

	f.Free = func(string) (uint64, bool) { return 0, false }
	if _, err := f.Fetch(t.Context()); err != nil {
		t.Fatalf("a system with no free-space report: %v", err)
	}
}

func TestFetchStopsWhenCancelled(t *testing.T) {
	lr := newLakeRig(t)
	lr.sentinel(t)
	ctx, cancel := context.WithCancel(t.Context())
	lr.mutate = func(k string, b []byte) []byte {
		if strings.HasPrefix(k, "objects/") {
			cancel()
		}
		return b
	}
	if _, err := lr.fetcher().Fetch(ctx); err == nil {
		t.Fatal("want an error")
	}
	lr.untouched(t)
}

func TestFetchRetriesATransientError(t *testing.T) {
	lr := newLakeRig(t)
	bad := ObjectKey(dataFile(lr).SHA256)
	hits := 0
	lr.mutate = func(k string, b []byte) []byte {
		if k == bad {
			hits++
			if hits == 1 {
				return b[:1]
			}
		}
		return b
	}
	if _, err := lr.fetcher().Fetch(t.Context()); err == nil {
		// A short body is a bad object and is retried once, as the RFC says.
		if hits < 2 {
			t.Fatalf("object requested %d times", hits)
		}
		return
	}
	t.Fatal("a body that is right on the second try should install")
}

func TestParseManifestRefusals(t *testing.T) {
	lr := newLakeRig(t)
	good := lr.m
	for name, edit := range map[string]func(m *Manifest){
		"path leaves the lake":  func(m *Manifest) { m.Files[0].Path = "../outside"; m.LakeManifest = m.Files[0].Path },
		"absolute path":         func(m *Manifest) { m.Files[0].Path = "/etc/passwd"; m.LakeManifest = m.Files[0].Path },
		"newer schema":          func(m *Manifest) { m.StorageSchemaVersion = lake.SchemaVersion + 1 },
		"newer format":          func(m *Manifest) { m.LakeFormat = lake.Format + 1 },
		"newer v":               func(m *Manifest) { m.V = V + 1 },
		"wrong kind":            func(m *Manifest) { m.Kind = "other" },
		"short hash":            func(m *Manifest) { m.Files[0].SHA256 = "abc" },
		"sizes do not add up":   func(m *Manifest) { m.BytesTotal++ },
		"lake manifest missing": func(m *Manifest) { m.LakeManifest = "manifest/none.json" },
	} {
		m := good
		m.Files = append([]File(nil), good.Files...)
		edit(&m)
		b, _ := m.Encode()
		if _, err := ParseManifest(b); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	b, _ := good.Encode()
	if _, err := ParseManifest(b); err != nil {
		t.Fatal(err)
	}
}

// The real test of RFC 0044's open question: after a download, a crawl of the same
// repository adds only the commits the download does not have.
func TestIncrementalCrawlAfterFetch(t *testing.T) {
	lr := newLakeRig(t)
	if _, err := lr.fetcher().Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	gittest.Commit(t, lr.src, "sub/c.txt", "c\n", "fourth")
	gittest.Commit(t, lr.src, "README.md", "changed\n", "fifth")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = lr.dest
	res := crawlInto(t, s, lr.src)
	if res.NewCommits != 2 {
		t.Fatalf("crawl after fetch added %d commits, want 2: %+v", res.NewCommits, res)
	}
	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	commits, err := lake.ReadTable[lake.CommitRow](l, lake.TableCommits)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 5 {
		t.Fatalf("lake holds %d commits, want 5", len(commits))
	}
	if c := l.Verify(); len(c.Problems) != 0 {
		t.Fatalf("lake after the crawl: %v", c.Problems)
	}
}

func dataFile(lr *lakeRig) File {
	for _, f := range lr.m.Files {
		if strings.HasPrefix(f.Path, "data/") && f.Bytes > 8 {
			return f
		}
	}
	panic("no data file")
}

func sha(s string) string {
	return strings.TrimSpace(digestHex([]byte(s)))
}

func digestHex(b []byte) string { return digest.Hex(digest.Full, b) }

// A redirect to plain http on a remote host would bypass the loopback-only http rule, so
// the client refuses it.
func TestFetchRefusesARedirectToRemoteHTTP(t *testing.T) {
	lr := newLakeRig(t)
	hops := 0
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hops++
		http.Redirect(w, r, "http://example.com/"+strings.TrimPrefix(r.URL.Path, "/"), http.StatusFound)
	}))
	defer redir.Close()
	f := lr.fetcher()
	f.Base = redir.URL
	lr.sentinel(t)
	_, err := f.Fetch(t.Context())
	if err == nil || !strings.Contains(err.Error(), "refusing a redirect") {
		t.Fatalf("error = %v, want a refused redirect", err)
	}
	if hops == 0 {
		t.Fatal("the redirecting server was never asked")
	}
	lr.untouched(t)
}

// While another fetch holds the destination's lock, a second fetch asks for nothing and
// waits; when its context ends it says another fetch is running and leaves the
// destination alone. Once the lock is released it goes on and installs.
func TestFetchWaitsForTheDestinationLock(t *testing.T) {
	lr := newLakeRig(t)
	lr.sentinel(t)
	var hits atomic.Int64
	lr.mutate = func(_ string, body []byte) []byte { hits.Add(1); return body }
	lf, err := os.OpenFile(filepath.Join(filepath.Dir(lr.dest), ".fetch-"+filepath.Base(lr.dest)+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lf.Close() }()
	if err := filelock.Lock(t.Context(), lf, time.Second); err != nil {
		t.Fatal(err)
	}

	// Gives up while the lock is held: the error names the lock, nothing was requested.
	f := lr.fetcher()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err = f.Fetch(ctx)
	if err == nil || !strings.Contains(err.Error(), "another fetch into") || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want one saying another fetch is running, caused by the deadline", err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("%d requests were made while the destination was locked", n)
	}
	lr.untouched(t)

	// Waits while the lock is held, goes on when it is released.
	done := make(chan error, 1)
	go func() {
		_, err := f.Fetch(t.Context())
		done <- err
	}()
	time.Sleep(500 * time.Millisecond)
	if n := hits.Load(); n != 0 {
		t.Fatalf("%d requests were made while the destination was locked", n)
	}
	if err := lf.Close(); err != nil { // closing releases the lock
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(lr.dest, "mine")); err == nil {
		t.Fatal("the old lake is still in place after the fetch")
	}
}

// With the one-step swap unavailable, install moves the old lake aside, puts the new one
// in place and removes the old one.
func TestInstallFallbackMovesTheOldLakeAside(t *testing.T) {
	stage, dest := installRig(t)
	old := swapDirs
	swapDirs = func(string, string) error { return errors.New("no swap here") }
	t.Cleanup(func() { swapDirs = old })
	if err := install(t.Context(), stage, dest); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "f")); err != nil || string(b) != "new" {
		t.Fatalf("dest holds %q, %v; want the new lake", b, err)
	}
	if ents, _ := os.ReadDir(filepath.Dir(dest)); len(ents) != 1 {
		t.Fatalf("leftovers beside the lake: %v", ents)
	}
}

// If the second rename fails, the old lake is put back whole and the staged one stays.
func TestInstallFallbackRestoresTheOldLake(t *testing.T) {
	stage, dest := installRig(t)
	oldSwap, oldRename := swapDirs, rename
	swapDirs = func(string, string) error { return errors.New("no swap here") }
	rename = func(from, to string) error {
		if from == stage {
			return errors.New("disk said no")
		}
		return os.Rename(from, to)
	}
	t.Cleanup(func() { swapDirs, rename = oldSwap, oldRename })
	if err := install(t.Context(), stage, dest); err == nil || !strings.Contains(err.Error(), "disk said no") {
		t.Fatalf("error = %v, want the rename failure", err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "f")); err != nil || string(b) != "old" {
		t.Fatalf("dest holds %q, %v; want the old lake back", b, err)
	}
	if _, err := os.Stat(filepath.Join(stage, "f")); err != nil {
		t.Fatalf("the staged lake is gone: %v", err)
	}
	if ents, _ := os.ReadDir(filepath.Dir(dest)); len(ents) != 2 { // dest and stage only
		t.Fatalf("leftovers beside the lake: %v", ents)
	}
}

func installRig(t *testing.T) (stage, dest string) {
	t.Helper()
	parent := t.TempDir()
	stage, dest = filepath.Join(parent, "stage"), filepath.Join(parent, "demo")
	for dir, body := range map[string]string{stage: "new", dest: "old"} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return stage, dest
}

// Two fetches into one destination run one after the other: both succeed, and the
// destination is a whole, verified lake at the end and never a mix.
func TestConcurrentFetchesDoNotInterleave(t *testing.T) {
	lr := newLakeRig(t)
	lr.sentinel(t)
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := lr.fetcher().Fetch(t.Context())
			errs <- err
		}()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	ents, _ := os.ReadDir(filepath.Dir(lr.dest))
	for _, e := range ents {
		if e.Name() != filepath.Base(lr.dest) && !strings.HasSuffix(e.Name(), ".lock") {
			t.Fatalf("leftover beside the lake: %s", e.Name())
		}
	}
	s := lake.Settings{}
	s.SetDefaults()
	s.Dir = lr.dest
	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if c := l.Verify(); len(c.Problems) > 0 {
		t.Fatalf("the lake does not verify: %v", c.Problems)
	}
}

// Preview reads and verifies the same documents Fetch starts with and requests no object.
func TestPreviewReportsTheManifestAndRequestsNoObject(t *testing.T) {
	lr := newLakeRig(t)
	var keys []string
	lr.mutate = func(key string, b []byte) []byte { keys = append(keys, key); return b }
	res, err := lr.fetcher().Preview(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != len(lr.m.Files) || res.Bytes != lr.m.BytesTotal || res.Manifest.Name != "demo" || res.Latest.ID != "run1" {
		t.Fatalf("preview = %+v", res)
	}
	want := []string{"crawls/latest.json", "crawls/run1/manifest.json", "crawls/run1/manifest.sig"}
	if strings.Join(keys, " ") != strings.Join(want, " ") {
		t.Fatalf("preview requested %v, want %v", keys, want)
	}
	if _, err := os.Stat(lr.dest); err == nil {
		t.Fatal("preview created the destination")
	}

	f := lr.fetcher()
	f.Trusted = []ed25519.PublicKey{lr.pub2}
	if _, err := f.Preview(t.Context()); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Errorf("wrong key: error = %v, want a signature refusal", err)
	}
	f.Trusted = nil
	if _, err := f.Preview(t.Context()); err == nil || !strings.Contains(err.Error(), "no trusted key") {
		t.Errorf("no key: error = %v", err)
	}
}

func TestFetchPinnedToThePreviewedManifest(t *testing.T) {
	lr := newLakeRig(t)
	pre, err := lr.fetcher().Preview(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	moved := lr.fetcher()
	moved.Pin = sha("a manifest the user was not shown") // latest.json now points elsewhere
	if _, err := moved.Fetch(t.Context()); err == nil || !strings.Contains(err.Error(), "moved") {
		t.Fatalf("error = %v, want a refusal that latest moved", err)
	}
	if _, err := os.Lstat(lr.dest); err == nil {
		t.Fatal("a refused pin left a lake behind")
	}

	f := lr.fetcher()
	f.Pin = pre.Latest.ManifestSHA256
	if _, err := f.Fetch(t.Context()); err != nil {
		t.Fatalf("a matching pin: %v", err)
	}
	if _, err := os.Lstat(lr.dest); err != nil {
		t.Fatal("a matching pin installed nothing")
	}
}
