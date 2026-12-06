package query

import (
	"fmt"
	"testing"

	"github.com/inorbithr/ahto/src/git"
)

// BenchmarkFixtureKeys is the extra pass ScanCode makes over a repository of 100,000 files
// (a Linux-sized tree is about 88,000): 100 key files, 2,000 test files, 20 folders with
// both. Only those 20 folders' tests are read.
func BenchmarkFixtureKeys(b *testing.B) {
	var files []string
	for i := 0; i < 100_000; i++ {
		files = append(files, fmt.Sprintf("src/d%d/file%d.go", i%2000, i))
	}
	for i := 0; i < 100; i++ {
		files = append(files, fmt.Sprintf("src/d%d/key%d.pem", i, i))
	}
	for i := 0; i < 2000; i++ {
		files = append(files, fmt.Sprintf("src/d%d/t%d_test.go", i, i))
	}
	read := func(git.OID) ([]byte, error) { return []byte("package x\nfunc TestA() { read(\"key3.pem\") }\n"), nil }
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = fixtureKeys(len(files), func(i int) (string, git.OID, int64, bool) { return files[i], "", 40, false }, read)
	}
}
