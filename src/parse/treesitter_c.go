//go:build cgo

package parse

/*
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#if defined(__APPLE__)
#include <malloc/malloc.h>
#define ahto_size malloc_size
#elif defined(_WIN32)
#include <malloc.h>
#define ahto_size _msize
#else
#include <malloc.h>
#define ahto_size malloc_usable_size
#endif

// All of these are tree-sitter's (include/tree_sitter/api.h, lib/src/alloc.c), linked
// from go-tree-sitter's C. The two structs are declared here with api.h's layout;
// init checks the size against go-tree-sitter's Node.
typedef struct TSTree TSTree;
typedef struct TSParser TSParser;
typedef struct { uint32_t context[4]; const void *id; const TSTree *tree; } TSNode;
typedef struct { const void *tree; const void *id; uint32_t context[3]; } TSTreeCursor;

void ts_set_allocator(void *(*)(size_t), void *(*)(size_t, size_t), void *(*)(void *, size_t), void (*)(void *));
extern void *(*ts_current_malloc)(size_t);
// go-tree-sitter's C trampoline into Go (allocator.c).
void *c_malloc_fn(size_t);

uint16_t ts_node_symbol(TSNode);
uint32_t ts_node_start_byte(TSNode);
uint32_t ts_node_end_byte(TSNode);
bool ts_node_is_named(TSNode);
bool ts_node_is_missing(TSNode);
uint32_t ts_node_descendant_count(TSNode);
TSTreeCursor ts_tree_cursor_new(TSNode);
void ts_tree_cursor_delete(TSTreeCursor *);
TSNode ts_tree_cursor_current_node(const TSTreeCursor *);
uint16_t ts_tree_cursor_current_field_id(const TSTreeCursor *);
bool ts_tree_cursor_goto_first_child(TSTreeCursor *);
bool ts_tree_cursor_goto_next_sibling(TSTreeCursor *);
bool ts_tree_cursor_goto_parent(TSTreeCursor *);
void ts_tree_delete(TSTree *);

// api.h's TSPoint, TSInput, TSParseState and TSParseOptions.
typedef struct { uint32_t row, column; } TSPoint;
typedef struct {
	void *payload;
	const char *(*read)(void *, uint32_t, TSPoint, uint32_t *);
	int encoding; // 0 is UTF-8
	void *decode;
} TSInput;
typedef struct { void *payload; uint32_t current_byte_offset; bool has_error; } TSParseState;
typedef struct { void *payload; bool (*progress_callback)(TSParseState *); } TSParseOptions;
TSTree *ts_parser_parse_with_options(TSParser *, const TSTree *, TSInput, TSParseOptions);

// ahto_job is one parse: the source, the checks it may still make, and a flag (or NULL) that
// Go sets when the parse has run for too long. at and end are the piece handed out last. most is
// how many bytes tree-sitter may hold for the parse.
typedef struct { const char *s; uint32_t n; uint64_t checks; const int32_t *stop; uint32_t at, end; int64_t most; } ahto_job;

// ahto_held is how many bytes more tree-sitter holds than when the parse began that this thread
// is in: a parse is one call, so it stays on its thread. Below zero is possible, as a parser that
// is used again gives back what it had. The size is what the C library says of the block, since
// go-tree-sitter gives some blocks back with plain free. It differs a little from one system to
// another, so the limit is far above what real files take. The scanners of the grammars have
// small blocks of their own, which are not counted.
static __thread int64_t ahto_held;

// ahto_top is the most ahto_held was since the parse began.
static __thread int64_t ahto_top;

// The Linux release links mimalloc over the C library's allocator, and mimalloc keeps the pages of a tree that was
// freed for the thread that made it: 920 MB of a JavaScript file of 4 MB, still there while ahto makes its own copy
// (2026-12-31). mi_collect gives them back in under 10 ms. The symbol is weak: other builds have no mimalloc.
#ifdef __linux__
extern void mi_collect(_Bool force) __attribute__((weak));
static bool ahto_ts_collects(void) { return mi_collect != NULL; }
static void ahto_ts_collect(int64_t least) {
	if (ahto_top >= least && mi_collect != NULL) mi_collect(true);
	ahto_top = 0;
}
#else
static bool ahto_ts_collects(void) { return false; }
static void ahto_ts_collect(int64_t least) { (void)least; }
#endif

static void *ahto_got(void *p, size_t n) {
	if (p == NULL && n > 0) { // as tree-sitter's own functions do
		fprintf(stderr, "tree-sitter failed to allocate %zu bytes", n);
		abort();
	}
	if (p != NULL) ahto_held += (int64_t)ahto_size(p);
	if (ahto_held > ahto_top) ahto_top = ahto_held;
	return p;
}
static void *ahto_malloc(size_t n) { return ahto_got(malloc(n), n); }
static void *ahto_calloc(size_t k, size_t n) { return ahto_got(calloc(k, n), k != 0 ? n : 0); }
static void ahto_free(void *p) {
	if (p != NULL) ahto_held -= (int64_t)ahto_size(p);
	free(p);
}
static void *ahto_realloc(void *p, size_t n) {
	if (p != NULL) ahto_held -= (int64_t)ahto_size(p);
	return ahto_got(realloc(p, n), n);
}

// ahto_job_over keeps its answer: a parser that is told to stop gives memory back, and the last look has to
// know that it was stopped, or half a file would pass for a whole one.
static bool ahto_job_over(ahto_job *j) {
	if (ahto_held > j->most || (j->stop != NULL && __atomic_load_n(j->stop, __ATOMIC_RELAXED) != 0)) j->checks = 0;
	return j->checks == 0;
}

// ahto_ts_read hands out the source in pieces, and each one is a check: a scanner that reads
// to the end of the file again for every token makes no progress check while it does. For a
// parse that is over the source ends here. The rest of the last piece is still answered
// then: tree-sitter reads a character that goes over the end of a piece again, from its start.
static const char *ahto_ts_read(void *payload, uint32_t i, TSPoint at, uint32_t *len) {
	enum { piece = 512 };
	ahto_job *j = payload;
	(void)at;
	*len = 0;
	if (i >= j->n) return "";
	if (ahto_job_over(j)) {
		if (i < j->at || i >= j->end) return "";
	} else {
		j->checks--;
		j->at = i;
		j->end = i + (j->n - i < piece ? j->n - i : piece);
	}
	*len = j->end - i;
	return j->s + i;
}

static bool ahto_ts_progress(TSParseState *st) {
	ahto_job *j = st->payload;
	if (j->checks > 0) j->checks--;
	return ahto_job_over(j);
}

// ahto_ts_parse parses the n bytes at s, or gives up with NULL after checks checks (one for
// each 100 parse operations and one for each piece read), once tree-sitter holds more than most
// bytes for it or once *stop is set. tree-sitter
// reads the source only during the call and the tree keeps no pointer to it.
static TSTree *ahto_ts_parse(TSParser *p, const char *s, uint32_t n, uint64_t checks, int64_t most, const int32_t *stop) {
	ahto_job j = {s, n, checks, stop, 0, 0, most};
	ahto_held = ahto_top = 0;
	TSInput in = {&j, ahto_ts_read, 0, NULL};
	TSParseOptions o = {&j, ahto_ts_progress};
	TSTree *t = ts_parser_parse_with_options(p, NULL, in, o);
	if (t != NULL && ahto_job_over(&j)) { // the source may have ended early
		ts_tree_delete(t);
		t = NULL;
	}
	return t;
}

static void ahto_ts_libc_alloc(void) { ts_set_allocator(ahto_malloc, ahto_calloc, ahto_realloc, ahto_free); }
static int ahto_ts_go_alloc(void) { return ts_current_malloc == c_malloc_fn; }

// One node of the tree as ahto keeps it; Go's tsRec has the same layout.
typedef struct {
	uint32_t start, end, parent, kids;
	uint16_t symbol, field;
	uint8_t named, missing;
} ahto_rec;

static uint32_t ahto_ts_count(TSNode root) { return ts_node_descendant_count(root); }

// ahto_ts_flatten writes the tree under root in preorder, the order a TreeCursor visits
// it: each node's byte range, symbol, field, flags, its parent's index and how many
// children it has. It returns how many nodes the tree has; when that is more than cap,
// only the first cap are written and the caller tries again with room for all. It returns
// UINT32_MAX when stop is set: tree-sitter looks for a node's field up through the hidden nodes
// above it, which for some long lists are as many as the list has items before it. A tree deeper
// than deepest is stopped as well.
static uint32_t ahto_ts_flatten(TSNode root, ahto_rec *out, uint32_t cap, bool has_err, const int32_t *stop) {
	enum { deepest = 130000 };
	TSTreeCursor c = ts_tree_cursor_new(root);
	uint32_t n = 0, cur = 0, parent = UINT32_MAX, depth = 0;
	bool more;
	for (;;) {
		if (depth > deepest || (stop && n % 256 == 0 && __atomic_load_n(stop, __ATOMIC_RELAXED))) {
			n = UINT32_MAX;
			break;
		}
		TSNode node = ts_tree_cursor_current_node(&c);
		if (n < cap) {
			ahto_rec *r = &out[n];
			r->start = ts_node_start_byte(node);
			r->end = ts_node_end_byte(node);
			r->parent = parent;
			r->kids = 0;
			r->symbol = ts_node_symbol(node);
			r->field = ts_tree_cursor_current_field_id(&c);
			r->named = ts_node_is_named(node);
			r->missing = has_err && ts_node_is_missing(node);
			if (parent != UINT32_MAX && parent < cap) out[parent].kids++;
		}
		cur = n++;
		if (ts_tree_cursor_goto_first_child(&c)) {
			parent = cur;
			depth++;
			continue;
		}
		// Up until there is a next sibling; the walk ends back at the root. A parent's
		// index is below its children's, so past cap only unwritten nodes lose theirs.
		more = false;
		while (depth > 0) {
			if (ts_tree_cursor_goto_next_sibling(&c)) { more = true; break; }
			ts_tree_cursor_goto_parent(&c);
			depth--;
			parent = parent < cap ? out[parent].parent : UINT32_MAX;
		}
		if (!more) break;
	}
	ts_tree_cursor_delete(&c);
	return n;
}
*/
import "C"

