package query_test

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/secscan/secscantest"
)

// scanLake crawls every branch of the checkout w and opens it, with a read of its blobs that counts.
func scanLake(t testing.TB, w string) (*query.Repo, func(git.OID) ([]byte, error), *int) {
	t.Helper()
	l := laketest.TempLake(t)
	in, err := crawl.ResolveInputs(l.Settings(), []string{w})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{Selection: crawl.Selection{AllBranches: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := query.Derive(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	e, err := query.Open(t.Context(), laketest.ReopenRead(t, l))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	r, err := e.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: res.Repository})
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	return r, func(oid git.OID) ([]byte, error) {
		reads++
		return exec.CommandContext(t.Context(), "git", "-C", w, "cat-file", "blob", string(oid)).Output()
	}, &reads
}

// sortedScan is cs with its findings in one order: two hits of one rule on one line have none.
func sortedScan(cs *query.CodeScan) *query.CodeScan {
	slices.SortStableFunc(cs.Findings, func(a, b query.Finding) int {
		return cmp.Or(query.CompareRisk(a, b), strings.Compare(a.Fingerprint, b.Fingerprint))
	})
	return cs
}

// sameScans scans the commits one after another, each from the files of the one before, and checks
// every field against a scan of that commit alone. It gives the scans and how many blobs each read.
func sameScans(t *testing.T, r *query.Repo, read func(git.OID) ([]byte, error), reads *int, commits []string) (scans []*query.CodeScan, whole, kept []int) {
	t.Helper()
	var files *query.CodeFiles
	for i, c := range commits {
		*reads = 0
		want, err := r.ScanCode(t.Context(), git.OID(c), read, nil)
		if err != nil {
			t.Fatal(err)
		}
		whole = append(whole, *reads)
		*reads = 0
		var emitted []query.Finding
		got, next, err := r.ScanCodeFrom(t.Context(), git.OID(c), files, read, func(f query.Finding) error {
			emitted = append(emitted, f)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		kept = append(kept, *reads)
		if len(emitted) != len(got.Findings) {
			t.Errorf("commit %d: %d findings emitted of %d", i, len(emitted), len(got.Findings))
		}
		if !reflect.DeepEqual(sortedScan(got), sortedScan(want)) {
			t.Errorf("commit %d from the files of the one before:\n%+v\nalone:\n%+v", i, got, want)
		}
		scans, files = append(scans, want), next
	}
	return scans, whole, kept
}

// TestScanCodeKeepsNoMoreThanTheBound checks that a scan of files full of counted hits, which have no
// limit in a file, keeps nothing for the next one, and that both answer as a scan of every file.
func TestScanCodeKeepsNoMoreThanTheBound(t *testing.T) {
	w := gittest.Init(t)
	lines := strings.Repeat("unsafe{}\n", 100_000)
	for _, name := range []string{"a.rs", "b.rs", "c.rs"} {
		gittest.Commit(t, w, name, lines, name)
	}
	full := gittest.Git(t, w, "rev-parse", "HEAD")
	gittest.Git(t, w, "rm", "-q", "b.rs", "c.rs")
	gittest.Git(t, w, "commit", "-qm", "one left")
	one := gittest.Git(t, w, "rev-parse", "HEAD")
	r, read, _ := scanLake(t, w)
	_, files, err := r.ScanCodeFrom(t.Context(), git.OID(one), nil, read, nil)
	if err != nil || files.Size() < 100_000*136 || files.Size() > query.MaxCodeFilesBytes {
		t.Fatalf("one file: %d bytes kept, %v", files.Size(), err)
	}
	cs, files, err := r.ScanCodeFrom(t.Context(), git.OID(full), files, read, nil)
	if err != nil || files != nil || len(cs.Counted) != 1 || cs.Counted[0].Count != 300_000 {
		t.Errorf("three files: %d bytes kept, %+v, %v", files.Size(), cs, err)
	}
	sameScans(t, r, read, new(int), []string{one, full, one})
}

// TestCodeFilesHoldNoRoomForVendoredFiles checks that what a scan keeps is as small as Size says when
// most files of the commit are vendored: those are not read and not kept.
func TestCodeFilesHoldNoRoomForVendoredFiles(t *testing.T) {
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.go", "package a\n", "first")
	blob := gittest.Git(t, w, "rev-parse", "HEAD:a.go")
	var index strings.Builder
	for i := range 20_000 {
		index.WriteString("100644 " + blob + "\tvendor/p/" + strconv.Itoa(i) + ".go\n")
	}
	cmd := exec.CommandContext(t.Context(), "git", "-C", w, "update-index", "--index-info")
	cmd.Stdin = strings.NewReader(index.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	gittest.Git(t, w, "commit", "-qm", "vendored")
	r, read, _ := scanLake(t, w)
	cs, files, err := r.ScanCodeFrom(t.Context(), git.OID(gittest.Git(t, w, "rev-parse", "HEAD")), nil, read, nil)
	if err != nil || cs.Files != 1 || cs.Skipped != 20_000 {
		t.Fatalf("%+v, %v", cs, err)
	}
	heap := func() int64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}
	with, size := heap(), files.Size()
	runtime.KeepAlive(files)
	files = nil
	if held := with - heap(); held > size+256<<10 {
		t.Errorf("one file kept: %d KB held, Size says %d bytes", held>>10, size)
	}
}

// TestScanCodeStopsAtItsFindings checks that a scan of many files full of findings ends soon after the most it lists, and says so:
// the repository then needs attention and has no A.
func TestScanCodeStopsAtItsFindings(t *testing.T) {
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.py", strings.Repeat("eval(a)\n", 50), "first")
	blob := gittest.Git(t, w, "rev-parse", "HEAD:a.py")
	var index strings.Builder
	for i := range 2 * query.MaxCodeFindings / 50 {
		index.WriteString("100644 " + blob + "\tp/" + strconv.Itoa(i) + ".py\n")
	}
	cmd := exec.CommandContext(t.Context(), "git", "-C", w, "update-index", "--index-info")
	cmd.Stdin = strings.NewReader(index.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	gittest.Git(t, w, "commit", "-qm", "many")
	r, _, _ := scanLake(t, w)
	cs, err := r.ScanCode(t.Context(), git.OID(gittest.Git(t, w, "rev-parse", "HEAD")),
		func(git.OID) ([]byte, error) { return []byte(strings.Repeat("eval(a)\n", 50)), nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(cs.Findings); !cs.Truncated || n < query.MaxCodeFindings || n > query.MaxCodeFindings*5/4 {
		t.Errorf("%d findings, truncated %v; want about %d and true", n, cs.Truncated, query.MaxCodeFindings)
	}
	a, facts := (&query.Analysis{}).WithCode(cs), query.PostureFacts{Feeds: query.FeedSynced}
	p := query.PostureOf(a, facts)
	if p.Grade != "unknown" || !strings.Contains(p.Reason, "stopped at its bound") || p.Status != query.StatusNeedsAttention || p.Driver != query.CheckCode {
		t.Errorf("a scan that was cut: grade %s, %s, %s by %s", p.Grade, p.Reason, p.Status, p.Driver)
	}
	cs.Truncated = false
	whole := query.PostureOf(a, facts)
	if whole.Grade != "A" || !reflect.DeepEqual(whole.Checks[0], p.Checks[0]) {
		t.Errorf("the same scan, whole: grade %s, %s, %+v; want A and %+v", whole.Grade, whole.Reason, whole.Checks[0], p.Checks[0])
	}
}

// TestScanCodeFrom checks that a scan that starts from the files of another commit answers as one
// that reads every file, over what a head can do: edit, rename, delete, a file that turns binary or
// too big, a test that names a key of its folder, a changed review note, a move back to an older
// commit and a rewritten branch.
func TestScanCodeFrom(t *testing.T) {
	fake := secscantest.Fake()
	w := gittest.Init(t)
	call := func(note string) string {
		return "package main\n\nimport \"os/exec\"\n\nfunc run(name string) {\n\t_ = exec.Command(name).Run()" + note + "\n}\n"
	}
	settings := "package config\n\nconst token = \"" + fake["github-pat"] + "\"\n"
	gittest.Commit(t, w, "config/settings.go", settings, "settings")
	gittest.Commit(t, w, "config/copy_test.go", settings, "the same text as a test")
	gittest.Commit(t, w, "cmd/run.go", call(" // ahto-scan: reviewed the name is a constant"), "run")
	gittest.Commit(t, w, "certs/server.pem", fake["private-key"]+"\n", "key")
	gittest.Commit(t, w, "certs/ca.pem", "-----BEGIN CERTIFICATE-----\nMIIDdzCCAl+gAwIBAgIEAgAAuTANBgkqhkiG9w0BAQUFADBaMQswCQYDVQQGEwJJ\n-----END CERTIFICATE-----\n", "certificate")
	gittest.Commit(t, w, "src/lib.rs", "fn f(p: *const u8) -> u8 {\n    unsafe { *p }\n}\n", "unsafe")
	gittest.Commit(t, w, "vendor/example.com/lib/lib.go", settings, "vendored")
	for i := range 20 {
		gittest.Commit(t, w, "lib/f"+strconv.Itoa(i)+".go", "package lib\n\nconst c"+strconv.Itoa(i)+" = 1\n", "file")
	}
	var commits []string
	step := func(c string) int {
		commits = append(commits, c)
		return len(commits) - 1
	}
	head := func() string { return strings.TrimSpace(gittest.Git(t, w, "rev-parse", "HEAD")) }
	first := step(head())
	step(gittest.Commit(t, w, "config/settings.go", settings+"\nvar dbPassword = \""+fake["generic-secret"]+"\"\n", "edit"))
	gittest.Git(t, w, "mv", "config/settings.go", "config/renamed.go")
	gittest.Git(t, w, "commit", "-q", "-m", "rename")
	step(head())
	gittest.Git(t, w, "rm", "-q", "src/lib.rs")
	gittest.Git(t, w, "commit", "-q", "-m", "delete")
	step(head())
	step(gittest.Commit(t, w, "lib/f1.go", "package lib\x00\n"+settings, "binary"))
	big := step(gittest.Commit(t, w, "lib/f2.go", settings+strings.Repeat("// a long line of a generated file\n", 40_000), "too big"))
	named := step(gittest.Commit(t, w, "certs/server_test.go", "package certs\n\nfunc TestKey() { _ = read(\"server.pem\") }\n", "a test names the key"))
	noted := step(gittest.Commit(t, w, "cmd/run.go", call(" // ahto-scan: reviewed checked by the caller"), "another note"))
	step(gittest.Commit(t, w, "cmd/run.go", call(""), "no note"))
	step(commits[first]) // a head that moves back
	gittest.Git(t, w, "checkout", "-q", "--orphan", "rewritten")
	gittest.Git(t, w, "rm", "-q", "--cached", "lib/f3.go")
	rewritten := step(gittest.Commit(t, w, "config/other.go", settings, "a rewritten branch"))

	r, read, reads := scanLake(t, w)
	scans, whole, kept := sameScans(t, r, read, reads, commits)
	for i := range commits {
		if i > first && i != rewritten && kept[i] >= whole[i]/2 {
			t.Errorf("commit %d read %d blobs, a whole scan %d", i, kept[i], whole[i])
		}
	}
	// What must change while the file itself does not, or the test would prove nothing.
	find := func(i int, p, kind string) query.Finding {
		for _, f := range scans[i].Findings {
			if f.Path == p && f.Kind == kind {
				return f
			}
		}
		t.Fatalf("commit %d has no %s in %s: %+v", i, kind, p, scans[i].Findings)
		return query.Finding{}
	}
	if a, b := find(big, "certs/server.pem", "secret").Aside, find(named, "certs/server.pem", "secret").Aside; a != "" || b != filerole.AsideTests {
		t.Errorf("the key is set aside as %q, and once a test names it as %q", a, b)
	}
	if a, b := find(first, "cmd/run.go", "dangerous_call").AsideReason, find(noted, "cmd/run.go", "dangerous_call").AsideReason; a == b || b == "" {
		t.Errorf("the notes are %q and %q", a, b)
	}
}

// TestScanCodeFromFailedRead checks that a blob that could not be read is read again by the next scan.
func TestScanCodeFromFailedRead(t *testing.T) {
	w := gittest.Init(t)
	c := gittest.Commit(t, w, "a.go", "package a\n\nconst token = \""+secscantest.Fake()["github-pat"]+"\"\n", "a")
	r, read, _ := scanLake(t, w)
	cs, files, err := r.ScanCodeFrom(t.Context(), git.OID(c), nil, func(git.OID) ([]byte, error) { return nil, os.ErrNotExist }, nil)
	if err != nil || cs.Skipped != 1 || len(cs.Findings) != 0 {
		t.Fatalf("%+v %v", cs, err)
	}
	if cs, _, err = r.ScanCodeFrom(t.Context(), git.OID(c), files, read, nil); err != nil || cs.Files != 1 || len(cs.Findings) != 1 {
		t.Errorf("after a failed read: %+v %v", cs, err)
	}
	stop := os.ErrClosed
	_, files, _ = r.ScanCodeFrom(t.Context(), git.OID(c), nil, read, nil)
	if _, _, err := r.ScanCodeFrom(t.Context(), git.OID(c), files, read, func(query.Finding) error { return stop }); err != stop { //nolint:errorlint // the error itself comes back
		t.Errorf("an error of emit for a kept file: %v", err)
	}
}

// benchHeads is a clone of the repository AHTO_BENCH_REPO names (a path to a git checkout) with its last n first-parent
// commits, oldest first. The caller is skipped without it.
func benchHeads(t testing.TB, n int) (string, []string) {
	t.Helper()
	src := os.Getenv("AHTO_BENCH_REPO")
	if src == "" {
		t.Skip("AHTO_BENCH_REPO names the repository to read")
	}
	w := filepath.Join(t.TempDir(), "src")
	gittest.Git(t, t.TempDir(), "clone", "-q", "--single-branch", src, w)
	heads := strings.Fields(gittest.Git(t, w, "rev-list", "--first-parent", "-n", strconv.Itoa(n), "HEAD"))
	slices.Reverse(heads)
	return w, heads
}

// TestScanCodeFromHistory is TestScanCodeFrom's check over the last 40 heads of a real repository.
func TestScanCodeFromHistory(t *testing.T) {
	w, heads := benchHeads(t, 40)
	r, read, reads := scanLake(t, w)
	scans, whole, kept := sameScans(t, r, read, reads, heads)
	last := len(heads) - 1
	_, files, err := r.ScanCodeFrom(t.Context(), git.OID(heads[last]), nil, read, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d heads, the last with %d files, %d bytes, %d findings; blobs read by whole scans %v, from the one before %v; kept %d bytes",
		len(heads), scans[last].Files, scans[last].Bytes, len(scans[last].Findings), whole, kept, files.Size())
}

// BenchmarkScanCode scans the head of the repository AHTO_BENCH_REPO names, with its blobs in memory: first reads every
// file, next starts from the files of the head before it.
func BenchmarkScanCode(b *testing.B) {
	w, heads := benchHeads(b, 2)
	r, read, _ := scanLake(b, w)
	blobs := map[git.OID][]byte{}
	fromGit := func(oid git.OID) ([]byte, error) {
		data, ok := blobs[oid]
		if !ok {
			var err error
			if data, err = read(oid); err != nil {
				return nil, err
			}
			blobs[oid] = data
		}
		return data, nil
	}
	_, files, err := r.ScanCodeFrom(b.Context(), git.OID(heads[0]), nil, fromGit, nil)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := r.ScanCode(b.Context(), git.OID(heads[1]), fromGit, nil); err != nil {
		b.Fatal(err)
	}
	b.Run("first", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := r.ScanCode(b.Context(), git.OID(heads[1]), fromGit, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("next", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, _, err := r.ScanCodeFrom(b.Context(), git.OID(heads[1]), files, fromGit, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
}
