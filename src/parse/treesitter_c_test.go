//go:build cgo

package parse

import (
	"runtime"
	"strings"
	"sync"
	"testing"

	ts "github.com/tree-sitter/go-tree-sitter"
)

// TestTreeSitterLibcAllocator checks that tree-sitter allocates with the C library
// directly, not through go-tree-sitter's Go callbacks, and that trees are still built and
// freed correctly from many goroutines with it.
func TestTreeSitterLibcAllocator(t *testing.T) {
	if tsGoAllocator() {
		t.Fatal("tree-sitter still allocates through go-tree-sitter's Go callbacks")
	}
	src := []byte(strings.Repeat("fn add(a: i32, b: i32) -> i32 { a + b }\n", 200))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 25 {
				r := Parse("Rust", src, Options{Nodes: true, Tables: true})
				if r == nil {
					t.Error("no result for Rust")
					return
				}
				if len(r.Symbols) != 200 {
					t.Errorf("symbols = %d, want 200", len(r.Symbols))
					return
				}
			}
		})
	}
	wg.Wait()
	// go-tree-sitter frees trees in finalizers; they now reach the C library's free.
	runtime.GC()
	runtime.GC()
}

// TestCopyTreeMatchesCursorWalk checks the one-call copy of a tree against reading it
// node by node through go-tree-sitter's cursor, the way copyTree did before, for every
// grammar's sample and broken source, and with a record buffer too small at first.
func TestCopyTreeMatchesCursorWalk(t *testing.T) {
	loadGrammars()
	srcs := map[string][]string{}
	for _, s := range tsSamples {
		srcs[s.lang] = append(srcs[s.lang], s.src)
	}
	for lang, src := range tsBroken {
		srcs[lang] = append(srcs[lang], src)
	}
	if len(srcs) != len(grammars) {
		t.Fatalf("sources for %d languages, %d grammars", len(srcs), len(grammars))
	}
	for lang, list := range srcs {
		g := grammars[lang]
		for i, src := range list {
			p := g.get()
			tree := p.Parse([]byte(src), nil)
			g.put(p)
			root := tree.RootNode()
			hasErr := root.HasError()
			size := int32(len(src)) //nolint:gosec // G115: a small test source
			cur := tree.Walk()
			want := cursorCopy(g, cur, hasErr, size)
			cur.Close()
			got := copyTree(g, root, hasErr, size)
			var buf []tsRec
			recs := flattenInto(root, hasErr, &buf, 1)
			tree.Close()
			if n := sameTree(t, want, got, nil, nil); n < 2 {
				t.Errorf("%s %d: %d nodes", lang, i, n)
			} else if n != len(recs) {
				t.Errorf("%s %d: %d nodes, %d records from a buffer of one", lang, i, n, len(recs))
			}
			if src == tsBroken[lang] && !hasErr {
				t.Errorf("%s: the broken source parsed without errors", lang)
			}
		}
	}
}

// sameTree compares two copies node by node and returns how many nodes they have.
func sameTree(t *testing.T, a, b, pa, pb *tsn) int {
	t.Helper()
	if a.kind != b.kind || a.field != b.field || a.named != b.named || a.missing != b.missing ||
		a.start != b.start || a.end != b.end || len(a.kids) != len(b.kids) || (a.parent == pa) != (b.parent == pb) {
		t.Fatalf("node differs:\ncursor %s %q named=%v missing=%v %d-%d kids=%d\ncopy   %s %q named=%v missing=%v %d-%d kids=%d",
			a.kind, a.field, a.named, a.missing, a.start, a.end, len(a.kids),
			b.kind, b.field, b.named, b.missing, b.start, b.end, len(b.kids))
	}
	n := 1
	for i := range a.kids {
		n += sameTree(t, a.kids[i], b.kids[i], a, b)
	}
	return n
}

// cursorCopy is copyTree as it was before flatten: about ten cgo calls a node.
func cursorCopy(g *grammar, cur *ts.TreeCursor, hasErr bool, size int32) *tsn {
	var count uint
	mk := func(parent *tsn) *tsn {
		n := cur.Node()
		k := &tsn{named: n.IsNamed(), parent: parent}
		count = n.ChildCount()
		if id := int(n.KindId()); id < len(g.kinds) {
			k.kind = g.kinds[id]
		} else {
			k.kind = n.Kind()
		}
		if fid := int(cur.FieldId()); fid > 0 && fid < len(g.fields) {
			k.field = g.fields[fid]
		}
		k.start, k.end = min(int32(n.StartByte()), size), min(int32(n.EndByte()), size) //nolint:gosec // G115: offsets within the blob
		if k.end < k.start {
			k.end = k.start
		}
		if hasErr {
			k.missing = n.IsMissing()
		}
		return k
	}
	root := mk(nil)
	var walk func(p *tsn, n uint)
	walk = func(p *tsn, n uint) {
		if n == 0 || !cur.GotoFirstChild() {
			return
		}
		for {
			k := mk(p)
			p.kids = append(p.kids, k)
			walk(k, count)
			if !cur.GotoNextSibling() {
				break
			}
		}
		cur.GotoParent()
	}
	walk(root, count)
	return root
}
