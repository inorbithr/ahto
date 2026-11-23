// Command layout lays out a squarified treemap city (directories as plates, files as boxes)
// from Parquet that `ahto query export` wrote, and writes Arrow IPC. Throwaway feasibility code.
//
// Head mode (default): reads files.parquet (the head tree) and writes one stream with the
// input columns plus x, y, z, w, d, h as float32.
//
// History mode (-history): reads history.parquet (every first-parent change since 2008),
// follows exact moves so a file keeps its building, lays out the union of all paths once
// (weight: the most lines a file ever had, with a floor) with roads between directory
// plates, and writes a static layout stream, a compact events stream (box, week, lines,
// author, flags) and a small JSON with the authors and per-week commit counts.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/apache/arrow-go/v18/parquet"
	"github.com/apache/arrow-go/v18/parquet/compress"
	"github.com/apache/arrow-go/v18/parquet/file"
	"github.com/apache/arrow-go/v18/parquet/pqarrow"
)

type file_ struct {
	path, lang  string
	size, lines int64
	churn       int32
	last        int64
	hasLines    bool
	cat         uint8 // history mode: 0 code, 1 test (park), 2 docs (library), 3 industrial
	born        int   // history mode: week the file first appeared
}

type node struct {
	name     string
	file     int // index into files, -1 for a directory
	weight   float64
	children []*node
	kids     map[string]*node
}

type box struct{ x, y, z, w, d, h float32 }

// city is what place collects: one row per box, directories (rowFile -1) and files.
type city struct {
	boxes    []box
	rowFile  []int
	rowDepth []int
	rowPath  []string
}

// style is what differs between the head city and the time-lapse city.
type style struct {
	weight func(file_) float64 // a file's share of its directory
	plateH float64             // height of one directory plate
	road   func(depth int) float64
}

const (
	pad     = 0.6  // border kept inside a directory plate, in world units
	worldW  = 1000 // side of the whole city
	gapFrac = 0.12 // fraction of a file cell left empty around the box
)

var headStyle = style{
	weight: func(f file_) float64 { return math.Max(float64(f.size), 256) }, // empty files still show
	plateH: 0.25,
	road:   func(int) float64 { return 0 },
}

// lineFloor keeps small files visible in the time-lapse city.
const lineFloor = 40

var historyStyle = style{
	weight: func(f file_) float64 { return math.Max(float64(f.lines), lineFloor) },
	plateH: 0.12,
	// The gap left between sibling directories: avenues between top-level blocks, streets
	// below, alleys deeper down.
	road: func(depth int) float64 {
		switch depth {
		case 1:
			return 14
		case 2:
			return 8
		case 3:
			return 4.5
		case 4:
			return 2.5
		}
		return 1.2
	},
}

