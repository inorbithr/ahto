package cas

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"testing"
)

var benchSizes = []struct {
	name string
	n    int
}{{"4KB", 4 << 10}, {"64KB", 64 << 10}, {"1MB", 1 << 20}}

func blobOf(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// BenchmarkPut writes a new blob each iteration (the cold path of a build).
func BenchmarkPut(b *testing.B) {
	for _, sz := range benchSizes {
		b.Run(sz.name, func(b *testing.B) {
			s, err := Open(b.TempDir(), Options{})
			if err != nil {
				b.Fatal(err)
			}
			blobs := make([][]byte, 256)
			for i := range blobs {
				blobs[i] = blobOf(sz.n)
			}
			b.SetBytes(int64(sz.n))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				// a distinct blob per iteration: stamp the counter into the first bytes
				blob := blobs[i%len(blobs)]
				copy(blob, fmt.Sprintf("%016d", i))
				if _, _, err := s.Put(b.Context(), bytes.NewReader(blob)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkPutDup(b *testing.B) {
	s, _ := Open(b.TempDir(), Options{})
	blob := blobOf(64 << 10)
	b.SetBytes(int64(len(blob)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, _, err := s.Put(b.Context(), bytes.NewReader(blob)); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPath(b *testing.B) {
	for _, sz := range benchSizes {
		b.Run(sz.name, func(b *testing.B) {
			s, _ := Open(b.TempDir(), Options{})
			d, _, err := s.Put(b.Context(), bytes.NewReader(blobOf(sz.n)))
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(sz.n))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, _, err := s.Path(b.Context(), d); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkGet(b *testing.B) {
	for _, sz := range benchSizes {
		b.Run(sz.name, func(b *testing.B) {
			s, _ := Open(b.TempDir(), Options{})
			d, _, _ := s.Put(b.Context(), bytes.NewReader(blobOf(sz.n)))
			b.SetBytes(int64(sz.n))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				rc, _, err := s.Get(b.Context(), d)
				if err != nil {
					b.Fatal(err)
				}
				_, _ = io.Copy(io.Discard, rc)
				_ = rc.Close()
			}
		})
	}
}
