package authority

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"

	"github.com/hashicorp/raft"
)

func openRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func openStore(t *testing.T, root *os.Root) *Store {
	t.Helper()
	s, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func logs(from, to uint64) []*raft.Log {
	var out []*raft.Log
	for i := from; i <= to; i++ {
		l := &raft.Log{Index: i, Term: i/2 + 1, Type: raft.LogCommand, Data: []byte{byte(i), 'd'}}
		if i%2 == 0 {
			l.Extensions = []byte("ext")
		}
		out = append(out, l)
	}
	return out
}

func checkLogs(t *testing.T, s *Store, first, last uint64) {
	t.Helper()
	if f, _ := s.FirstIndex(); f != first {
		t.Fatalf("first %d, want %d", f, first)
	}
	if l, _ := s.LastIndex(); l != last {
		t.Fatalf("last %d, want %d", l, last)
	}
	for _, want := range logs(first, last) {
		var got raft.Log
		if err := s.GetLog(want.Index, &got); err != nil {
			t.Fatal(err)
		}
		if got.Index != want.Index || got.Term != want.Term || got.Type != want.Type ||
			!bytes.Equal(got.Data, want.Data) || !bytes.Equal(got.Extensions, want.Extensions) {
			t.Fatalf("log %d: got %+v, want %+v", want.Index, got, want)
		}
	}
	var l raft.Log
	if err := s.GetLog(last+1, &l); !errors.Is(err, raft.ErrLogNotFound) {
		t.Fatalf("past the end: %v", err)
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	root := openRoot(t, dir)
	s := openStore(t, root)
	if err := s.StoreLogs(logs(1, 5)); err != nil {
		t.Fatal(err)
	}
	if err := s.StoreLog(logs(6, 6)[0]); err != nil {
		t.Fatal(err)
	}
	if err := s.StoreLogs(logs(8, 8)); err == nil {
		t.Fatal("a gap was stored")
	}
	if err := s.SetUint64([]byte("term"), 7); err != nil {
		t.Fatal(err)
	}
	if err := s.Set([]byte("cand"), []byte("node-a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get([]byte("none")); err == nil || err.Error() != "not found" {
		t.Fatalf("missing key: %v", err)
	}
	checkLogs(t, s, 1, 6)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = openStore(t, root)
	checkLogs(t, s, 1, 6)
	if v, err := s.GetUint64([]byte("term")); err != nil || v != 7 {
		t.Fatalf("term %d, %v", v, err)
	}
	if v, err := s.Get([]byte("cand")); err != nil || string(v) != "node-a" {
		t.Fatalf("cand %q, %v", v, err)
	}
	if err := s.DeleteRange(1, 2); err != nil { // compaction: a prefix
		t.Fatal(err)
	}
	if err := s.DeleteRange(6, 9); err != nil { // a conflict: a suffix
		t.Fatal(err)
	}
	if err := s.StoreLogs(logs(6, 7)); err != nil {
		t.Fatal(err)
	}
	checkLogs(t, s, 3, 7)
	_ = s.Close()

	s = openStore(t, root)
	checkLogs(t, s, 3, 7)
	if err := s.DeleteRange(3, 7); err != nil { // after a snapshot restore: everything
		t.Fatal(err)
	}
	if err := s.StoreLogs(logs(20, 21)); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	checkLogs(t, openStore(t, root), 20, 21)
}

func TestStoreTornTail(t *testing.T) {
	dir := t.TempDir()
	root := openRoot(t, dir)
	s := openStore(t, root)
	if err := s.StoreLogs(logs(1, 4)); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	whole, err := root.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}

	for _, tail := range [][]byte{{0}, {0, 0, 0, 40, 1, 2, 3}} {
		f, err := root.OpenFile(logFile, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(tail)
		_ = f.Close()
		s = openStore(t, root)
		checkLogs(t, s, 1, 4)
		if b, _ := root.ReadFile(logFile); !bytes.Equal(b, whole) {
			t.Fatalf("torn tail %v kept: %d bytes, want %d", tail, len(b), len(whole))
		}
		_ = s.Close()
	}

	s = openStore(t, root)
	if err := s.StoreLogs(logs(5, 5)); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	checkLogs(t, openStore(t, root), 1, 5)

	// A whole frame that is not a record is corruption, not a torn tail.
	f, _ := root.OpenFile(logFile, os.O_WRONLY|os.O_APPEND, 0)
	_, _ = f.Write([]byte{0, 0, 0, 2, 9, 9})
	_ = f.Close()
	if _, err := OpenStore(root); err == nil {
		t.Fatal("a corrupt record opened")
	}
	// A stable file is written whole, so any damage is corruption.
	_ = root.WriteFile(logFile, whole, 0o600)
	_ = root.WriteFile(stableFile, []byte{0, 0, 0, 9, 'k'}, 0o600)
	if _, err := OpenStore(root); err == nil {
		t.Fatal("a corrupt stable file opened")
	}
}

func TestSnapshotsRoundTrip(t *testing.T) {
	snaps, err := OpenSnapshots(openRoot(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	cfg := raft.Configuration{Servers: []raft.Server{{ID: "a", Address: "a"}}}
	put := func(index uint64, data string) {
		sink, err := snaps.Create(1, index, 2, cfg, 1, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sink.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
		if err := sink.Close(); err != nil {
			t.Fatal(err)
		}
	}
	put(5, "five")
	put(9, "nine")
	put(12, "twelve")
	sink, _ := snaps.Create(1, 20, 2, cfg, 1, nil)
	_, _ = sink.Write([]byte("cancelled"))
	_ = sink.Cancel()

	list, err := snaps.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Index != 12 || list[1].Index != 9 {
		t.Fatalf("list %+v, want 12 then 9", list)
	}
	meta, rc, err := snaps.Open(list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	b, _ := io.ReadAll(rc)
	if string(b) != "twelve" || meta.Size != int64(len(b)) || meta.Term != 2 ||
		len(meta.Configuration.Servers) != 1 || meta.Configuration.Servers[0].ID != "a" {
		t.Fatalf("open: %+v %q", meta, b)
	}
}
