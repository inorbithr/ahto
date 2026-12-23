//go:build cgo

package parse

/*
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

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
TSTree *ts_parser_parse_string(TSParser *, const TSTree *, const char *, uint32_t);

// ahto_ts_parse parses the n bytes at s. tree-sitter reads them only during the call and
// the tree keeps no pointer to them.
static TSTree *ahto_ts_parse(TSParser *p, const char *s, uint32_t n) {
	return ts_parser_parse_string(p, NULL, n ? s : "", n);
}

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

void ts_tree_delete(TSTree *);

typedef struct { const char *s; uint32_t n; uint64_t checks; } ahto_job;

// ahto_ts_read hands out the source in pieces, and each one is a check: a scanner that reads
// to the end of the file again for every token asks for no progress check while it does. Once
// the checks are spent the source ends here.
static const char *ahto_ts_read(void *payload, uint32_t i, TSPoint at, uint32_t *len) {
	enum { piece = 512 };
	ahto_job *j = payload;
	(void)at;
	*len = 0;
	if (i >= j->n || j->checks == 0) return "";
	j->checks--;
	*len = j->n - i < piece ? j->n - i : piece;
	return j->s + i;
}

// ahto_ts_spent stops a parse whose checks are spent.
static bool ahto_ts_spent(TSParseState *st) {
	ahto_job *j = st->payload;
	if (j->checks > 0) j->checks--;
	return j->checks == 0;
}

// ahto_ts_parse_bounded is ahto_ts_parse that gives up, with NULL, after checks progress
// checks: tree-sitter makes one per 100 parse operations, and ahto_ts_read one per piece.
static TSTree *ahto_ts_parse_bounded(TSParser *p, const char *s, uint32_t n, uint64_t checks) {
	ahto_job j = {s, n, checks};
	TSInput in = {&j, ahto_ts_read, 0, NULL};
	TSParseOptions o = {&j, ahto_ts_spent};
	TSTree *t = ts_parser_parse_with_options(p, NULL, in, o);
	if (t != NULL && j.checks == 0) { // the source may have ended early
		ts_tree_delete(t);
		t = NULL;
	}
	return t;
}

static void ahto_ts_libc_alloc(void) { ts_set_allocator(NULL, NULL, NULL, NULL); }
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
// only the first cap are written and the caller tries again with room for all.
static uint32_t ahto_ts_flatten(TSNode root, ahto_rec *out, uint32_t cap, bool has_err) {
	TSTreeCursor c = ts_tree_cursor_new(root);
	uint32_t n = 0, cur = 0, parent = UINT32_MAX, depth = 0;
	bool more;
	for (;;) {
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

// parseSource parses src with p in one cgo call, or returns nil when tree-sitter gives no
// tree. go-tree-sitter v0.25.0's Parser.Parse hands tree-sitter a read callback from C
// into Go that copies the rest of the source into a Go string and again into C memory on
// each call, kept until the parse ends: 177 MB of Go allocations for tokio's parse, and as
// much C memory (2026-11-30). tree-sitter only reads the source during the call, so the
// Go bytes are passed as they are: they hold no Go pointers.
func parseSource(p *ts.Parser, src []byte) *ts.Tree {
	cp := *(**C.TSParser)(unsafe.Pointer(p))
	t := C.ahto_ts_parse(cp, (*C.char)(unsafe.Pointer(unsafe.SliceData(src))), C.uint32_t(len(src))) //nolint:gosec // G115: len(src) <= MaxSource
	return treeOf(t)
}

// parseBounded is parseSource with a limit of parser work: it gives no tree once
// tree-sitter has made checks progress checks or reads of the source, and p is ready for the next source. A count,
// not a clock, so that one blob parses to the same rows on every machine.
func parseBounded(p *ts.Parser, src []byte, checks uint64) *ts.Tree {
	if len(src) == 0 {
		return parseSource(p, src)
	}
	cp := *(**C.TSParser)(unsafe.Pointer(p))
	t := C.ahto_ts_parse_bounded(cp, (*C.char)(unsafe.Pointer(unsafe.SliceData(src))), C.uint32_t(len(src)), C.uint64_t(checks)) //nolint:gosec // G115: len(src) <= MaxSource
	if t == nil {
		p.Reset()
	}
	return treeOf(t)
}

func treeOf(t *C.TSTree) *ts.Tree {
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
// gives buf back to tsRecs.
func flatten(root *ts.Node, hasErr bool) (recs []tsRec, buf *[]tsRec) {
	buf = tsRecs.Get().(*[]tsRec)
	return flattenInto(root, hasErr, buf, 0), buf
}

// flattenInto is flatten into buf, sized for want records first (tree-sitter's
// descendant count when want is 0).
func flattenInto(root *ts.Node, hasErr bool, buf *[]tsRec, want uint32) []tsRec {
	node := *(*C.TSNode)(unsafe.Pointer(root))
	if want == 0 {
		want = uint32(C.ahto_ts_count(node))
	}
	for {
		if uint32(cap(*buf)) < want {
			*buf = make([]tsRec, want)
		}
		b := (*buf)[:cap(*buf)]
		n := uint32(C.ahto_ts_flatten(node, (*C.ahto_rec)(unsafe.Pointer(unsafe.SliceData(b))), C.uint32_t(len(b)), C.bool(hasErr)))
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
