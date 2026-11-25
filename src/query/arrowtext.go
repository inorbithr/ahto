package query

import (
	"fmt"
	"strings"

	goarrow "github.com/apache/arrow-go/v18/arrow"
)

// textArray is an Arrow column of text: array.String, array.LargeString and
// array.StringView all have Value.
type textArray interface {
	goarrow.Array
	Value(i int) string
}

// columnText is a text column of a record batch as Go strings, copied out of the batch
// in one piece, so they outlive it: one allocation for the text and one for the slice,
// where scanning the rows through database/sql makes several per cell. A NULL is "";
// the column's IsNull tells it from an empty text.
func columnText(a goarrow.Array) ([]string, error) {
	s, ok := a.(textArray)
	if !ok {
		return nil, fmt.Errorf("query: a column of %s, want text", a.DataType())
	}
	n, size := s.Len(), 0
	for i := range n {
		size += len(s.Value(i))
	}
	var b strings.Builder
	b.Grow(size)
	for i := range n {
		b.WriteString(s.Value(i))
	}
	all, out, off := b.String(), make([]string, n), 0
	for i := range n {
		l := len(s.Value(i))
		out[i], off = all[off:off+l], off+l
	}
	return out, nil
}
