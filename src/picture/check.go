package picture

import (
	"slices"
	"sync"
)

// The top-level keys, by index: the kinds take their own subsets of them.
const (
	tKind = iota
	tID
	tTitle
	tText
	tFor
	tParticipants
	tSteps
	tGroups
	tFocus
	tNodes
	tEdges
	tWidth
	tHeight
	tAddress
	tShots
	tChanges
	tType
	tLabels
	tSeries
	tUnit
	tColumns
	tRows
	tCount
)

var topKeys = []string{
	"kind", "id", "title", "text", "for", "participants", "steps", "groups", "focus", "nodes",
	"edges", "width", "height", "address", "shots", "changes", "type", "labels", "series",
	"unit", "columns", "rows",
}

func bit(ks ...int) (m uint32) {
	for _, k := range ks {
		m |= 1 << uint(k)
	}
	return m
}

// allowed is the set of top-level keys each kind may have; every picture may also have
// kind, id, title, text and for.
var allowed = map[string]uint32{
	KindSequence: bit(tKind, tID, tTitle, tText, tFor, tParticipants, tSteps, tGroups, tFocus),
	KindDiagram:  bit(tKind, tID, tTitle, tText, tFor, tNodes, tEdges, tGroups, tWidth, tHeight),
	KindPage:     bit(tKind, tID, tTitle, tText, tFor, tAddress, tShots, tChanges),
	KindChart:    bit(tKind, tID, tTitle, tText, tFor, tType, tLabels, tSeries, tUnit),
	KindTable:    bit(tKind, tID, tTitle, tText, tFor, tColumns, tRows),
	KindText:     bit(tKind, tID, tTitle, tText, tFor),
}

var kinds = []string{KindSequence, KindDiagram, KindPage, KindChart, KindTable, KindText}

// checker is the scratch of one Check: pooled, so a check that passes allocates nothing.
type checker struct {
	scan
	units int
	ids   [][]byte // participants or nodes
	boxes [][]byte // a diagram's groups
	span  [tCount][2]int
}

var pool = sync.Pool{New: func() any { return new(checker) }}

// Check refuses a picture unless it is the format, whole: the JSON is valid, every kind, key,
// type and value is one the format has (RFC 0060), every part named by another exists, and
// every cap holds. It reads b in place and builds nothing. A passing check allocates
// nothing; a refusal is a *Refusal.
func Check(b []byte) error {
	if r := check(b); r != nil {
		return r
	}
	return nil
}

func check(b []byte) *Refusal {
	if len(b) > MaxBytes {
		return ref(CodeTooBig, "", "the picture is %d bytes, more than the %d allowed", len(b), MaxBytes)
	}
	c := pool.Get().(*checker)
	defer func() {
		c.b = nil
		if cap(c.arena) > 1<<16 {
			c.arena = nil
		}
		pool.Put(c)
	}()
	*c = checker{scan: scan{b: b, arena: c.arena[:0]}, ids: c.ids[:0], boxes: c.boxes[:0]}
	if rf := c.picture(); rf != nil {
		return rf
	}
	if c.peek() != 0 || c.i < len(c.b) {
		return c.bad("anything after the picture")
	}
	return nil
}

func (c *checker) unit() *Refusal {
	c.units++
	if c.units > MaxUnits {
		return ref(CodeTooManyUnits, "", "the picture has more than %d nodes, rows and items", MaxUnits)
	}
	return nil
}

func (c *checker) picture() *Refusal {
	var seen uint32
	for i := range c.span {
		c.span[i] = [2]int{-1, 0}
	}
	if rf := c.members("picture", topKeys, func(k int) *Refusal {
		seen |= 1 << uint(k)
		st, en, rf := c.skip(0)
		c.span[k] = [2]int{st, en}
		return rf
	}); rf != nil {
		return rf
	}
	end := c.i
	defer func() { c.i = end }()
	if seen&bit(tKind) == 0 {
		return ref(CodeUnknownKind, "kind", "a picture's kind is sequence, diagram, chart, table, page or text")
	}
	var kind []byte
	c.i = c.span[tKind][0]
	kind, rf := c.str("kind", 32)
	if rf != nil {
		c.i = c.span[tKind][0]
		return ref(CodeUnknownKind, "kind", "a picture's kind is sequence, diagram, chart, table, page or text")
	}
	ok, found := allowed[string(kind)]
	if !found {
		return ref(CodeUnknownKind, "kind", "a picture's kind is sequence, diagram, chart, table, page or text")
	}
	k := kinds[slices.IndexFunc(kinds, func(n string) bool { return n == string(kind) })] // the name itself, no copy
	for i, name := range topKeys {
		if seen&(1<<uint(i)) != 0 && ok&(1<<uint(i)) == 0 {
			return ref(CodeUnknownKey, name, "a %s has the key \"%s\", which Ahto does not know", k, name)
		}
	}
	if rf := c.common(seen, k == KindText); rf != nil {
		return rf
	}
	switch k {
	case KindSequence:
		return c.sequence()
	case KindDiagram:
		return c.diagram()
	case KindPage:
		return c.page()
	case KindChart:
		return c.chart()
	case KindTable:
		return c.table()
	}
	return nil
}

