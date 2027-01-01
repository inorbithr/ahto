package advisory

import (
	"archive/zip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// BenchmarkReadOSV reads an OSV archive into lake rows, the part of a feed sync that parses
// records: a thousand RustSec-shaped records, one in five informational.
func BenchmarkReadOSV(b *testing.B) {
	path := filepath.Join(b.TempDir(), "feed.zip")
	f, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	z := zip.NewWriter(f)
	for i := range 1000 {
		info := ""
		if i%5 == 0 {
			info = `,"database_specific":{"informational":"unmaintained"}`
		}
		w, err := z.Create(fmt.Sprintf("RUSTSEC-2024-%04d.json", i))
		if err != nil {
			b.Fatal(err)
		}
		if _, err := fmt.Fprintf(w, `{"id":"RUSTSEC-2024-%04d","modified":"2024-01-02T03:04:05Z","published":"2024-01-01T00:00:00Z","summary":"a crate has a problem","details":"Longer text about the problem in the crate.","aliases":["GHSA-aaaa-bbbb-cccc"],"affected":[{"package":{"ecosystem":"crates.io","name":"crate%d"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0.0.0"},{"fixed":"1.2.3"}]}]%s}]}`, i, i, info); err != nil {
			b.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		b.Fatal(err)
	}
	if err := f.Close(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		n := 0
		if _, _, err := readOSV(context.Background(), path, "crates.io", func(rows) error { n++; return nil }); err != nil {
			b.Fatal(err)
		}
		if n != 1000 {
			b.Fatalf("records = %d", n)
		}
	}
}
