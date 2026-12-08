package source

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/query"
)

// bigCodeIndexFixture is a bare mirror of files text files of size bytes each, one binary
// file, and two paths that share one blob.
func bigCodeIndexFixture(t testing.TB, files, size int) (*git.Runner, string, git.OID) {
	t.Helper()
	w := gittest.Init(t)
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range files {
		var b strings.Builder
		for b.Len() < size {
			fmt.Fprintf(&b, "line %d of file %d: %x\n", b.Len(), i, rng.Uint64())
		}
		p := filepath.Join(w, fmt.Sprintf("d%d/f%d.txt", i%7, i))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(w, "bin.dat"), append(bytes.Repeat([]byte("x"), 100), 0), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w, "twin.txt"), []byte("same\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w, "twin2.txt"), []byte("same\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "add", "-A")
	gittest.Git(t, w, "commit", "-q", "-m", "fixture")
	bare := gittest.Bare(t, w)
	var s git.Settings
	s.SetDefaults()
	r, err := git.NewRunner(s, git.Target{})
	if err != nil {
		t.Fatal(err)
	}
	return r, bare, git.OID(gittest.Git(t, bare, "rev-parse", "HEAD"))
}

// The text is one array of exactly its size, each file sits at the offset the blobs before
// it leave (a blob two paths share is held once), and every file reads back as its blob.
func TestCodeIndexTextIsOneExactArray(t *testing.T) {
	t.Parallel()
	for name, fix := range map[string]func() (*git.Runner, string, git.OID){
		"fixture": func() (*git.Runner, string, git.OID) { return codeIndexFixture(t) },
		"big":     func() (*git.Runner, string, git.OID) { return bigCodeIndexFixture(t, 30, 20_000) },
	} {
		t.Run(name, func(t *testing.T) {
			r, dir, head := fix()
			x, err := buildCodeIndex(t.Context(), r, dir, head, 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			if cap(x.text) != len(x.text) {
				t.Errorf("cap %d, len %d: the text holds room it does not use", cap(x.text), len(x.text))
			}
			next := map[int]bool{}
			end := 0
			for _, f := range x.files {
				want := gittest.Git(t, dir, "show", string(head)+":"+f.path)
				got := string(x.text[f.off : f.off+f.size])
				if strings.TrimSpace(got) != strings.TrimSpace(want) || f.size == 0 {
					t.Errorf("%s: the index text differs from the blob", f.path)
				}
				if !next[f.off] {
					if f.off != end {
						t.Errorf("%s at %d, want %d: a gap or an overlap", f.path, f.off, end)
					}
					next[f.off] = true
					end = f.off + f.size
				}
			}
			if end != len(x.text) {
				t.Errorf("files end at %d, text is %d", end, len(x.text))
			}
		})
	}
}

// Building the text no longer copies it while it grows: the bytes allocated stay near the
// text's size (before, append's growth and its copies allocated several times that).
func TestCodeIndexTextAllocatedOnce(t *testing.T) {
	r, dir, head := bigCodeIndexFixture(t, 120, 50_000) // about 6 MB of text
	build := func() (*codeIndex, uint64) {
		var a, b runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&a)
		x, err := buildCodeIndex(t.Context(), r, dir, head, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		runtime.ReadMemStats(&b)
		return x, b.TotalAlloc - a.TotalAlloc
	}
	build() // warm
	x, alloc := build()
	text := uint64(len(x.text))
	t.Logf("text %d bytes, allocated %d bytes (%.2fx)", text, alloc, float64(alloc)/float64(text))
	if alloc > text*2 {
		t.Errorf("allocated %d bytes for a %d byte text: the text is grown, not allocated once", alloc, text)
	}
}

// BenchmarkCodeIndexBuildText reports the bytes one build allocates for about 6 MB of text.
func BenchmarkCodeIndexBuildText(b *testing.B) {
	r, dir, head := bigCodeIndexFixture(b, 120, 50_000)
	b.ReportAllocs()
	for range b.N {
		if _, err := buildCodeIndex(b.Context(), r, dir, head, 0, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// No more than the limit of repositories warm their authors at once, and every one is warmed.
func TestWarmAuthorsRunsAtMostLimitAtOnce(t *testing.T) {
	t.Parallel()
	s := &Server{logger: zerolog.Nop()}
	repos := make([]*query.Repo, 40)
	for i := range repos {
		repos[i] = &query.Repo{}
	}
	var running, peak, done atomic.Int64
	s.warmAuthors(t.Context(), repos, 3, func(*query.Repo, context.Context) error {
		n := running.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(5 * time.Millisecond)
		running.Add(-1)
		done.Add(1)
		return nil
	})
	if got := peak.Load(); got > 3 || got < 2 {
		t.Errorf("peak concurrent warmers = %d, want 3 at most (and more than one)", got)
	}
	if done.Load() != 40 {
		t.Errorf("warmed %d of 40 repositories", done.Load())
	}
	if n := authorWarmers(); n < 1 || n > 4 {
		t.Errorf("authorWarmers = %d, want 1 to 4", n)
	}
}