// at points the scanner at a top-level key's value.
func (c *checker) at(k int) { c.i = c.span[k][0] }

func (c *checker) has(k int) bool { return c.span[k][0] >= 0 }

// common checks the keys every picture may have.
func (c *checker) common(seen uint32, textRequired bool) *Refusal {
	if seen&bit(tText) != 0 {
		c.at(tText)
		if _, rf := c.str("text", MaxText); rf != nil {
			return rf
		}
	} else if textRequired {
		return ref(CodeMissing, "text", "a text picture has its text")
	}
	if textRequired && c.span[tText][1]-c.span[tText][0] <= 2 { // ""
		return ref(CodeMissing, "text", "a text picture has its text")
	}
	if c.has(tTitle) {
		c.at(tTitle)
		if _, rf := c.str("title", MaxText); rf != nil {
			return rf
		}
	}
	if c.has(tID) {
		c.at(tID)
		if _, rf := c.str("id", MaxID); rf != nil {
			return rf
		}
	}
	if c.has(tFor) {
		c.at(tFor)
		f, rf := c.str("for", 32)
		if rf != nil || !slices.ContainsFunc(OptionCodes, func(o string) bool { return o == string(f) }) {
			return ref(CodeBadFor, "for", "a picture's for is an option's code, option_one to option_four")
		}
	}
	return nil
}

// ---- the small readers ------------------------------------------------------------------

// text reads a text of at most MaxText bytes.
func (c *checker) text(field string) *Refusal {
	if c.peek() != '"' {
		return ref(CodeBadType, field, "the picture's %s must be a text", field)
	}
	_, rf := c.str(field, MaxText)
	return rf
}

// oneOf reads a text that is in list.
func (c *checker) oneOf(field, what string, list []string) *Refusal {
	if c.peek() != '"' {
		return ref(CodeBadValue, field, "a picture's %s is one of: %s", what, join(list))
	}
	v, rf := c.str(field, MaxText)
	if rf != nil {
		return rf
	}
	for _, w := range list {
		if string(v) == w {
			return nil
		}
	}
	return ref(CodeBadValue, field, "a picture's %s is one of: %s", what, join(list))
}

