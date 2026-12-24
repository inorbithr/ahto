package duck

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/protocol/record"
)

const clearedMethod, keptMethod = "/x.S/Private", "/x.S/Other"

func openAt(t *testing.T, path string) *Table {
	t.Helper()
	tbl, err := Open(t.Context(), path, duckdb.StoreLimits{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tbl.Close() })
	return tbl
}

// oldFile is a closed record file with one answer of each method, as an older ahto left it.
func oldFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "r", "requests.duckdb")
	tbl := openAt(t, path)
	for scope, method := range map[string]string{"private": clearedMethod, "other": keptMethod} {
		if err := tbl.Insert(t.Context(), record.Row{Scope: scope, Method: method, Caller: "c", Print: []byte("p"), State: record.Pending, Epoch: "e"}); err != nil {
			t.Fatal(err)
		}
		if _, err := tbl.Settle(t.Context(), scope, []byte(strings.Repeat("words of "+scope+". ", 40)), true, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := tbl.Close(); err != nil {
		t.Fatal(err)
	}
	if !onDisk(t, path, "words of private") {
		t.Fatal("the old file does not hold the words, so this test shows nothing")
	}
	return path
}

// onDisk is whether the file, or any file beside it, holds the words.
func onDisk(t *testing.T, path, words string) bool {
	t.Helper()
	files, err := filepath.Glob(path + "*")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil && bytes.Contains(b, []byte(words)) {
			return true
		}
	}
	return false
}

func marked(t *testing.T, tbl *Table) (n int) {
	t.Helper()
	if err := tbl.db.QueryRowContext(t.Context(), `SELECT count(*) FROM request_meta WHERE name = ?`, rewrittenName).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func checkCleared(t *testing.T, tbl *Table, path string) {
	t.Helper()
	for scope, answer := range map[string]bool{"private": false, "other": true} {
		if r, found, err := tbl.Get(t.Context(), scope); err != nil || !found || r.State != record.Done || r.HasAnswer != answer {
			t.Errorf("%s: found %v, state %s, answer %v, %v", scope, found, r.State, r.HasAnswer, err)
		}
	}
	if marked(t, tbl) != 1 {
		t.Error("no mark, so every start would write the file again")
	}
	if onDisk(t, path, "words of private") {
		t.Error("the disk still holds the words, with the file open")
	}
	if err := tbl.Close(); err != nil {
		t.Fatal(err)
	}
	if onDisk(t, path, "words of private") || !onDisk(t, path, "words of other") {
		t.Error("after Close the file holds the dropped words, or lost the kept ones")
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v %v, want 0600", fi.Mode(), err)
	}
}

func TestClearMethodsLeavesNoByte(t *testing.T) {
	path := oldFile(t)
	tbl := openAt(t, path)
	secret, err := tbl.Secret(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := tbl.ClearMethods(t.Context(), []string{clearedMethod}); err != nil {
		t.Fatal(err)
	}
	if again, err := tbl.Secret(t.Context()); err != nil || !bytes.Equal(again, secret) {
		t.Errorf("the secret changed: %v", err)
	}
	checkCleared(t, tbl, path)

	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	tbl = openAt(t, path)
	if err := tbl.ClearMethods(t.Context(), []string{clearedMethod}); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) {
		t.Errorf("a start with nothing to drop wrote the file anew (%v)", err)
	}
}

// A rewrite that fails does not stop the start: the table works, and the next start finishes.
func TestClearMethodsAfterAFailedRewrite(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes the folder that stands in the way")
	}
	path := oldFile(t)
	tbl := openAt(t, path)
	block := path + ".compact"
	if err := os.MkdirAll(filepath.Join(block, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(block, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(block, 0o700) })
	if err := tbl.ClearMethods(t.Context(), []string{clearedMethod}); err != nil {
		t.Fatalf("a failed rewrite stopped the start: %v", err)
	}
	if r, found, err := tbl.Get(t.Context(), "private"); err != nil || !found || r.HasAnswer {
		t.Errorf("after the failed rewrite: found %v, answer %v, %v", found, r.HasAnswer, err)
	}
	if marked(t, tbl) != 0 {
		t.Error("the mark is there, so the next start would not try again")
	}
	if err := tbl.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(block, 0o700); err != nil {
		t.Fatal(err)
	}
	tbl = openAt(t, path)
	if err := tbl.ClearMethods(t.Context(), []string{clearedMethod}); err != nil {
		t.Fatal(err)
	}
	checkCleared(t, tbl, path)
}

// At the least memory a node gives this store, DuckDB cannot build the index of a large record
// and gives up the database. The rewrite has more memory for itself, the store has its own limit
// again after it, and where the rewrite fails all the same the record works and keeps the mark.
func TestClearMethodsOutOfMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("fills a large file")
	}
	path := oldFile(t)
	open := func(limit string) *Table {
		t.Helper()
		tbl, err := Open(t.Context(), path, duckdb.StoreLimits{Threads: 2, MemoryLimit: limit})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tbl.Close() })
		return tbl
	}
	tbl := openAt(t, path)
	if _, err := tbl.db.ExecContext(t.Context(), `INSERT INTO request_records (scope, method, caller, fingerprint, state, boot_epoch, created, settled)
		SELECT sha256(i::VARCHAR), '/x.S/Many', 'c', 'p'::BLOB, 'done', 'e', now()::TIMESTAMP, now()::TIMESTAMP FROM range(800000) r(i)`); err != nil {
		t.Fatal(err)
	}
	if err := tbl.Close(); err != nil {
		t.Fatal(err)
	}

	tbl = open("128MiB") // not in KiB, so the rewrite is not given more
	if err := tbl.ClearMethods(t.Context(), []string{clearedMethod}); err != nil {
		t.Fatalf("a rewrite without memory stopped the start: %v", err)
	}
	if marked(t, tbl) != 0 {
		t.Fatal("the rewrite did not fail, so this test shows nothing")
	}
	if r, found, err := tbl.Get(t.Context(), "private"); err != nil || !found || r.HasAnswer {
		t.Errorf("after the failed rewrite: found %v, answer %v, %v", found, r.HasAnswer, err)
	}
	if err := tbl.Insert(t.Context(), record.Row{Scope: "new", Method: keptMethod, Caller: "c", Print: []byte("p"), State: record.Pending, Epoch: "e"}); err != nil {
		t.Errorf("a new key after the failed rewrite: %v", err)
	}
	if err := tbl.Close(); err != nil {
		t.Fatal(err)
	}

	tbl = open("131072KiB") // 128 MiB as a node gives it
	if err := tbl.ClearMethods(t.Context(), []string{clearedMethod}); err != nil {
		t.Fatal(err)
	}
	var limit string
	if err := tbl.db.QueryRowContext(t.Context(), `SELECT current_setting('memory_limit')`).Scan(&limit); err != nil || limit != "128.0 MiB" {
		t.Errorf("the store's limit after the rewrite is %q, %v", limit, err)
	}
	if _, found, err := tbl.Get(t.Context(), "new"); err != nil || !found {
		t.Errorf("the key written after the failed rewrite: found %v, %v", found, err)
	}
	checkCleared(t, tbl, path)
}