import (
	"math"
	"sync"
	"unsafe"

	ts "github.com/tree-sitter/go-tree-sitter"
)

// go-tree-sitter v0.25.0's init points tree-sitter's malloc, calloc, realloc and free at
// Go functions that only call C.malloc, C.calloc, C.realloc and C.free again, so every
// allocation of a parse and every free of a tree crosses cgo twice. tree-sitter's own
// default calls the same C library functions, so memory taken one way is freed the
// other way safely. Measured on tokio's 16,777 blobs (14-core Mac, 2026-11-29): 17.8 s
// to 13.5 s wall and 55.9 s to 45.9 s CPU on a quiet machine, 57.1 s to 23.8 s and 4.5
// to 1.1 trillion instructions under load, with the same rows in every table. ahto sets
// no allocator of its own. This package imports go-tree-sitter, so its init runs after
// go-tree-sitter's.
func init() {
	C.ahto_ts_libc_alloc()
	// copyTree reads a ts.Node as the C TSNode it wraps; a go-tree-sitter that changes
	// the struct must fail here, not corrupt memory.
	// parseSource reads a ts.Parser and writes a ts.Tree as the one C pointer each wraps.
	ptr := unsafe.Sizeof(uintptr(0))
	if unsafe.Sizeof(ts.Node{}) != C.sizeof_TSNode || unsafe.Sizeof(tsRec{}) != C.sizeof_ahto_rec ||
		unsafe.Sizeof(ts.Parser{}) != ptr || unsafe.Sizeof(ts.Tree{}) != ptr {
		panic("parse: go-tree-sitter's Node, Parser or Tree or ahto_rec no longer matches tree-sitter's C layout")
	}
}

