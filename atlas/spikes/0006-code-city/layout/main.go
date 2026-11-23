// Command layout reads the head-tree Parquet that `ahto query export` wrote, lays out a
// squarified treemap city (directories as plates, files as boxes) and writes one Arrow IPC
// stream with the input columns plus x, y, z, w, d, h as float32. Throwaway feasibility code.
package main

import (
	"context"
	"flag"
	"fmt"
	"math"
	"os"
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
}

type node struct {
	name     string
	file     int // index into files, -1 for a directory
	weight   float64
	children []*node
	kids     map[string]*node
}

type box struct{ x, y, z, w, d, h float32 }

const (
	pad     = 0.6  // border kept inside a directory plate, in world units
	plateH  = 0.25 // height of one directory plate
	worldW  = 1000 // side of the whole city
	gapFrac = 0.12 // fraction of a file cell left empty around the box
)

func main() {
	in := flag.String("in", "files.parquet", "input Parquet")
	out := flag.String("out", "city.arrow", "output Arrow IPC stream")
	times := flag.Int("times", 1, "duplicate the rows n times (as n side by side cities)")
	flag.Parse()
	if err := run(*in, *out, *times); err != nil {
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
	root := build(all)
	var boxes []box
	var rowFile []int // -1 for a directory plate
	var rowDepth []int
	var rowPath []string
	place(root, 0, 0, worldW, worldW, 0, "", &boxes, &rowFile, &rowDepth, &rowPath, all)
	tLayout := time.Since(t1)

	t2 := time.Now()
	n, err := write(out, all, boxes, rowFile, rowDepth, rowPath)
	if err != nil {
		return err
	}
	fmt.Printf("files=%d instances=%d read=%v layout=%v write=%v\n", len(all), n, tRead, tLayout, time.Since(t2))
	return nil
}

func read(path string) ([]file_, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	pf, err := file.NewParquetReader(f)
	if err != nil {
		return nil, err
	}
	fr, err := pqarrow.NewFileReader(pf, pqarrow.ArrowReadProperties{BatchSize: 1 << 16}, memory.DefaultAllocator)
	if err != nil {
		return nil, err
	}
	tbl, err := fr.ReadTable(context.Background())
	if err != nil {
		return nil, err
	}
	defer tbl.Release()
	tr := array.NewTableReader(tbl, 1<<16)
	defer tr.Release()
	col := map[string]int{}
	for i, fld := range tbl.Schema().Fields() {
		col[fld.Name] = i
	}
	var out []file_
	for tr.Next() {
		rec := tr.RecordBatch()
		str := func(name string, i int) string {
			a := rec.Column(col[name]).(*array.String)
			if a.IsNull(i) {
				return ""
			}
			return a.Value(i)
		}
		i64 := func(name string, i int) (int64, bool) {
			switch a := rec.Column(col[name]).(type) {
			case *array.Int64:
				return a.Value(i), a.IsValid(i)
			case *array.Int32:
				return int64(a.Value(i)), a.IsValid(i)
			}
			return 0, false
		}
		for i := range int(rec.NumRows()) {
			var f file_
			f.path = str("path", i)
			f.lang = str("language", i)
			f.size, _ = i64("size", i)
			f.lines, f.hasLines = i64("lines", i)
			c, _ := i64("churn", i)
			f.churn = int32(c)
			f.last, _ = i64("last_ts", i)
			out = append(out, f)
		}
	}
	return out, tr.Err()
}

// build makes the directory tree; a file weighs its size in bytes (at least 256 so empty
// files still show), a directory the sum of its children.
func build(files []file_) *node {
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
		n.children = append(n.children, &node{name: parts[len(parts)-1], file: i, weight: math.Max(float64(f.size), 256)})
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

// place lays out n in the rectangle (x, z, w, d) at height y and appends a row per box.
func place(n *node, x, z, w, d, depth float64, path string, boxes *[]box, rowFile, rowDepth *[]int, rowPath *[]string, files []file_) {
	y := depth * plateH
	if n.file >= 0 {
		f := files[n.file]
		gw, gd := w*gapFrac, d*gapFrac
		lines := float64(f.lines)
		if !f.hasLines {
			lines = float64(f.size) / 40 // binary: a guess so it still has a height
		}
		h := 1 + 6*math.Log2(1+lines)
		*boxes = append(*boxes, box{float32(x + w/2), float32(y), float32(z + d/2), float32(math.Max(w-2*gw, 0.05)), float32(math.Max(d-2*gd, 0.05)), float32(h)})
		*rowFile = append(*rowFile, n.file)
		*rowDepth = append(*rowDepth, int(depth))
		*rowPath = append(*rowPath, f.path)
		return
	}
	if depth > 0 {
		*boxes = append(*boxes, box{float32(x + w/2), float32(y), float32(z + d/2), float32(w), float32(d), plateH})
		*rowFile = append(*rowFile, -1)
		*rowDepth = append(*rowDepth, int(depth))
		*rowPath = append(*rowPath, path+"/")
		p := math.Min(pad, math.Min(w, d)*0.08)
		x, z, w, d = x+p, z+p, w-2*p, d-2*p
	}
	rects := squarify(n.children, x, z, w, d)
	for i, c := range n.children {
		r := rects[i]
		cp := c.name
		if path != "" {
			cp = path + "/" + c.name
		}
		place(c, r[0], r[1], r[2], r[3], depth+1, cp, boxes, rowFile, rowDepth, rowPath, files)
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

func write(out string, files []file_, boxes []box, rowFile, rowDepth []int, rowPath []string) (int, error) {
	mem := memory.DefaultAllocator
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
	b := array.NewRecordBuilder(mem, schema)
	defer b.Release()
	for i, bx := range boxes {
		b.Field(0).(*array.StringBuilder).Append(rowPath[i])
		b.Field(2).(*array.Uint8Builder).Append(uint8(min(rowDepth[i], 255)))
		lang := b.Field(3).(*array.BinaryDictionaryBuilder)
		if fi := rowFile[i]; fi >= 0 {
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
	fh, err := os.Create(out)
	if err != nil {
		return 0, err
	}
	if strings.HasSuffix(out, ".parquet") {
		props := parquet.NewWriterProperties(parquet.WithCompression(compress.Codecs.Zstd))
		if err := pqarrow.WriteTable(array.NewTableFromRecords(schema, []arrow.RecordBatch{rec}), fh, 1<<20, props, pqarrow.DefaultWriterProps()); err != nil {
			return 0, err
		}
		return len(boxes), nil
	}
	w := ipc.NewWriter(fh, ipc.WithSchema(schema), ipc.WithAllocator(mem))
	if err := w.Write(rec); err != nil {
		return 0, err
	}
	if err := w.Close(); err != nil {
		return 0, err
	}
	return len(boxes), fh.Close()
}
