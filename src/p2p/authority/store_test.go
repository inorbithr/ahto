package authority

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/raft"

	"github.com/inorbithr/ahto/src/p2p"
)

func openRoot(t testing.TB, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func openStore(t testing.TB, root *os.Root) *Store {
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

// Every appended batch goes through syncLog, the one place the tests take the disk out of.
func TestStoreSyncsEachBatch(t *testing.T) {
	root := openRoot(t, t.TempDir())
	s := openStore(t, root)
	if err := s.StoreLogs(logs(1, 3)); err != nil {
		t.Fatal(err)
	}
	if _, ok := synced.Load(s.f.Name()); !ok {
		t.Fatal("a batch of logs was stored and its file never synced")
	}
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

	next := p2p.AppendFrame(nil, appendRecord(nil, logs(5, 5)[0]))
	torn := bytes.Clone(next)
	torn[len(torn)-1] ^= 1 // the length made it to disk, the last byte did not
	for name, tail := range map[string][]byte{
		"one byte":           {0},
		"a short frame":      {0, 0, 0, 40, 1, 2, 3},
		"half a record":      next[:len(next)/2],
		"zeros, half record": append(make([]byte, 4096), next[:len(next)/2]...),
		"a torn body":        torn,
		"a frame, no record": {0, 0, 0, 2, 9, 9},
		"a block of zeros":   make([]byte, 4096),
	} {
		f, err := root.OpenFile(logFile, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(tail)
		_ = f.Close()
		s = openStore(t, root)
		checkLogs(t, s, 1, 4)
		if b, _ := root.ReadFile(logFile); !bytes.Equal(b, whole) {
			t.Fatalf("%s kept: %d bytes, want %d", name, len(b), len(whole))
		}
		_ = s.Close()
	}

	s = openStore(t, root)
	if err := s.StoreLogs(logs(5, 6)); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	checkLogs(t, openStore(t, root), 1, 6)

	// A bad record with a good one after it is damage, not a torn tail.
	b, _ := root.ReadFile(logFile)
	b[len(whole)+len(next)-1] ^= 1 // the last byte of record 5
	_ = root.WriteFile(logFile, b, 0o600)
	if _, err := OpenStore(root); err == nil || !strings.Contains(err.Error(), "followed by a good one") {
		t.Fatalf("damage before a good record: %v", err)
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

func TestStoreSetFailsWhole(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, openRoot(t, dir))
	if err := s.SetUint64([]byte("term"), 1); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil { // no new files: the write fails
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := s.SetUint64([]byte("term"), 2); err == nil {
		t.Skip("the directory is still writable, as it is for root")
	}
	if v, err := s.GetUint64([]byte("term")); err != nil || v != 1 {
		t.Fatalf("after a failed Set: term %d, %v; want 1, the value on disk", v, err)
	}
}

func TestSnapshotsSkipBadOnes(t *testing.T) {
	root := openRoot(t, t.TempDir())
	snaps, err := OpenSnapshots(root)
	if err != nil {
		t.Fatal(err)
	}
	sink, err := snaps.Create(1, 5, 2, raft.Configuration{}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	bad := fmt.Sprintf("%020d-%020d.snap", 9, 2) // newer, and not a snapshot
	if err := root.WriteFile(bad, []byte{0, 0, 0, 3, '{', '!', '}'}, 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := snaps.List()
	if err != nil || len(list) != 1 || list[0].Index != 5 {
		t.Fatalf("list %+v, %v; want the one good snapshot", list, err)
	}
}

func TestSnapshotCloseAfterCancel(t *testing.T) {
	snaps, err := OpenSnapshots(openRoot(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	sink, err := snaps.Create(1, 12, 2, raft.Configuration{}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.Cancel(); err != nil {
		t.Fatal(err)
	}
	if err := sink.Close(); err != nil {
		t.Fatalf("Close after Cancel: %v", err)
	}
	if list, _ := snaps.List(); len(list) != 0 {
		t.Fatalf("a cancelled snapshot appeared: %+v", list)
	}
}