// An older ahto let the answers go after a day and the rows after a week, and left their bytes.
// The first start cleans such a file too, a file made by this version is left alone, and one
// that got an answer from an older ahto after its rewrite is written anew again.
func TestClearMethodsAfterAnswersAgedOut(t *testing.T) {
	for name, age := range map[string]func(*Table) error{
		"answer gone": func(tbl *Table) error { return tbl.ClearAnswer(t.Context(), "private") },
		"row gone":    func(tbl *Table) error { return tbl.Delete(t.Context(), "private") },
	} {
		t.Run(name, func(t *testing.T) {
			path := oldFile(t)
			tbl := openAt(t, path)
			if err := errors.Join(age(tbl), tbl.Close()); err != nil {
				t.Fatal(err)
			}
			if !onDisk(t, path, "words of private") {
				t.Skip("DuckDB left no byte this time")
			}
			tbl = openAt(t, path)
			if err := errors.Join(tbl.ClearMethods(t.Context(), []string{clearedMethod}), tbl.Close()); err != nil {
				t.Fatal(err)
			}
			if onDisk(t, path, "words of private") || !onDisk(t, path, "words of other") {
				t.Error("the file holds the words that aged out, or lost the kept ones")
			}
		})
	}
}

func TestClearMethodsWritesOnlyWhenNeeded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r", "requests.duckdb")
	start := func(methods ...string) (written bool) {
		t.Helper()
		tbl := openAt(t, path)
		before, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := tbl.ClearMethods(t.Context(), methods); err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(path)
		if err := errors.Join(err, tbl.Close()); err != nil {
			t.Fatal(err)
		}
		return !os.SameFile(before, after)
	}
	if start(clearedMethod) {
		t.Error("a new file was written anew")
	}
	if start(clearedMethod) {
		t.Error("the second start wrote it anew")
	}
	if !start(clearedMethod, "/x.S/More") {
		t.Error("one more method did not write it anew")
	}
	if start("/x.S/More", clearedMethod) {
		t.Error("the same methods in another order wrote it anew")
	}
	tbl := openAt(t, path) // an older ahto keeps an answer after the rewrite
	if err := tbl.Insert(t.Context(), record.Row{Scope: "s", Method: clearedMethod, Caller: "c", Print: []byte("p"), State: record.Pending, Epoch: "e"}); err != nil {
		t.Fatal(err)
	}
	if _, err := tbl.Settle(t.Context(), "s", []byte("words"), true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := tbl.Close(); err != nil {
		t.Fatal(err)
	}
	if !start("/x.S/More", clearedMethod) {
		t.Error("an answer kept after the rewrite did not write it anew")
	}
}

func TestRewriteMemory(t *testing.T) {
	const mib = 1 << 10 // in KiB
	for _, c := range []struct {
		name  string
		own   int64
		total uint64
		want  int64
	}{
		{"a large machine", 128 * mib, 16 << 30, 512 * mib},
		{"unknown", 128 * mib, 0, 512 * mib},
		{"exactly twice the most", 128 * mib, 1 << 30, 512 * mib},
		{"a container of 512 MiB", 128 * mib, 512 << 20, 256 * mib},
		{"half is less than the store's own", 128 * mib, 200 << 20, 128 * mib},
		{"the store has more already", 700 * mib, 16 << 30, 700 * mib},
	} {
		if got := rewriteKiB(c.own, c.total); got != c.want {
			t.Errorf("%s: %d KiB, want %d", c.name, got, c.want)
		}
	}
}