// parseChecks is how many checks (ahto_ts_parse) the parse of n bytes may make. Of 28,500 files
// in 12 languages, 480 MB, one in a hundred took more than 48 checks a kB, those all small, and
// the most any file took was 9,946 for 712 kB (2026-12-23); this is 2,000 and 125 a kB. It is a
// count and not a time, so that one blob gives the same rows on every machine.
var parseChecks = func(n int) uint64 { return 2000 + uint64(n)/8 } //nolint:gosec // G115: a length

// parseHeld is how many bytes tree-sitter may hold for a source of n bytes: 592 MB for the 4 MB that lake.parse.max_bytes lets
// in. The nearest of 503 real files of 0.4 to 4 MB, minified bundles, compiled asm.js and tables of numbers, held 325 MB for
// 2.7 MB, 125 bytes a byte and 79 % of this; it has the rows it had with twice the limit, as they all do (2026-12-31). Of
// 168,000 ordinary files the nearest held 80 MB for 719 kB, under half of this. A parse worker is counted with 256 MB
// (lake.ParseWorkerBytes).
var parseHeld = func(n int) int64 { return 80<<20 + 128*int64(n) }

// treeHeld is how many bytes tree-sitter may hold for a tree of which the caller takes n named nodes: 96 MB for 300,000. Of
// 152,000 real files none with up to 600,000 nodes, named or not, held more than 59 MB, and the one file that held more
// than 96 MB had 909,000 (2026-12-30).
func treeHeld(n int) int64 { return 32<<20 + 224*int64(n) }

