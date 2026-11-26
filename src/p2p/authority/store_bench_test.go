package authority

import (
	"testing"

	"github.com/hashicorp/raft"
)

// benchLogs is a batch of 64 logs of 256 data bytes, about one v2 entry each.
func benchLogs(from uint64) []*raft.Log {
	out := make([]*raft.Log, 64)
	for i := range out {
		out[i] = &raft.Log{Index: from + uint64(i), Term: 1, Type: raft.LogCommand, Data: make([]byte, 256)}
	}
	return out
}

func BenchmarkStoreLogs(b *testing.B) {
	s := openStore(b, openRoot(b, b.TempDir()))
	next := uint64(1)
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		batch := benchLogs(next)
		b.StartTimer()
		if err := s.StoreLogs(batch); err != nil {
			b.Fatal(err)
		}
		next += uint64(len(batch))
	}
}

func BenchmarkOpenStore(b *testing.B) {
	root := openRoot(b, b.TempDir())
	s := openStore(b, root)
	for i := range 16 { // 1,024 logs
		if err := s.StoreLogs(benchLogs(uint64(i*64 + 1))); err != nil {
			b.Fatal(err)
		}
	}
	_ = s.Close()
	b.ReportAllocs()
	for b.Loop() {
		s := openStore(b, root)
		_ = s.Close()
	}
}