func main() {
	in := flag.String("in", "files.parquet", "input Parquet")
	out := flag.String("out", "city.arrow", "output Arrow IPC stream")
	times := flag.Int("times", 1, "duplicate the rows n times (as n side by side cities)")
	history := flag.Bool("history", false, "time-lapse mode: -in is history.parquet")
	events := flag.String("events", "city2-events.arrow", "history mode: output events stream")
	meta := flag.String("meta", "city2-meta.json", "history mode: output authors and weekly counts")
	flag.Parse()
	var err error
	if *history {
		err = runHistory(*in, *out, *events, *meta)
	} else {
		err = run(*in, *out, *times)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(in, out string, times int) error {
	t0 := time.Now()
	files, err := read(in)
	if err != nil {
		return err
	}
	tRead := time.Since(t0)

	t1 := time.Now()
	var all []file_
	for k := range times {
		for _, f := range files {
			if times > 1 {
				f.path = fmt.Sprintf("copy%d/%s", k, f.path)
			}
			all = append(all, f)
		}
	}
	c := layout(all, headStyle)
	tLayout := time.Since(t1)

	t2 := time.Now()
	n, err := write(out, all, c)
	if err != nil {
		return err
	}
	fmt.Printf("files=%d instances=%d read=%v layout=%v write=%v\n", len(all), n, tRead, tLayout, time.Since(t2))
	return nil
}

// layout builds the directory tree and places it in the worldW square.
func layout(files []file_, st style) *city {
	c := &city{}
	place(build(files, st), 0, 0, worldW, worldW, 0, "", c, files, st)
	return c
}

// scan reads a Parquet file and calls fn for each row with typed column getters.
func scan(path string, fn func(r row)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	pf, err := file.NewParquetReader(f)
	if err != nil {
		return err
	}
	fr, err := pqarrow.NewFileReader(pf, pqarrow.ArrowReadProperties{BatchSize: 1 << 16}, memory.DefaultAllocator)
	if err != nil {
		return err
	}
	tbl, err := fr.ReadTable(context.Background())
	if err != nil {
		return err
	}
	defer tbl.Release()
	tr := array.NewTableReader(tbl, 1<<16)
	defer tr.Release()
	col := map[string]int{}
	for i, fld := range tbl.Schema().Fields() {
		col[fld.Name] = i
	}
	for tr.Next() {
		rec := tr.RecordBatch()
		for i := range int(rec.NumRows()) {
			fn(row{rec, col, i})
		}
	}
	return tr.Err()
}

type row struct {
	rec arrow.RecordBatch
	col map[string]int
	i   int
}

func (r row) str(name string) string {
	a := r.rec.Column(r.col[name]).(*array.String)
	if a.IsNull(r.i) {
		return ""
	}
	return a.Value(r.i)
}

func (r row) i64(name string) (int64, bool) {
	switch a := r.rec.Column(r.col[name]).(type) {
	case *array.Int64:
		return a.Value(r.i), a.IsValid(r.i)
	case *array.Int32:
		return int64(a.Value(r.i)), a.IsValid(r.i)
	case *array.Int16:
		return int64(a.Value(r.i)), a.IsValid(r.i)
	}
	return 0, false
}

func (r row) flag(name string) bool {
	a, ok := r.rec.Column(r.col[name]).(*array.Boolean)
	return ok && a.IsValid(r.i) && a.Value(r.i)
}

func read(path string) ([]file_, error) {
	var out []file_
	err := scan(path, func(r row) {
		var f file_
		f.path = r.str("path")
		f.lang = r.str("language")
		f.size, _ = r.i64("size")
		f.lines, f.hasLines = r.i64("lines")
		c, _ := r.i64("churn")
		f.churn = int32(c)
		f.last, _ = r.i64("last_ts")
		out = append(out, f)
	})
	return out, err
}

// build makes the directory tree; a file weighs st.weight, a directory the sum of its children.
func build(files []file_, st style) *node {
	root := &node{file: -1, kids: map[string]*node{}}
	for i, f := range files {
		parts := strings.Split(f.path, "/")
		n := root
		for _, p := range parts[:len(parts)-1] {
			c := n.kids[p]
			if c == nil {
				c = &node{name: p, file: -1, kids: map[string]*node{}}
				n.kids[p] = c
				n.children = append(n.children, c)
			}
			n = c
		}
		n.children = append(n.children, &node{name: parts[len(parts)-1], file: i, weight: st.weight(f)})
	}
	var sum func(*node) float64
	sum = func(n *node) float64 {
		if n.file >= 0 {
			return n.weight
		}
		n.weight = 0
		for _, c := range n.children {
			n.weight += sum(c)
		}
		sort.Slice(n.children, func(a, b int) bool { return n.children[a].weight > n.children[b].weight })
		n.kids = nil
		return n.weight
	}
	sum(root)
	return root
}

// place lays out n in the rectangle (x, z, w, d) and appends a row per box. Sibling
// directories are shrunk by half of st.road on each side, which leaves a road between them.
func place(n *node, x, z, w, d float64, depth int, path string, c *city, files []file_, st style) {
	y := float64(depth) * st.plateH
	if n.file >= 0 {
		f := files[n.file]
		gw, gd := w*gapFrac, d*gapFrac
		lines := float64(f.lines)
		if !f.hasLines {
			lines = float64(f.size) / 40 // binary: a guess so it still has a height
		}
		h := 1 + 6*math.Log2(1+lines)
		c.boxes = append(c.boxes, box{float32(x + w/2), float32(y), float32(z + d/2), float32(math.Max(w-2*gw, 0.05)), float32(math.Max(d-2*gd, 0.05)), float32(h)})
		c.rowFile = append(c.rowFile, n.file)
		c.rowDepth = append(c.rowDepth, depth)
		c.rowPath = append(c.rowPath, f.path)
		return
	}
	if depth > 0 {
		c.boxes = append(c.boxes, box{float32(x + w/2), float32(y), float32(z + d/2), float32(w), float32(d), float32(st.plateH)})
		c.rowFile = append(c.rowFile, -1)
		c.rowDepth = append(c.rowDepth, depth)
		c.rowPath = append(c.rowPath, path+"/")
		p := math.Min(pad, math.Min(w, d)*0.08)
		x, z, w, d = x+p, z+p, w-2*p, d-2*p
	}
	rects := squarify(n.children, x, z, w, d)
	for i, ch := range n.children {
		r := rects[i]
		if ch.file < 0 {
			if g := math.Min(st.road(depth+1)/2, math.Min(r[2], r[3])*0.2); g > 0 {
				r = [4]float64{r[0] + g, r[1] + g, r[2] - 2*g, r[3] - 2*g}
			}
		}
		cp := ch.name
		if path != "" {
			cp = path + "/" + ch.name
		}
		place(ch, r[0], r[1], r[2], r[3], depth+1, cp, c, files, st)
	}
}

// squarify is the squarified treemap of Bruls, Huizing and van Wijk (2000): children are
// sorted by weight, descending; it returns x, z, w, d per child.
func squarify(kids []*node, x, z, w, d float64) [][4]float64 {
	out := make([][4]float64, len(kids))
	total := 0.0
	for _, k := range kids {
		total += k.weight
	}
	if total == 0 || w <= 0 || d <= 0 {
		return out
	}
	scale := w * d / total
	i := 0
	for i < len(kids) {
		short := math.Min(w, d)
		// grow the row while the worst aspect ratio improves
		j, rowSum := i, 0.0
		worst := math.Inf(1)
		for j < len(kids) {
			a := kids[j].weight * scale
			s := rowSum + a
			minA, maxA := a, a
			for k := i; k < j; k++ {
				ak := kids[k].weight * scale
				minA, maxA = math.Min(minA, ak), math.Max(maxA, ak)
			}
			wr := math.Max(short*short*maxA/(s*s), s*s/(short*short*minA))
			if wr > worst {
				break
			}
			worst, rowSum = wr, s
			j++
		}
		thick := rowSum / short
		off := 0.0
		for k := i; k < j; k++ {
			l := kids[k].weight * scale / thick
			if w >= d { // column on the left, stacked along z
				out[k] = [4]float64{x, z + off, thick, l}
			} else { // row on top, along x
				out[k] = [4]float64{x + off, z, l, thick}
			}
			off += l
		}
		if w >= d {
			x, w = x+thick, w-thick
		} else {
			z, d = z+thick, d-thick
		}
		i = j
	}
	return out
}

// save writes one record batch as an Arrow IPC stream, or as Parquet when out ends in .parquet.
func save(out string, rec arrow.RecordBatch) error {
	fh, err := os.Create(out)
	if err != nil {
		return err
	}
	defer fh.Close()
	if strings.HasSuffix(out, ".parquet") {
		props := parquet.NewWriterProperties(parquet.WithCompression(compress.Codecs.Zstd))
		return pqarrow.WriteTable(array.NewTableFromRecords(rec.Schema(), []arrow.RecordBatch{rec}), fh, 1<<20, props, pqarrow.DefaultWriterProps())
	}
	w := ipc.NewWriter(fh, ipc.WithSchema(rec.Schema()), ipc.WithAllocator(memory.DefaultAllocator))
	if err := w.Write(rec); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return fh.Close()
}

func write(out string, files []file_, c *city) (int, error) {
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "path", Type: arrow.BinaryTypes.String},
		{Name: "kind", Type: arrow.PrimitiveTypes.Uint8}, // 0 file, 1 directory
		{Name: "depth", Type: arrow.PrimitiveTypes.Uint8},
		{Name: "language", Type: &arrow.DictionaryType{IndexType: arrow.PrimitiveTypes.Int16, ValueType: arrow.BinaryTypes.String}},
		{Name: "size", Type: arrow.PrimitiveTypes.Int64},
		{Name: "lines", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		{Name: "churn", Type: arrow.PrimitiveTypes.Int32},
		{Name: "last_ts", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		{Name: "x", Type: arrow.PrimitiveTypes.Float32},
		{Name: "y", Type: arrow.PrimitiveTypes.Float32},
		{Name: "z", Type: arrow.PrimitiveTypes.Float32},
		{Name: "w", Type: arrow.PrimitiveTypes.Float32},
		{Name: "d", Type: arrow.PrimitiveTypes.Float32},
		{Name: "h", Type: arrow.PrimitiveTypes.Float32},
	}, nil)
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	for i, bx := range c.boxes {
		b.Field(0).(*array.StringBuilder).Append(c.rowPath[i])
		b.Field(2).(*array.Uint8Builder).Append(uint8(min(c.rowDepth[i], 255)))
		lang := b.Field(3).(*array.BinaryDictionaryBuilder)
		if fi := c.rowFile[i]; fi >= 0 {
			f := files[fi]
			b.Field(1).(*array.Uint8Builder).Append(0)
			if f.lang == "" {
				lang.AppendNull()
			} else if err := lang.AppendString(f.lang); err != nil {
				return 0, err
			}
			b.Field(4).(*array.Int64Builder).Append(f.size)
			if f.hasLines {
				b.Field(5).(*array.Int64Builder).Append(f.lines)
			} else {
				b.Field(5).(*array.Int64Builder).AppendNull()
			}
			b.Field(6).(*array.Int32Builder).Append(f.churn)
			if f.last > 0 {
				b.Field(7).(*array.Int64Builder).Append(f.last)
			} else {
				b.Field(7).(*array.Int64Builder).AppendNull()
			}
		} else {
			b.Field(1).(*array.Uint8Builder).Append(1)
			lang.AppendNull()
			b.Field(4).(*array.Int64Builder).Append(0)
			b.Field(5).(*array.Int64Builder).AppendNull()
			b.Field(6).(*array.Int32Builder).Append(0)
			b.Field(7).(*array.Int64Builder).AppendNull()
		}
		for k, v := range []float32{bx.x, bx.y, bx.z, bx.w, bx.d, bx.h} {
			b.Field(8 + k).(*array.Float32Builder).Append(v)
		}
	}
	rec := b.NewRecordBatch()
	defer rec.Release()
	return len(c.boxes), save(out, rec)
}

// hrow is one row of history.parquet.
type hrow struct {
	seq, week                 int
	path, status, from, lang  string
	author                    string
	lines                     int64
	fix, vend, gen, test, doc bool
}

// event is one change of one building, in first-parent order.
type event struct {
	file   int // index into history.files (the building)
	week   int
	lines  int32 // -1: deleted
	author int
	fix    bool
	added  bool
}

// history is the time-lapse input folded into buildings.
type history struct {
	files   []file_
	died    []int // week the building was last deleted, -1 if it stands at head
	events  []event
	authors []string
	commits []int // commits per week
	top     []int // the author with the most commits per week, -1 for none
}

// readHistory reads history.parquet (oldest commit has the highest seq) and follows exact
// moves: an added path with a from_path takes over the building of that path, so the
// src/pkg to src move of 2014 keeps every building where it stands. A path that comes back
// after a delete gets its old building back.
func readHistory(in string) (*history, error) {
	var rows []hrow
	err := scan(in, func(r row) {
		seq, _ := r.i64("seq")
		week, _ := r.i64("week")
		lines, _ := r.i64("lines")
		rows = append(rows, hrow{int(seq), int(week), r.str("path"), r.str("status"), r.str("from_path"),
			r.str("language"), r.str("author"), lines, r.flag("fix"), r.flag("vendored"), r.flag("generated"), r.flag("test"), r.flag("docs")})
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(rows, func(a, b int) bool { return rows[a].seq > rows[b].seq })

	h := &history{}
	alive := map[string]int{} // path -> building, while the path exists
	dead := map[string]int{}  // path -> building last deleted at that path
	authorID := map[string]int{}
	type wa struct{ week, author int }
	perWeek := map[wa]int{}
	moved := map[string]bool{}
	for i := 0; i < len(rows); {
		j := i
		for j < len(rows) && rows[j].seq == rows[i].seq {
			j++
		}
		commit := rows[i:j]
		i = j
		week := commit[0].week
		aid, ok := authorID[commit[0].author]
		if !ok {
			aid = len(h.authors)
			authorID[commit[0].author] = aid
			h.authors = append(h.authors, commit[0].author)
		}
		for week >= len(h.commits) {
			h.commits = append(h.commits, 0)
		}
		h.commits[week]++
		perWeek[wa{week, aid}]++
		fix := commit[0].fix

		// Moves first, so the delete of the old path in the same commit is not a demolition.
		clear(moved)
		for _, r := range commit {
			if r.status == "A" && r.from != "" {
				if id, ok := alive[r.from]; ok {
					delete(alive, r.from)
					alive[r.path] = id
					h.files[id].path = r.path
					moved[r.from] = true
				}
			}
		}
		for _, r := range commit {
			if (r.status == "D" && moved[r.path]) || (r.status == "A" && r.from != "" && moved[r.from]) {
				continue
			}
			id, ok := alive[r.path]
			if !ok {
				if r.status == "D" {
					continue // never saw it added
				}
				if id, ok = dead[r.path]; ok {
					delete(dead, r.path)
				} else {
					h.files = append(h.files, file_{path: r.path, born: week, hasLines: true})
					h.died = append(h.died, -1)
					id = len(h.files) - 1
				}
				alive[r.path] = id
			}
			f := &h.files[id]
			ev := event{file: id, week: week, author: aid, fix: fix, added: r.status == "A"}
			if r.status == "D" {
				ev.lines = -1
				delete(alive, r.path)
				dead[r.path] = id
				h.died[id] = week
			} else {
				ev.lines = int32(min(r.lines, math.MaxInt32))
				f.lines = max(f.lines, r.lines)
				h.died[id] = -1
				if r.lang != "" {
					f.lang = r.lang
				}
				f.cat = category(r.path, r.vend, r.gen, r.test, r.doc)
			}
			f.churn++
			h.events = append(h.events, ev)
		}
	}
	h.top = make([]int, len(h.commits))
	best := make([]int, len(h.commits))
	for k := range h.top {
		h.top[k] = -1
	}
	for k, n := range perWeek {
		if n > best[k.week] || (n == best[k.week] && k.author < h.top[k.week]) {
			best[k.week], h.top[k.week] = n, k.author
		}
	}
	return h, nil
}

// category: 3 industrial (vendored, generated, testdata), 1 park (tests), 2 library (docs), 0 code.
func category(p string, vendored, generated, test, docs bool) uint8 {
	switch {
	case vendored || generated || strings.Contains(p, "/testdata/") || strings.HasPrefix(p, "testdata/") || strings.Contains(p, "/vendor/"):
		return 3
	case test || strings.HasPrefix(p, "test/") || strings.HasSuffix(p, "_test.go"):
		return 1
	case docs || strings.HasPrefix(p, "doc/") || path.Ext(p) == ".md":
		return 2
	}
	return 0
}

func runHistory(in, out, eventsOut, metaOut string) error {
	t0 := time.Now()
	h, err := readHistory(in)
	if err != nil {
		return err
	}
	tRead := time.Since(t0)
	t1 := time.Now()
	c := layout(h.files, historyStyle)
	tLayout := time.Since(t1)

	t2 := time.Now()
	// Row of each building in the layout, and the life span of each plate: born with its
	// first file, gone when its last file is gone (65535: still standing).
	rowOf := make([]int, len(h.files))
	born := make([]int, len(c.boxes))
	gone := make([]int, len(c.boxes))
	var stack []int // open plate rows by depth
	for i := range c.boxes {
		d := c.rowDepth[i]
		for len(stack) > 0 && c.rowDepth[stack[len(stack)-1]] >= d {
			stack = stack[:len(stack)-1]
		}
		if fi := c.rowFile[i]; fi >= 0 {
			rowOf[fi] = i
			born[i] = h.files[fi].born
			gone[i] = h.died[fi]
			if gone[i] < 0 {
				gone[i] = 65535
			}
			for _, p := range stack {
				born[p] = min(born[p], born[i])
				gone[p] = max(gone[p], gone[i])
			}
		} else {
			born[i], gone[i] = 65535, 0
			stack = append(stack, i)
		}
	}

	schema := arrow.NewSchema([]arrow.Field{
		{Name: "path", Type: arrow.BinaryTypes.String},
		{Name: "kind", Type: arrow.PrimitiveTypes.Uint8}, // 0 file, 1 directory
		{Name: "depth", Type: arrow.PrimitiveTypes.Uint8},
		{Name: "language", Type: &arrow.DictionaryType{IndexType: arrow.PrimitiveTypes.Int16, ValueType: arrow.BinaryTypes.String}},
		{Name: "category", Type: arrow.PrimitiveTypes.Uint8},
		{Name: "max_lines", Type: arrow.PrimitiveTypes.Int32},
		{Name: "born", Type: arrow.PrimitiveTypes.Uint16},
		{Name: "gone", Type: arrow.PrimitiveTypes.Uint16},
		{Name: "x", Type: arrow.PrimitiveTypes.Float32},
		{Name: "y", Type: arrow.PrimitiveTypes.Float32},
		{Name: "z", Type: arrow.PrimitiveTypes.Float32},
		{Name: "w", Type: arrow.PrimitiveTypes.Float32},
		{Name: "d", Type: arrow.PrimitiveTypes.Float32},
	}, nil)
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	for i, bx := range c.boxes {
		b.Field(0).(*array.StringBuilder).Append(c.rowPath[i])
		b.Field(2).(*array.Uint8Builder).Append(uint8(min(c.rowDepth[i], 255)))
		lang := b.Field(3).(*array.BinaryDictionaryBuilder)
		if fi := c.rowFile[i]; fi >= 0 {
			f := h.files[fi]
			b.Field(1).(*array.Uint8Builder).Append(0)
			if f.lang == "" {
				lang.AppendNull()
			} else if err := lang.AppendString(f.lang); err != nil {
				return err
			}
			b.Field(4).(*array.Uint8Builder).Append(f.cat)
			b.Field(5).(*array.Int32Builder).Append(int32(min(f.lines, math.MaxInt32)))
		} else {
			b.Field(1).(*array.Uint8Builder).Append(1)
			lang.AppendNull()
			b.Field(4).(*array.Uint8Builder).Append(0)
			b.Field(5).(*array.Int32Builder).Append(0)
		}
		b.Field(6).(*array.Uint16Builder).Append(uint16(born[i]))
		b.Field(7).(*array.Uint16Builder).Append(uint16(gone[i]))
		for k, v := range []float32{bx.x, bx.y, bx.z, bx.w, bx.d} {
			b.Field(8 + k).(*array.Float32Builder).Append(v)
		}
	}
	rec := b.NewRecordBatch()
	defer rec.Release()
	if err := save(out, rec); err != nil {
		return err
	}

	es := arrow.NewSchema([]arrow.Field{
		{Name: "box", Type: arrow.PrimitiveTypes.Uint32}, // row in the layout stream
		{Name: "week", Type: arrow.PrimitiveTypes.Uint16},
		{Name: "lines", Type: arrow.PrimitiveTypes.Int32}, // -1: deleted
		{Name: "author", Type: arrow.PrimitiveTypes.Uint16},
		{Name: "flags", Type: arrow.PrimitiveTypes.Uint8}, // 1 fix, 2 added
	}, nil)
	eb := array.NewRecordBuilder(memory.DefaultAllocator, es)
	defer eb.Release()
	for _, e := range h.events {
		eb.Field(0).(*array.Uint32Builder).Append(uint32(rowOf[e.file]))
		eb.Field(1).(*array.Uint16Builder).Append(uint16(e.week))
		eb.Field(2).(*array.Int32Builder).Append(e.lines)
		eb.Field(3).(*array.Uint16Builder).Append(uint16(e.author))
		var fl uint8
		if e.fix {
			fl |= 1
		}
		if e.added {
			fl |= 2
		}
		eb.Field(4).(*array.Uint8Builder).Append(fl)
	}
	erec := eb.NewRecordBatch()
	defer erec.Release()
	if err := save(eventsOut, erec); err != nil {
		return err
	}

	meta, err := json.Marshal(map[string]any{
		"week0": "2008-01-07", "weeks": len(h.commits), "commits": h.commits, "top": h.top, "authors": h.authors,
	})
	if err != nil {
		return err
	}
	if err := os.WriteFile(metaOut, meta, 0o644); err != nil {
		return err
	}
	fmt.Printf("events=%d buildings=%d boxes=%d authors=%d weeks=%d read=%v layout=%v write=%v\n",
		len(h.events), len(h.files), len(c.boxes), len(h.authors), len(h.commits), tRead, tLayout, time.Since(t2))
	return nil
}