// GivesBack is whether this build gives the memory of a large syntax tree back to the system as soon as it is freed.
func GivesBack() bool { return bool(C.ahto_ts_collects()) }

// giveBack does so for the parse that this thread made last, when tree-sitter held 32 MB or more for it.
func giveBack() { C.ahto_ts_collect(32 << 20) }

// parseSource parses src with p in one cgo call, or returns nil when it takes more than
// parseChecks or parseHeld allows, more than treeHeld for a caller that takes most nodes (0: any number), or stop is set (startClock). p must then be closed, not used again: stopped while it
// balances the finished tree, tree-sitter v0.25 keeps that state through a reset, and the
// next parse aborts the process. go-tree-sitter v0.25.0's Parser.Parse hands tree-sitter a read callback from C
// into Go that copies the rest of the source into a Go string and again into C memory on
// each call, kept until the parse ends: 177 MB of Go allocations for tokio's parse, and as
// much C memory (2026-11-30). tree-sitter only reads the source during the call, so the
// Go bytes are passed as they are: they hold no Go pointers.
func parseSource(p *ts.Parser, src []byte, most int, stop *int32) *ts.Tree {
	held := parseHeld(len(src))
	if most > 0 {
		held = min(held, treeHeld(most))
	}
	cp := *(**C.TSParser)(unsafe.Pointer(p))
	t := C.ahto_ts_parse(cp, (*C.char)(unsafe.Pointer(unsafe.SliceData(src))), C.uint32_t(len(src)), //nolint:gosec // G115: len(src) <= MaxSource
		C.uint64_t(parseChecks(len(src))), C.int64_t(held), (*C.int32_t)(unsafe.Pointer(stop)))
	if t == nil {
		return nil
	}
	tree := new(ts.Tree)
	*(**C.TSTree)(unsafe.Pointer(tree)) = t
	return tree
}

// tsGoAllocator reports whether tree-sitter still allocates through go-tree-sitter's Go
// callbacks. It is false once this package's init has run.
func tsGoAllocator() bool { return C.ahto_ts_go_alloc() != 0 }

// tsRec is C's ahto_rec: one node as ahto_ts_flatten writes it.
type tsRec struct {
	start, end, parent, kids uint32
	symbol, field            uint16
	named, missing           uint8
}

// tsRecs keeps small record buffers between parses. A buffer for a big file goes back
// to the GC: kept, one per worker, they would hold tens of MB each.
var tsRecs = sync.Pool{New: func() any { return new([]tsRec) }}

const tsRecsKeep = 1 << 16 // records, 1.5 MB

// flatten copies the tree under root into records in preorder with one cgo call, or two
// when tree-sitter's descendant count is short of what the cursor visits. The caller
// gives buf back to tsRecs. recs is nil when stop was set.
func flatten(root *ts.Node, hasErr bool, stop *int32) (recs []tsRec, buf *[]tsRec) {
	buf = tsRecs.Get().(*[]tsRec)
	return flattenInto(root, hasErr, buf, 0, stop), buf
}

// flattenInto is flatten into buf, sized for want records first (tree-sitter's
// descendant count when want is 0).
func flattenInto(root *ts.Node, hasErr bool, buf *[]tsRec, want uint32, stop *int32) []tsRec {
	node := *(*C.TSNode)(unsafe.Pointer(root))
	if want == 0 {
		want = uint32(C.ahto_ts_count(node))
	}
	for {
		if uint32(cap(*buf)) < want {
			*buf = make([]tsRec, want)
		}
		b := (*buf)[:cap(*buf)]
		n := uint32(C.ahto_ts_flatten(node, (*C.ahto_rec)(unsafe.Pointer(unsafe.SliceData(b))), C.uint32_t(len(b)), C.bool(hasErr), (*C.int32_t)(unsafe.Pointer(stop))))
		if n == math.MaxUint32 {
			return nil
		}
		if n <= uint32(len(b)) {
			return b[:n]
		}
		want = n
	}
}

func putRecs(buf *[]tsRec) {
	if cap(*buf) <= tsRecsKeep {
		tsRecs.Put(buf)
	}
}
