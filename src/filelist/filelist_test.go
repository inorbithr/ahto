package filelist

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/lake/lakedir"
)

func ptr(s string) *string { return &s }

func paths(files []File) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		if f.Path == nil {
			out = append(out, "<nil>")
			continue
		}
		out = append(out, *f.Path)
	}
	return out
}

func sample() []File {
	return []File{
		{Path: ptr("README.md"), Mode: "100644", Kind: "file", OID: "a1", Language: ptr("Markdown")},
		{Path: ptr("src"), Mode: "160000", Kind: "submodule", OID: "b2", Language: ptr("")},
		{Path: ptr("src/net/dial.go"), Mode: "100644", Kind: "file", OID: "c3", Language: ptr("Go")},
		{Path: ptr("src/netip/addr.go"), Mode: "100644", Kind: "file", OID: "d4", Language: ptr("Go")},
		{Path: nil, Mode: "100644", Kind: "file", OID: "e5", Language: nil},
		{Path: ptr("tools/run"), Mode: "100755", Kind: "file", OID: "f6", Language: nil},
	}
}

// lakeDir writes the LAKE marker and the current manifest pointer a stamp reads.
func lakeDir(t testing.TB, lakeID, manifest string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, lakedir.Marker), []byte(`{"lake_id":"`+lakeID+`","format":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cur := filepath.Join(dir, filepath.FromSlash(lakedir.Current))
	if err := os.MkdirAll(filepath.Dir(cur), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cur, []byte(manifest+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestFilter(t *testing.T) {
	files := sample()
	for _, tc := range []struct {
		prefix string
		want   []string
	}{
		{"", []string{"README.md", "src", "src/net/dial.go", "src/netip/addr.go", "<nil>", "tools/run"}},
		{"/", []string{"README.md", "src", "src/net/dial.go", "src/netip/addr.go", "<nil>", "tools/run"}},
		{".", []string{"README.md", "src", "src/net/dial.go", "src/netip/addr.go", "<nil>", "tools/run"}},
		{"./", []string{"README.md", "src", "src/net/dial.go", "src/netip/addr.go", "<nil>", "tools/run"}},
		{"src/net", []string{"src/net/dial.go"}}, // not src/netip
		{"src/net/", []string{"src/net/dial.go"}},
		{"src", []string{"src", "src/net/dial.go", "src/netip/addr.go"}},
		{"README.md", []string{"README.md"}},
		{"nope", []string{}},
	} {
		if got := paths(Filter(files, tc.prefix)); !slices.Equal(got, tc.want) {
			t.Errorf("Filter(%q) = %v, want %v", tc.prefix, got, tc.want)
		}
	}
	if Filter(nil, "") == nil || Filter(files, "nope") == nil {
		t.Error("Filter returned nil; json would print null")
	}
}

func TestWrite(t *testing.T) {
	var b bytes.Buffer
	if err := Write(&b, "csv", sample()); err != nil {
		t.Fatal(err)
	}
	want := "PATH,MODE,KIND,OID,LANGUAGE\n" +
		"README.md,100644,file,a1,Markdown\n" +
		"src,160000,submodule,b2,-\n" +
		"src/net/dial.go,100644,file,c3,Go\n" +
		"src/netip/addr.go,100644,file,d4,Go\n" +
		"NULL,100644,file,e5,-\n" +
		"tools/run,100755,file,f6,-\n"
	if b.String() != want {
		t.Errorf("csv:\n%s\nwant:\n%s", b.String(), want)
	}
	b.Reset()
	if err := Write(&b, "jsonl", sample()[4:5]); err != nil {
		t.Fatal(err)
	}
	if got := b.String(); got != `{"path":null,"mode":"100644","kind":"file","oid":"e5","language":null}`+"\n" {
		t.Errorf("jsonl = %q", got)
	}
}

func TestSaveLoad(t *testing.T) {
	dir := lakeDir(t, "lake-1", "m-00000003.json")
	stamp, err := CurrentStamp(dir, "v1")
	if err != nil {
		t.Fatal(err)
	}
	if stamp != (Stamp{Version: "v1", LakeID: "lake-1", Manifest: "m-00000003.json"}) {
		t.Fatalf("stamp = %+v", stamp)
	}
	key := Key("", "HEAD")
	if _, err := Load(dir, stamp, key); !errors.Is(err, ErrMiss) {
		t.Fatalf("empty cache: %v, want ErrMiss", err)
	}
	if err := Save(dir, stamp, key, sample()); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir, stamp, key)
	if err != nil {
		t.Fatal(err)
	}
	var a, b bytes.Buffer
	_ = Write(&a, "json", sample())
	_ = Write(&b, "json", got)
	if a.String() != b.String() {
		t.Errorf("round trip:\n%s\nwant:\n%s", b.String(), a.String())
	}
	if got[1].Language == nil || *got[1].Language != "" {
		t.Error("an empty language must stay empty, not unknown")
	}

	// Any part of the stamp that changes is a miss.
	for _, s := range []Stamp{
		{Version: "v2", LakeID: "lake-1", Manifest: "m-00000003.json"},
		{Version: "v1", LakeID: "lake-2", Manifest: "m-00000003.json"},
		{Version: "v1", LakeID: "lake-1", Manifest: "m-00000004.json"},
		{},
	} {
		if _, err := Load(dir, s, key); !errors.Is(err, ErrMiss) {
			t.Errorf("Load at %+v: %v, want ErrMiss", s, err)
		}
	}
	if _, err := Load(dir, stamp, Key("", "main")); !errors.Is(err, ErrMiss) {
		t.Errorf("other key: %v, want ErrMiss", err)
	}

	// A broken file is a miss, never a wrong listing.
	data, err := os.ReadFile(Path(dir, key))
	if err != nil {
		t.Fatal(err)
	}
	head := len(magic) + len(stamp.line())
	for name, broken := range map[string][]byte{
		"truncated": data[:len(data)-3],
		"bad flags": append(append(slices.Clone(data[:head]), 0), data[head+1:]...),
		"extra NUL": append(slices.Clone(data), 0x40, 0, 0, 0),
	} {
		if err := os.WriteFile(Path(dir, key), broken, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir, stamp, key); !errors.Is(err, ErrMiss) {
			t.Errorf("%s: %v, want ErrMiss", name, err)
		}
	}
}

func TestSaveRefuses(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, Stamp{Version: "v1"}, "k", sample()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, lakedir.Cache)); !os.IsNotExist(err) {
		t.Error("a stamp without lake id or manifest must not write the cache")
	}
	stamp := Stamp{Version: "v1", LakeID: "l", Manifest: "m"}
	if err := Save(dir, stamp, "k", []File{{Path: ptr("a\x00b")}}); err == nil {
		t.Error("a path with a NUL byte must be refused")
	}
	if _, err := CurrentStamp(t.TempDir(), "v1"); err == nil {
		t.Error("a folder that is no lake has no stamp")
	}
	if _, err := CurrentStamp(lakeDir(t, "l", ""), "v1"); err == nil {
		t.Error("a lake with no published manifest has no stamp")
	}
}

func TestPrune(t *testing.T) {
	dir := t.TempDir()
	stamp := Stamp{Version: "v1", LakeID: "l", Manifest: "m"}
	old := time.Now().Add(-time.Hour)
	for i := range Keep + 3 {
		key := Key("", fmt.Sprint(i))
		if err := Save(dir, stamp, key, sample()); err != nil {
			t.Fatal(err)
		}
		at := old.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(Path(dir, key), at, at); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(Path(dir, "x")))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != Keep {
		t.Fatalf("%d listings kept, want %d", len(entries), Keep)
	}
	// The last Save pruned after its own write, so the newest Keep remain.
	for i := range 3 {
		if _, err := os.Stat(Path(dir, Key("", fmt.Sprint(i)))); !os.IsNotExist(err) {
			t.Errorf("listing %d should be pruned", i)
		}
	}
}

// bigListing is a tree the size of golang/go (16,513 files).
func bigListing() []File {
	files := make([]File, 0, 16513)
	for i := range 16513 {
		lang := "Go"
		files = append(files, File{
			Path: ptr(fmt.Sprintf("src/pkg%03d/sub%02d/file_%05d_test.go", i%400, i%17, i)),
			Mode: "100644", Kind: "file",
			OID:      fmt.Sprintf("%040x", i*2654435761),
			Language: &lang,
		})
	}
	return files
}

// BenchmarkFront is the work of the front binary on a hit: read the stamp, load the
// listing, print it as text.
func BenchmarkFront(b *testing.B) {
	for _, format := range []string{"text", "json"} {
		b.Run(format, func(b *testing.B) {
			dir := lakeDir(b, "lake-1", "m-00000003.json")
			stamp, _ := CurrentStamp(dir, "v1")
			key := Key("", "HEAD")
			if err := Save(dir, stamp, key, bigListing()); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				s, err := CurrentStamp(dir, "v1")
				if err != nil {
					b.Fatal(err)
				}
				files, err := Load(dir, s, key)
				if err != nil {
					b.Fatal(err)
				}
				if err := Write(io.Discard, format, Filter(files, "")); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// TestKeyPinned: listings are cached on disk by this key, so its bytes must not move.
func TestKeyPinned(t *testing.T) {
	if got, want := Key("github.com/o/r", "main"), "351cde8ad4e6a5fe2b3208afba472ef6"; got != want {
		t.Errorf("Key = %s, want %s", got, want)
	}
}

func BenchmarkCurrentStamp(b *testing.B) {
	dir := lakeDir(b, "lake-1", "m-00000003.json")
	b.ResetTimer()
	for range b.N {
		if _, err := CurrentStamp(dir, "v1"); err != nil {
			b.Fatal(err)
		}
	}
}
