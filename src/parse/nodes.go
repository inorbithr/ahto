// Package parse turns the source blobs of the lake into the parsing tables (symbols, imports,
// symbol_refs, calls, comments, syntax_nodes and parse_status) and serves the syntax
// tree of one file (atlas/rfc/0004, Built (Phase 3 for Go) and Built (Phase 3 for other
// languages)).
//
// Go is parsed with the standard library's go/parser, with object resolution off: the
// scope pass in golang.go resolves names for symbol_refs and calls. The other languages
// (Languages) are parsed with their tree-sitter grammars in process (treesitter.go, cgo
// builds only), with the rules per language in treesitter_lang.go.
package parse

import (
	"github.com/inorbithr/ahto/src/lake"
)

// Node is one node of a syntax tree in preorder: the tree of a file is a []Node whose
// first node is the root, and every other node's Parent is an earlier index.
type Node struct {
	Kind   string // the go/ast type, such as FuncDecl
	Parent int32  // the parent's index, -1 for the root
	Depth  int32  // 0 for the root
	Start  int32  // byte offset of the first byte
	End    int32  // byte offset after the last byte
	// Name is the name of an Ident, the literal of a BasicLit, or the operator or keyword
	// of a BinaryExpr, UnaryExpr, AssignStmt, IncDecStmt, BranchStmt or GenDecl.
	Name    string
	HasName bool
}

// NodeRows is the delta layout of a tree for syntax_nodes: no node index (the row order
// is the index), the parent as rows back, the start as the delta from the previous node.
func NodeRows(blob string, nodes []Node) []lake.SyntaxNodeRow {
	return appendNodeRows(make([]lake.SyntaxNodeRow, 0, len(nodes)), blob, nodes, 0, len(nodes))
}

// appendNodeRows appends the rows of nodes[from:to] to dst, the same rows NodeRows makes
// for them. A row's Name points at its node's Name rather than at a copy, so nodes must
// not change while the rows are in use.
func appendNodeRows(dst []lake.SyntaxNodeRow, blob string, nodes []Node, from, to int) []lake.SyntaxNodeRow {
	prev := int32(0)
	if from > 0 {
		prev = nodes[from-1].Start
	}
	for i := from; i < to; i++ {
		n := &nodes[i]
		r := lake.SyntaxNodeRow{
			BlobOID: blob, StartDelta: n.Start - prev, Len: n.End - n.Start, Depth: n.Depth, Kind: n.Kind,
		}
		if n.Parent >= 0 {
			r.ParentDelta = int32(i) - n.Parent
		}
		if n.HasName {
			r.Name, r.NameRaw = lake.TextOf(&n.Name)
		}
		prev = n.Start
		dst = append(dst, r)
	}
	return dst
}

// NodesFromRows rebuilds a tree from the syntax_nodes rows of one blob, in row order:
// what the syntax_tree view does in SQL.
func NodesFromRows(rows []lake.SyntaxNodeRow) []Node {
	nodes := make([]Node, len(rows))
	start := int32(0)
	for i, r := range rows {
		start += r.StartDelta
		n := Node{Kind: r.Kind, Parent: -1, Depth: r.Depth, Start: start, End: start + r.Len}
		if r.ParentDelta != 0 {
			n.Parent = int32(i) - r.ParentDelta
		}
		switch {
		case r.Name != nil:
			n.Name, n.HasName = *r.Name, true
		case r.NameRaw != nil:
			n.Name, n.HasName = string(r.NameRaw), true
		}
		nodes[i] = n
	}
	return nodes
}
