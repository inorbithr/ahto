package parse

import (
	"context"
	"fmt"
	"time"

	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// Syntax is the syntax tree of one blob.
type Syntax struct {
	Nodes  []Node
	Status string // lake.ParseOK or lake.ParseSyntaxError
	Error  string // the first syntax error
	Parser string
	// Stored is whether the tree came from syntax_nodes; else it was parsed now.
	Stored bool
}

// TooManyNodesError is a syntax tree with more nodes than its reader takes.
// Nodes is 0 when the parse gave up before it knew the number.
type TooManyNodesError struct{ Nodes, Most int64 }

func (e *TooManyNodesError) Error() string {
	if e.Nodes == 0 {
		return fmt.Sprintf("the syntax tree has more than %d nodes, or takes more parser work or memory than one of that size may", e.Most)
	}
	return fmt.Sprintf("the syntax tree has %d nodes, more than %d", e.Nodes, e.Most)
}

// Load is the syntax tree of blob: from syntax_tree when the lake holds its nodes, else
// parsed as lang from the bytes read gives. A tree of more than most nodes is a *TooManyNodesError (0: any
// number): one that is stored is not read then, and one that is parsed is given up early (Options.MaxNodes). A blob that gets
// no turn to be parsed within wait (0: any time) is ErrBusy.
func Load(ctx context.Context, e *query.Engine, blob, lang string, most int64, wait time.Duration, read func() ([]byte, error)) (*Syntax, error) {
	st, err := e.SQL(ctx, `SELECT status, error, parser, nodes FROM parse_status
WHERE blob_oid = ? AND status IN ('ok', 'syntax_error') AND nodes > 0 LIMIT 1`, blob)
	if err != nil {
		return nil, err
	}
	if len(st.Rows) == 1 {
		if n, _ := st.Rows[0][3].(int64); most > 0 && n > most {
			return nil, &TooManyNodesError{Nodes: n, Most: most}
		}
		res, err := e.SQL(ctx, `SELECT node_idx, parent_idx, depth, kind, name, name_raw, start_byte, end_byte
FROM syntax_tree WHERE blob_oid = ? ORDER BY node_idx`, blob)
		if err != nil {
			return nil, err
		}
		if len(res.Rows) > 0 {
			out := &Syntax{Stored: true, Nodes: make([]Node, len(res.Rows))}
			out.Status, _ = st.Rows[0][0].(string)
			out.Error, _ = st.Rows[0][1].(string)
			out.Parser, _ = st.Rows[0][2].(string)
			for i, r := range res.Rows {
				if r[0].(int64) != int64(i) {
					return nil, fmt.Errorf("parse: syntax_nodes of %s: node %d at place %d", blob, r[0], i)
				}
				n := Node{Parent: -1, Depth: r[2].(int32), Kind: r[3].(string), Start: i32(int(r[6].(int64))), End: i32(int(r[7].(int64)))}
				if p, ok := r[1].(int64); ok {
					n.Parent = i32(int(p))
				}
				switch {
				case r[4] != nil:
					n.Name, n.HasName = r[4].(string), true
				case r[5] != nil:
					n.Name, n.HasName = string(r[5].([]byte)), true
				}
				out.Nodes[i] = n
			}
			return out, nil
		}
	}
	src, err := read()
	if err != nil {
		return nil, err
	}
	r, err := parseWait(ctx, wait, lang, src, Options{Nodes: true, MaxNodes: int(most)})
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, fmt.Errorf("parse: %s is not a language this build parses", lang)
	}
	if r.TooLarge {
		return nil, &TooManyNodesError{Most: most}
	}
	return &Syntax{Nodes: r.Nodes, Status: r.Status, Error: r.Error, Parser: ParserOf(lang)}, nil
}

// Parsed is whether status is of a blob that was parsed, not skipped.
func Parsed(status string) bool { return status == lake.ParseOK || status == lake.ParseSyntaxError }