func join(l []string) string {
	out := ""
	for i, s := range l {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

// ident reads an id that other parts name: 1 to MaxID bytes, not used before in list.
func (c *checker) ident(field string, list *[][]byte) *Refusal {
	if c.peek() != '"' {
		return ref(CodeBadID, field, "each of the picture's %s has an id of 1 to %d bytes", field, MaxID)
	}
	v, rf := c.str("id", MaxID)
	if rf != nil {
		return ref(CodeBadID, field, "each of the picture's %s has an id of 1 to %d bytes", field, MaxID)
	}
	if len(v) == 0 {
		return ref(CodeBadID, field, "each of the picture's %s has an id of 1 to %d bytes", field, MaxID)
	}
	if hasName(*list, v) {
		return ref(CodeBadID, field, "two of the picture's %s have the id \"%s\"", field, trim(v))
	}
	*list = append(*list, v)
	return nil
}

func hasName(list [][]byte, v []byte) bool {
	for _, x := range list {
		if string(x) == string(v) {
			return true
		}
	}
	return false
}

// names reads a text that names one of list.
func (c *checker) names(field, what string, list [][]byte) *Refusal {
	if c.peek() == '"' {
		v, rf := c.str(field, MaxText)
		if rf != nil {
			return rf
		}
		if hasName(list, v) {
			return nil
		}
	}
	return ref(CodeDangling, field, "the picture's %s names a %s it does not have", field, what)
}

// size reads a number from 0 to MaxSize.
func (c *checker) size(field string) (float64, *Refusal) {
	x, rf := c.floatIn(field)
	if rf != nil {
		return 0, rf
	}
	return x, nil
}

func (c *checker) floatIn(field string) (float64, *Refusal) {
	x, rf := c.float(field)
	if rf != nil || x < 0 || x > MaxSize {
		return 0, ref(CodeBadValue, field, "the picture's %s must be a number from 0 to 4000", field)
	}
	return x, nil
}

// box is the x, y, w, h of a box, read as they come and checked when all are in.
type box struct {
	v   [4]float64
	got uint8
}

var boxKeys = [4]string{"x", "y", "w", "h"}

func (b *box) read(c *checker, k int) *Refusal {
	x, rf := c.size(boxKeys[k])
	b.v[k] = x
	b.got |= 1 << uint(k)
	return rf
}

// end is the box's check: all four there and the box ends inside the largest picture.
func (b *box) end() *Refusal {
	for i, n := range boxKeys {
		if b.got&(1<<uint(i)) == 0 {
			return ref(CodeMissing, n, "the picture's %s must be a number from 0 to 4000", n)
		}
	}
	if b.v[0]+b.v[2] > MaxSize || b.v[1]+b.v[3] > MaxSize {
		return ref(CodeBadValue, "x", "a picture's box ends past 4000 points")
	}
	return nil
}

// stepNo reads a step number from 1 to n.
func (c *checker) stepNo(field string, n int) (int, *Refusal) {
	v, rf := c.whole(field)
	if rf != nil || v < 1 || v > n {
		return 0, ref(CodeDangling, field, "a sequence's step number is 1 to %d", n)
	}
	return v, nil
}

// required is the refusal for a key a part must have.
func required(what, key string) *Refusal {
	return ref(CodeMissing, key, "a picture's %s has its %s", what, key)
}

// ---- the kinds ---------------------------------------------------------------------------

func (c *checker) sequence() *Refusal {
	if !c.has(tParticipants) {
		return ref(CodeMissing, "participants", "a sequence has its participants")
	}
	c.at(tParticipants)
	n, rf := c.elems("participants", MaxParts, func(int) *Refusal {
		if rf := c.unit(); rf != nil {
			return rf
		}
		var got uint8
		if len(c.ids) >= MaxParticipants {
			return ref(CodeTooMany, "participants", "a sequence has 1 to %d participants", MaxParticipants)
		}
		rf := c.members("participant", []string{"id", "label", "icon"}, func(k int) *Refusal {
			got |= 1 << uint(k)
			switch k {
			case 0:
				return c.ident("participants", &c.ids)
			case 1:
				return c.text("label")
			}
			return c.oneOf("icon", "icon", Icons)
		})
		if rf == nil && got&3 != 3 {
			rf = ref(CodeMissing, "id", "each of the picture's participants has an id of 1 to %d bytes and a label", MaxID)
		}
		return rf
	})
	if rf != nil {
		return rf
	}
	if n == 0 {
		return ref(CodeTooMany, "participants", "a sequence has 1 to %d participants, not 0", MaxParticipants)
	}
	if !c.has(tSteps) {
		return ref(CodeMissing, "steps", "a sequence has its steps")
	}
	c.at(tSteps)
	steps, rf := c.elems("steps", MaxParts, func(int) *Refusal {
		if rf := c.unit(); rf != nil {
			return rf
		}
		var got uint8
		rf := c.members("step", []string{"from", "to", "text", "reply", "mark"}, func(k int) *Refusal {
			got |= 1 << uint(k)
			switch k {
			case 0, 1:
				return c.names([]string{"from", "to"}[k], "participant", c.ids)
			case 2:
				return c.text("text")
			case 3:
				_, rf := c.boolean("reply")
				if rf != nil {
					return ref(CodeBadType, "reply", "a step's reply is true or false")
				}
				return nil
			}
			return c.oneOf("mark", "state", States)
		})
		if rf == nil && got&3 != 3 {
			rf = ref(CodeDangling, "from", "the picture's from names a participant it does not have")
		}
		return rf
	})
	if rf != nil {
		return rf
	}
	if c.has(tGroups) {
		c.at(tGroups)
		if _, rf := c.elems("groups", MaxParts, func(int) *Refusal {
			if rf := c.unit(); rf != nil {
				return rf
			}
			var first, last int
			var got uint8
			rf := c.members("group", []string{"label", "first", "last"}, func(k int) *Refusal {
				got |= 1 << uint(k)
				var rf *Refusal
				switch k {
				case 0:
					return c.text("label")
				case 1:
					first, rf = c.stepNo("first", steps)
				default:
					last, rf = c.stepNo("last", steps)
				}
				return rf
			})
			if rf == nil && got != 7 {
				rf = required("group", []string{"label", "first", "last"}[firstZero(got)])
			}
			if rf == nil && first > last {
				rf = ref(CodeBadValue, "last", "a sequence's group ends before it starts")
			}
			return rf
		}); rf != nil {
			return rf
		}
	}
	if c.has(tFocus) {
		c.at(tFocus)
		if _, rf := c.elems("focus", MaxParts, func(int) *Refusal {
			if rf := c.unit(); rf != nil {
				return rf
			}
			_, rf := c.stepNo("focus", steps)
			return rf
		}); rf != nil {
			return rf
		}
	}
	return nil
}

// firstZero is the index of the lowest bit of got that is not set.
func firstZero(got uint8) int {
	for i := 0; i < 8; i++ {
		if got&(1<<uint(i)) == 0 {
			return i
		}
	}
	return 0
}

func (c *checker) diagram() *Refusal {
	for _, k := range []int{tWidth, tHeight} {
		if c.has(k) {
			c.at(k)
			if x, rf := c.size(topKeys[k]); rf != nil || x == 0 {
				return ref(CodeBadValue, topKeys[k], "the picture's %s must be a number from 0 to 4000", topKeys[k])
			}
		}
	}
	if c.has(tGroups) {
		c.at(tGroups)
		if _, rf := c.elems("groups", MaxParts, func(int) *Refusal {
			if rf := c.unit(); rf != nil {
				return rf
			}
			var b box
			var gotID bool
			rf := c.members("group", []string{"id", "label", "x", "y", "w", "h"}, func(k int) *Refusal {
				switch k {
				case 0:
					gotID = true
					return c.ident("groups", &c.boxes)
				case 1:
					return c.text("label")
				}
				return b.read(c, k-2)
			})
			if rf == nil && !gotID {
				rf = ref(CodeBadID, "groups", "each of the picture's groups has an id of 1 to %d bytes", MaxID)
			}
			if rf == nil {
				rf = b.end()
			}
			return rf
		}); rf != nil {
			return rf
		}
	}
	if !c.has(tNodes) {
		return ref(CodeMissing, "nodes", "a diagram has at least one node")
	}
	c.at(tNodes)
	n, rf := c.elems("nodes", MaxParts, func(int) *Refusal {
		if rf := c.unit(); rf != nil {
			return rf
		}
		var b box
		var got uint8
		rf := c.members("node", []string{"id", "name", "detail", "kind", "x", "y", "w", "h", "group", "state", "note"}, func(k int) *Refusal {
			switch k {
			case 0:
				got |= 1
				return c.ident("nodes", &c.ids)
			case 1:
				got |= 2
				return c.text("name")
			case 2:
				return c.text("detail")
			case 3:
				return c.oneOf("kind", "icon", Icons)
			case 4, 5, 6, 7:
				return b.read(c, k-4)
			case 8:
				return c.names("group", "group", c.boxes)
			case 9:
				return c.oneOf("state", "state", States)
			}
			return c.text("note")
		})
		if rf == nil && got != 3 {
			rf = required("node", []string{"id", "name"}[firstZero(got)])
		}
		if rf == nil {
			rf = b.end()
		}
		return rf
	})
	if rf != nil {
		return rf
	}
	if n == 0 {
		return ref(CodeMissing, "nodes", "a diagram has at least one node")
	}
	if c.has(tEdges) {
		c.at(tEdges)
		if _, rf := c.elems("edges", MaxParts, func(int) *Refusal {
			if rf := c.unit(); rf != nil {
				return rf
			}
			var got uint8
			rf := c.members("edge", []string{"from", "to", "label", "style", "state"}, func(k int) *Refusal {
				got |= 1 << uint(k)
				switch k {
				case 0:
					return c.names("from", "node", c.ids)
				case 1:
					return c.names("to", "node", c.ids)
				case 2:
					return c.text("label")
				case 3:
					return c.oneOf("style", "edge style", EdgeStyles)
				}
				return c.oneOf("state", "state", States)
			})
			if rf == nil && got&3 != 3 {
				rf = ref(CodeDangling, "from", "the picture's from names a node it does not have")
			}
			return rf
		}); rf != nil {
			return rf
		}
	}
	return nil
}

func (c *checker) page() *Refusal {
	if c.has(tAddress) {
		c.at(tAddress)
		if rf := c.text("address"); rf != nil {
			return rf
		}
	}
	if !c.has(tShots) {
		return ref(CodeMissing, "shots", "a page has 1 to %d pictures", MaxShots)
	}
	c.at(tShots)
	n, rf := c.elems("shots", MaxShots, func(int) *Refusal {
		if rf := c.unit(); rf != nil {
			return rf
		}
		var got uint8
		rf := c.members("shot", []string{"label", "width", "png"}, func(k int) *Refusal {
			got |= 1 << uint(k)
			switch k {
			case 0:
				return c.text("label")
			case 1:
				if x, rf := c.size("width"); rf != nil || x == 0 {
					return ref(CodeBadValue, "width", "the picture's width must be a number from 0 to 4000")
				}
				return nil
			}
			return c.image()
		})
		if rf == nil && got&6 != 6 {
			rf = ref(CodeBadImage, "png", "a page's picture is a PNG or JPEG image in standard base64")
		}
		return rf
	})
	if rf != nil {
		if rf.Code == CodeTooMany {
			rf.Msg = "a page has 1 to 4 pictures"
		}
		return rf
	}
	if n == 0 {
		return ref(CodeTooMany, "shots", "a page has 1 to 4 pictures")
	}
	return c.texts(tChanges)
}

// texts checks an optional list of texts at top-level key k.
func (c *checker) texts(k int) *Refusal {
	if !c.has(k) {
		return nil
	}
	c.at(k)
	_, rf := c.elems(topKeys[k], MaxParts, func(int) *Refusal {
		if rf := c.unit(); rf != nil {
			return rf
		}
		return c.text(topKeys[k])
	})
	return rf
}

// image reads a PNG or JPEG in standard base64 with its padding (as the phone decodes it):
// the alphabet and the length are checked over the whole text, the magic bytes over its start.
func (c *checker) image() *Refusal {
	if c.peek() == '"' {
		if v, rf := c.str("png", MaxText*4/3+8); rf == nil && isImage(v) {
			return nil
		}
	}
	return ref(CodeBadImage, "png", "a page's picture is a PNG or JPEG image in standard base64")
}

func isImage(b64 []byte) bool {
	n := len(b64)
	if n == 0 || n%4 != 0 {
		return false
	}
	pad := 0
	for n > 0 && b64[n-1] == '=' {
		n--
		pad++
	}
	if pad > 2 {
		return false
	}
	for _, c := range b64[:n] {
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '+' && c != '/' {
			return false
		}
	}
	// The first 12 decoded bytes are the first 16 characters (a multiple of 4, so whole).
	var head [12]byte
	m := 0
	for i := 0; i+4 <= len(b64) && m+3 <= len(head); i += 4 {
		q := [4]byte{b64v(b64[i]), b64v(b64[i+1]), b64v(b64[i+2]), b64v(b64[i+3])}
		head[m], head[m+1], head[m+2] = q[0]<<2|q[1]>>4, q[1]<<4|q[2]>>2, q[2]<<6|q[3]
		m += 3
	}
	decoded := len(b64)/4*3 - pad
	png := decoded > 8 && m >= 8 && string(head[:8]) == "\x89PNG\r\n\x1a\n"
	jpeg := decoded > 3 && m >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF
	return png || jpeg
}

func b64v(c byte) byte {
	switch {
	case c >= 'A' && c <= 'Z':
		return c - 'A'
	case c >= 'a' && c <= 'z':
		return c - 'a' + 26
	case c >= '0' && c <= '9':
		return c - '0' + 52
	case c == '+':
		return 62
	case c == '/':
		return 63
	}
	return 0 // '=' only in the tail, past the head we read
}

func (c *checker) chart() *Refusal {
	if !c.has(tType) {
		return ref(CodeBadValue, "type", "a chart's type is bar or line")
	}
	c.at(tType)
	if rf := c.oneOf("type", "type", []string{"bar", "line"}); rf != nil {
		return ref(CodeBadValue, "type", "a chart's type is bar or line")
	}
	if c.has(tUnit) {
		c.at(tUnit)
		if rf := c.text("unit"); rf != nil {
			return rf
		}
	}
	if !c.has(tLabels) {
		return ref(CodeMissing, "labels", "the picture's labels must be a list")
	}
	c.at(tLabels)
	labels, rf := c.elems("labels", MaxUnits, func(int) *Refusal {
		if rf := c.unit(); rf != nil {
			return rf
		}
		return c.text("labels")
	})
	if rf != nil {
		return rf
	}
	if !c.has(tSeries) {
		return ref(CodeMissing, "series", "a chart has 1 to %d series", MaxSeries)
	}
	c.at(tSeries)
	ns, rf := c.elems("series", MaxSeries, func(int) *Refusal {
		var got uint8
		rf := c.members("series", []string{"name", "values", "state"}, func(k int) *Refusal {
			got |= 1 << uint(k)
			switch k {
			case 0:
				return c.text("name")
			case 1:
				v, rf := c.elems("values", MaxParts, func(int) *Refusal {
					if rf := c.unit(); rf != nil {
						return rf
					}
					if c.peek() == 'n' {
						return c.lit("null")
					}
					if _, rf := c.float("values"); rf != nil {
						return ref(CodeBadType, "values", "a chart value is a number or null")
					}
					return nil
				})
				if rf == nil && v != labels {
					rf = ref(CodeBadValue, "values", "each series has one value per label")
				}
				return rf
			}
			return c.oneOf("state", "state", States)
		})
		if rf == nil && got&3 != 3 {
			rf = required("series", []string{"name", "values"}[firstZero(got)])
		}
		return rf
	})
	if rf != nil {
		if rf.Code == CodeTooMany && rf.Field == "series" {
			rf.Msg = "a chart has 1 to 8 series"
		}
		return rf
	}
	if ns == 0 {
		return ref(CodeTooMany, "series", "a chart has 1 to %d series", MaxSeries)
	}
	if ns*labels > MaxParts {
		return ref(CodeTooMany, "series", "the picture's chart has %d points; at most %d", ns*labels, MaxParts)
	}
	return nil
}

func (c *checker) table() *Refusal {
	if !c.has(tColumns) {
		return ref(CodeMissing, "columns", "the picture's columns must be a list")
	}
	c.at(tColumns)
	cols, rf := c.elems("columns", MaxColumns, func(int) *Refusal {
		if rf := c.unit(); rf != nil {
			return rf
		}
		return c.text("columns")
	})
	if rf != nil {
		if rf.Code == CodeTooMany {
			rf.Msg = "a table has 1 to 64 columns"
		}
		return rf
	}
	if cols == 0 {
		return ref(CodeTooMany, "columns", "a table has 1 to 64 columns")
	}
	if !c.has(tRows) {
		return ref(CodeMissing, "rows", "the picture's rows must be a list")
	}
	c.at(tRows)
	_, rf = c.elems("rows", MaxParts, func(int) *Refusal {
		if rf := c.unit(); rf != nil {
			return rf
		}
		if c.peek() != '[' {
			return badRow()
		}
		n, rf := c.elems("rows", cols, c.cell)
		if rf != nil && rf.Code == CodeTooMany || rf == nil && n != cols {
			return badRow()
		}
		return rf
	})
	return rf
}

func badRow() *Refusal {
	return ref(CodeBadType, "rows", "each table row is a list as long as its columns")
}

// cell reads a table cell: a text, a number, true, false, null, or {text, state}.
func (c *checker) cell(int) *Refusal {
	switch c.peek() {
	case '"':
		return c.text("rows")
	case 't', 'f':
		_, rf := c.boolean("rows")
		return rf
	case 'n':
		return c.lit("null")
	case '{':
		var got bool
		rf := c.members("cell", []string{"text", "state"}, func(k int) *Refusal {
			if k == 0 {
				got = true
				return c.text("text")
			}
			return c.oneOf("state", "state", States)
		})
		if rf == nil && !got {
			rf = ref(CodeMissing, "text", "a table cell's text must be a text")
		}
		return rf
	case '[':
		return ref(CodeBadType, "rows", "a table cell is a text, a number, true, false or null")
	}
	if _, rf := c.float("rows"); rf != nil {
		return ref(CodeBadType, "rows", "a table cell is a text, a number, true, false or null")
	}
	return nil
}
