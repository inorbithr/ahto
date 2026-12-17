package picture

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// FromMermaid reads Mermaid text into a picture (not yet checked), or says why it is outside
// the subset. It is a fixed reader of a safe subset: it fetches nothing, runs nothing and uses
// no web view; it reads text and writes data. [Make] sends the Mermaid source as a text
// picture when this returns an error, so an ask never breaks.
//
// The subset:
//   - flowchart or graph, direction TD, TB, LR, RL or BT, to a diagram: nodes with a label in
//     any of Mermaid's box shapes (a cylinder [(..)] is a db), the links -->, ---, ==>, -.->,
//     --x, --o and <--> with a label as -->|label| or -- label -->, chains and &, and
//     subgraph .. end as groups. classDef, class, style and linkStyle are left out (colours
//     only). The boxes are laid out in layers.
//   - sequenceDiagram to a sequence: participant and actor (with as), the messages ->>, -->>,
//     ->, -->, -x, --x, -), --) (a dashed one is a reply, a cross an error), Note as a step on
//     its participant, loop, alt/else, opt, par/and, critical/option and break as groups, rect
//     and box read through, title, autonumber, activate and deactivate.
//
// Anything else is outside the subset, click above all, which binds links and scripts.
func FromMermaid(src string) (*Picture, error) {
	title, lines := prepare(src)
	if len(lines) == 0 {
		return nil, errors.New("the Mermaid text is empty")
	}
	words := strings.Fields(lines[0])
	kind := words[0]
	rest := lines[1:]
	var p *Picture
	var err error
	switch kind {
	case "flowchart", "graph":
		dir := "TD"
		if len(words) > 1 {
			dir = words[1]
		}
		if !slices.Contains([]string{"TD", "TB", "LR", "RL", "BT"}, dir) {
			return nil, fmt.Errorf("the flowchart direction %s is outside the subset", dir)
		}
		p, err = flowchart(rest, dir)
	case "sequenceDiagram":
		p, err = sequence(rest)
	default:
		return nil, fmt.Errorf("the Mermaid \"%s\" is outside the subset the checker reads (flowchart, graph, sequenceDiagram)", cut(kind, 40))
	}
	if err != nil {
		return nil, err
	}
	if title != "" && p.Title == "" {
		p.Title = title
	}
	return p, nil
}

// cut is the first n characters of s.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// prepare reads the front matter's title and the statements: comments and directives left
// out, ";" splitting statements outside brackets and quotes.
func prepare(src string) (title string, out []string) {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	first := slices.IndexFunc(lines, func(l string) bool { return strings.TrimSpace(l) != "" })
	if first >= 0 && strings.TrimSpace(lines[first]) == "---" {
		if end := slices.IndexFunc(lines[first+1:], func(l string) bool { return strings.TrimSpace(l) == "---" }); end >= 0 {
			for _, l := range lines[first+1 : first+1+end] {
				if t, ok := strings.CutPrefix(strings.TrimSpace(l), "title:"); ok {
					title = strings.Trim(strings.TrimSpace(t), `"'`)
				}
			}
			lines = lines[first+end+2:]
		}
	}
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "%%") {
			continue
		}
		out = append(out, splitStatements(l)...)
	}
	return title, out
}

func splitStatements(l string) []string {
	var out []string
	var cur strings.Builder
	depth, quote := 0, false
	flush := func() {
		if t := strings.TrimSpace(cur.String()); t != "" {
			out = append(out, t)
		}
		cur.Reset()
	}
	for _, c := range l {
		switch {
		case c == '"':
			quote = !quote
		case !quote && (c == '[' || c == '(' || c == '{'):
			depth++
		case !quote && (c == ']' || c == ')' || c == '}'):
			depth--
		case c == ';' && !quote && depth <= 0:
			flush()
			continue
		}
		cur.WriteRune(c)
	}
	flush()
	return out
}

// label is a label as plain text: quotes and Markdown backticks taken off, a line break tag a
// space. Any other markup stays as the text it is; nothing draws it as HTML.
func label(s string) string {
	t := strings.TrimSpace(s)
	if len(t) >= 2 && t[0] == '"' && t[len(t)-1] == '"' {
		t = t[1 : len(t)-1]
	}
	if len(t) >= 2 && t[0] == '`' && t[len(t)-1] == '`' {
		t = t[1 : len(t)-1]
	}
	for _, br := range []string{"<br/>", "<br />", "<br>", "<BR>", "<BR/>"} {
		t = strings.ReplaceAll(t, br, " ")
	}
	return strings.TrimSpace(t)
}

func idOK(id string) error {
	if id == "" || len(id) > MaxID {
		return fmt.Errorf("a Mermaid id is empty or longer than %d bytes", MaxID)
	}
	return nil
}

// ---- Flowchart ------------------------------------------------------------------------

type fnode struct {
	id, name string
	db       bool
	group    int // -1 for none
}

type fgroup struct {
	id, label string
	parent    int // -1 for none
}

type fedge struct {
	from, to int
	label    string
	style    string
}

type flow struct {
	nodes  []fnode
	edges  []fedge
	groups []fgroup
	open   []int
}

func (f *flow) node(id string) (int, error) {
	if err := idOK(id); err != nil {
		return 0, err
	}
	top := -1
	if len(f.open) > 0 {
		top = f.open[len(f.open)-1]
	}
	if i := slices.IndexFunc(f.nodes, func(n fnode) bool { return n.id == id }); i >= 0 {
		// A node named inside a subgraph belongs to it, as in Mermaid.
		if top >= 0 {
			f.nodes[i].group = top
		}
		return i, nil
	}
	if len(f.nodes) >= MaxParts {
		return 0, fmt.Errorf("the flowchart has more than %d nodes", MaxParts)
	}
	f.nodes = append(f.nodes, fnode{id: id, name: id, group: top})
	return len(f.nodes) - 1, nil
}

// shapes are Mermaid's box shapes, (open, close); a cylinder is a database. The order is the
// order they are tried in.
var shapes = [][2]string{
	{"(((", ")))"}, {"[[", "]]"}, {"[(", ")]"}, {"([", "])"}, {"((", "))"}, {"{{", "}}"},
	{"[/", "/]"}, {"[/", "\\]"}, {"[\\", "\\]"}, {"[\\", "/]"}, {"[", "]"}, {"(", ")"},
	{"{", "}"}, {">", "]"},
}

func isIDChar(c rune) bool { return unicode.IsLetter(c) || unicode.IsNumber(c) || c == '_' }

// nodeRefs reads A, A[label] or A & B[label] at s and returns the nodes and the rest.
func nodeRefs(f *flow, s string) ([]int, string, error) {
	var out []int
	s = strings.TrimLeft(s, " \t")
	for {
		end := strings.IndexFunc(s, func(c rune) bool { return !isIDChar(c) })
		if end < 0 {
			end = len(s)
		}
		if end == 0 {
			return nil, "", fmt.Errorf("expected a node at \"%s\"", cut(s, 30))
		}
		id := s[:end]
		i, err := f.node(id)
		if err != nil {
			return nil, "", err
		}
		s = s[end:]
		if strings.HasPrefix(s, "@{") {
			return nil, "", errors.New("the Mermaid @{ } node shapes are outside the subset")
		}
		for _, sh := range shapes {
			if !strings.HasPrefix(s, sh[0]) {
				continue
			}
			body := s[len(sh[0]):]
			at := findClose(body, sh[1])
			if at < 0 {
				continue
			}
			text := label(body[:at])
			if text == "" {
				text = id
			}
			f.nodes[i].name = text
			f.nodes[i].db = sh[0] == "[("
			s = body[at+len(sh[1]):]
			break
		}
		out = append(out, i)
		if r, ok := strings.CutPrefix(strings.TrimLeft(s, " \t"), "&"); ok {
			s = strings.TrimLeft(r, " \t")
			continue
		}
		return out, s, nil
	}
}

// findClose is where close ends a label in s (a quoted label may hold it), or -1.
func findClose(s, close string) int {
	if strings.HasPrefix(s, `"`) {
		q := strings.IndexByte(s[1:], '"')
		if q < 0 {
			return -1
		}
		q++
		if strings.HasPrefix(s[q+1:], close) {
			return q + 1
		}
		return -1
	}
	return strings.Index(s, close)
}

func isLinkChar(c rune) bool { return c == '-' || c == '=' || c == '.' }

// link reads one link at s: its label, style, whether it goes both ways, and the rest. ok is
// false when s starts with no link.
func link(s string) (text, style string, both bool, rest string, ok bool, err error) {
	s = strings.TrimLeft(s, " \t")
	both = strings.HasPrefix(s, "<")
	body := s
	if both {
		body = s[1:]
	}
	run := strings.IndexFunc(body, func(c rune) bool { return !isLinkChar(c) })
	if run < 0 {
		run = len(body)
	}
	if run < 2 {
		return "", "", false, "", false, nil
	}
	token := body[:run]
	rest = body[run:]
	// "-- label -->", "== label ==>", "-. label .->": a two-character start, a space, the
	// label, then the rest of the link.
	if (token == "--" || token == "==" || token == "-.") && strings.HasPrefix(rest, " ") {
		var ends []string
		switch token {
		case "--":
			ends = []string{"-->", "---", "--x", "--o"}
		case "==":
			ends = []string{"==>", "==="}
		default:
			ends = []string{".->", ".-"}
		}
		at := -1
		for _, e := range ends {
			if i := strings.Index(rest, e); i >= 0 && (at < 0 || i < at) {
				at = i
			}
		}
		if at < 0 {
			return "", "", false, "", false, fmt.Errorf("a link's label is not closed at \"%s\"", cut(s, 30))
		}
		text = label(rest[:at])
		rest = rest[at:]
		more := strings.IndexFunc(rest, func(c rune) bool { return !isLinkChar(c) })
		if more < 0 {
			more = len(rest)
		}
		rest = rest[more:]
	}
	switch {
	case strings.Contains(token, "."):
		style = "event"
	case strings.HasPrefix(rest, "x") && len(rest) > 1 && (rest[1] == ' ' || rest[1] == '|'):
		style = "fail"
	default:
		style = "flow"
	}
	// The head: ">", or "x" or "o" before a space or a label.
	if strings.HasPrefix(rest, ">") {
		rest = rest[1:]
	} else if len(rest) > 1 && (rest[0] == 'x' || rest[0] == 'o') && (rest[1] == ' ' || rest[1] == '|') {
		rest = rest[1:]
	}
	if r, found := strings.CutPrefix(strings.TrimLeft(rest, " \t"), "|"); found {
		at := strings.IndexByte(r, '|')
		if at < 0 {
			return "", "", false, "", false, errors.New("a link's |label| is not closed")
		}
		text = label(r[:at])
		rest = r[at+1:]
	}
	return text, style, both, rest, true, nil
}

func flowchart(lines []string, dir string) (*Picture, error) {
	f := &flow{}
	for _, l := range lines {
		first := strings.Fields(l)[0]
		switch first {
		case "subgraph":
			rest := strings.TrimSpace(l[len("subgraph"):])
			made := fmt.Sprintf("g%d", len(f.groups)+1)
			id, text := made, ""
			switch i := strings.IndexByte(rest, '['); {
			case rest == "":
			case i >= 0:
				if t := strings.TrimSpace(rest[:i]); t != "" {
					id = t
				}
				text = label(strings.TrimRight(strings.TrimSpace(rest[i+1:]), "]"))
			case strings.HasPrefix(rest, `"`) || strings.ContainsFunc(rest, unicode.IsSpace):
				text = label(rest)
			default:
				id, text = rest, rest
			}
			if err := idOK(id); err != nil {
				return nil, err
			}
			if len(f.groups) >= MaxParts {
				return nil, fmt.Errorf("the flowchart has more than %d subgraphs", MaxParts)
			}
			parent := -1
			if len(f.open) > 0 {
				parent = f.open[len(f.open)-1]
			}
			f.groups = append(f.groups, fgroup{id: id, label: text, parent: parent})
			f.open = append(f.open, len(f.groups)-1)
		case "end":
			if len(f.open) == 0 {
				return nil, errors.New("an end closes no subgraph")
			}
			f.open = f.open[:len(f.open)-1]
		case "direction", "classDef", "class", "style", "linkStyle":
		case "click", "callback", "href":
			return nil, errors.New("the Mermaid click, links and callbacks are outside the subset")
		default:
			if err := statement(f, l); err != nil {
				return nil, err
			}
		}
	}
	if len(f.open) > 0 {
		return nil, errors.New("a subgraph is not closed with end")
	}
	if len(f.nodes) == 0 {
		return nil, errors.New("the flowchart has no nodes")
	}
	return layout(f, dir)
}

func statement(f *flow, l string) error {
	left, rest, err := nodeRefs(f, l)
	if err != nil {
		return err
	}
	for strings.TrimSpace(rest) != "" {
		text, style, both, r, ok, err := link(rest)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("\"%s\" is outside the subset", cut(l, 60))
		}
		right, r, err := nodeRefs(f, r)
		if err != nil {
			return err
		}
		for _, a := range left {
			for _, b := range right {
				f.edges = append(f.edges, fedge{a, b, text, style})
				if both {
					f.edges = append(f.edges, fedge{b, a, text, style})
				}
			}
		}
		if len(f.edges) > MaxParts {
			return fmt.Errorf("the flowchart has more than %d links", MaxParts)
		}
		left, rest = right, r
	}
	return nil
}

// Node height, the gaps between layers and between boxes, the margin.
const (
	layH     = 46.0
	layerGap = 56.0
	gap      = 24.0
	margin   = 16.0
)

func widthOf(name string) float64 {
	return math.Min(math.Max(float64(utf8.RuneCountInString(name))*7+28, 80), 200)
}

func round(x float64) float64 { return math.Round(x*10) / 10 }

// layout places the boxes in layers by the longest path (links that close a cycle left out),
// the boxes of a layer by where their sources sit, then writes the diagram.
func layout(f *flow, dir string) (*Picture, error) {
	n := len(f.nodes)
	// Links that close a cycle, found by a depth-first walk in node order.
	state := make([]uint8, n)
	back := make([]bool, len(f.edges))
	order := make([]int, 0, n)
	out := make([][]int, n)
	for e, ed := range f.edges {
		out[ed.from] = append(out[ed.from], e)
	}
	type frame struct{ v, k int }
	for s := 0; s < n; s++ {
		if state[s] != 0 {
			continue
		}
		stack := []frame{{s, 0}}
		state[s] = 1
		for len(stack) > 0 {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if top.k < len(out[top.v]) {
				e := out[top.v][top.k]
				stack = append(stack, frame{top.v, top.k + 1})
				w := f.edges[e].to
				switch state[w] {
				case 0:
					state[w] = 1
					stack = append(stack, frame{w, 0})
				case 1:
					back[e] = true
				}
			} else {
				state[top.v] = 2
				order = append(order, top.v)
			}
		}
	}
	slices.Reverse(order)
	rank := make([]int, n)
	for _, v := range order {
		for _, e := range out[v] {
			if !back[e] {
				w := f.edges[e].to
				rank[w] = max(rank[w], rank[v]+1)
			}
		}
	}
	layers := 1
	for _, r := range rank {
		layers = max(layers, r+1)
	}
	rows := make([][]int, layers)
	for i := 0; i < n; i++ {
		rows[rank[i]] = append(rows[rank[i]], i)
	}
	// Each box under the mean place of its sources in the layer before.
	for r := 1; r < layers; r++ {
		type keyed struct {
			key  float64
			k, i int
		}
		ks := make([]keyed, len(rows[r]))
		for k, i := range rows[r] {
			sum, cnt := 0.0, 0
			for _, e := range f.edges {
				if e.to != i {
					continue
				}
				if p := slices.Index(rows[r-1], e.from); p >= 0 {
					sum += float64(p)
					cnt++
				}
			}
			key := float64(k)
			if cnt > 0 {
				key = sum / float64(cnt)
			}
			ks[k] = keyed{key, k, i}
		}
		slices.SortFunc(ks, func(a, b keyed) int { return cmp.Or(cmp.Compare(a.key, b.key), cmp.Compare(a.k, b.k)) })
		for k := range ks {
			rows[r][k] = ks[k].i
		}
	}
	w := make([]float64, n)
	for i, nd := range f.nodes {
		w[i] = widthOf(nd.name)
	}
	type xy struct{ x, y float64 }
	pos := make([]xy, n)
	pad := margin + 30*float64(depth(f))
	if dir == "LR" || dir == "RL" {
		colW := make([]float64, layers)
		tallest := 0
		for r, row := range rows {
			for _, i := range row {
				colW[r] = math.Max(colW[r], w[i])
			}
			tallest = max(tallest, len(row))
		}
		tall := float64(tallest)*(layH+gap) - gap
		x := pad
		for r, row := range rows {
			height := float64(len(row))*(layH+gap) - gap
			y := pad + (tall-height)/2
			for _, i := range row {
				pos[i] = xy{x + (colW[r]-w[i])/2, y}
				y += layH + gap
			}
			x += colW[r] + layerGap
		}
	} else {
		rowW := make([]float64, layers)
		widest := 0.0
		for r, row := range rows {
			for _, i := range row {
				rowW[r] += w[i] + gap
			}
			rowW[r] -= gap
			widest = math.Max(widest, rowW[r])
		}
		y := pad
		for r, row := range rows {
			x := pad + (widest-rowW[r])/2
			for _, i := range row {
				pos[i] = xy{x, y}
				x += w[i] + gap
			}
			y += layH + layerGap
		}
	}
	var right, bottom float64
	for i := range pos {
		right = math.Max(right, pos[i].x+w[i])
		bottom = math.Max(bottom, pos[i].y+layH)
	}
	right += pad
	bottom += pad
	// RL and BT: the layers the other way.
	for i := range pos {
		switch dir {
		case "RL":
			pos[i].x = right - pos[i].x - w[i]
		case "BT":
			pos[i].y = bottom - pos[i].y - layH
		}
	}
	if right > MaxSize || bottom > MaxSize {
		return nil, errors.New("the flowchart is too large to lay out in 4000 points")
	}
	// A group's box holds its nodes and its inner groups, with room for its label.
	type rect struct{ x0, y0, x1, y1 float64 }
	boxes := make([]*rect, len(f.groups))
	for gi := len(f.groups) - 1; gi >= 0; gi-- {
		var b *rect
		add := func(r rect) {
			if b == nil {
				b = &r
				return
			}
			b.x0, b.y0, b.x1, b.y1 = math.Min(b.x0, r.x0), math.Min(b.y0, r.y0), math.Max(b.x1, r.x1), math.Max(b.y1, r.y1)
		}
		for i, nd := range f.nodes {
			if nd.group == gi {
				add(rect{pos[i].x, pos[i].y, pos[i].x + w[i], pos[i].y + layH})
			}
		}
		for ci, g := range f.groups {
			if g.parent == gi && boxes[ci] != nil {
				add(*boxes[ci])
			}
		}
		if b != nil {
			boxes[gi] = &rect{math.Max(b.x0-12, 0), math.Max(b.y0-30, 0), math.Min(b.x1+12, MaxSize), math.Min(b.y1+12, MaxSize)}
		}
	}
	p := &Picture{Kind: KindDiagram, Width: round(math.Max(right, 1)), Height: round(math.Max(bottom, 1)), Nodes: make([]Node, 0, n)}
	kept := map[string]bool{}
	for gi, g := range f.groups {
		if b := boxes[gi]; b != nil {
			p.Groups = append(p.Groups, Group{ID: g.id, Label: g.label, X: round(b.x0), Y: round(b.y0), W: round(b.x1 - b.x0), H: round(b.y1 - b.y0)})
			kept[g.id] = true
		}
	}
	for i, nd := range f.nodes {
		o := Node{ID: nd.id, Name: nd.name, X: round(pos[i].x), Y: round(pos[i].y), W: round(w[i]), H: layH}
		if nd.db {
			o.Kind = "db"
		}
		// A node in a group with no box (an empty group) names no group.
		if nd.group >= 0 && kept[f.groups[nd.group].id] {
			o.Group = f.groups[nd.group].id
		}
		p.Nodes = append(p.Nodes, o)
	}
	for _, e := range f.edges {
		ed := Edge{From: f.nodes[e.from].id, To: f.nodes[e.to].id, Label: e.label}
		if e.style != "flow" {
			ed.Style = e.style
		}
		p.Edges = append(p.Edges, ed)
	}
	return p, nil
}

// depth is how deep the subgraphs nest.
func depth(f *flow) int {
	d := 0
	for g := range f.groups {
		n := 1
		for p := f.groups[g].parent; p >= 0; p = f.groups[p].parent {
			n++
		}
		d = max(d, n)
	}
	return d
}

// ---- Sequence ---------------------------------------------------------------------------

// arrows are the messages, longest first: (arrow, dashed, error).
var arrows = []struct {
	a             string
	dashed, error bool
}{
	{"<<-->>", true, false}, {"<<->>", false, false}, {"-->>", true, false}, {"->>", false, false},
	{"--x", true, true}, {"-x", false, true}, {"--)", true, false}, {"-)", false, false},
	{"-->", true, false}, {"->", false, false},
}

type seqPart struct {
	id, label string
	actor     bool
}

type seqOpen struct {
	label string
	has   bool // false for rect and box
	first int
}

type seq struct {
	parts  []seqPart
	steps  []Step
	groups []Group
	open   []seqOpen
	title  string
}

func (q *seq) participant(id string, lab *string, actor bool) error {
	if err := idOK(id); err != nil {
		return err
	}
	if i := slices.IndexFunc(q.parts, func(p seqPart) bool { return p.id == id }); i >= 0 {
		if lab != nil {
			q.parts[i].label = *lab
		}
		q.parts[i].actor = q.parts[i].actor || actor
		return nil
	}
	if len(q.parts) >= MaxParticipants {
		return fmt.Errorf("the sequence has more than %d participants", MaxParticipants)
	}
	l := id
	if lab != nil {
		l = *lab
	}
	q.parts = append(q.parts, seqPart{id, l, actor})
	return nil
}

func (q *seq) step(s Step) error {
	if len(q.steps) >= MaxParts {
		return fmt.Errorf("the sequence has more than %d steps", MaxParts)
	}
	q.steps = append(q.steps, s)
	return nil
}

// close ends the innermost block: a labelled one with steps is a group.
func (q *seq) close() error {
	if len(q.open) == 0 {
		return errors.New("an end closes no block")
	}
	o := q.open[len(q.open)-1]
	q.open = q.open[:len(q.open)-1]
	if o.has && len(q.steps) > o.first {
		if len(q.groups) >= MaxParts {
			return fmt.Errorf("the sequence has more than %d groups", MaxParts)
		}
		q.groups = append(q.groups, Group{Label: o.label, First: o.first + 1, Last: len(q.steps)})
	}
	return nil
}

func sequence(lines []string) (*Picture, error) {
	q := &seq{}
	for _, l := range lines {
		first, rest := l, ""
		if i := strings.IndexFunc(l, unicode.IsSpace); i >= 0 {
			first, rest = l[:i], strings.TrimSpace(l[i:])
		}
		blockLabel := func() string {
			if rest == "" {
				return first
			}
			return first + " " + label(rest)
		}
		switch first {
		case "participant", "actor":
			id, lab := rest, (*string)(nil)
			if i := strings.Index(rest, " as "); i >= 0 {
				l := label(rest[i+4:])
				id, lab = strings.TrimSpace(rest[:i]), &l
			}
			if err := q.participant(id, lab, first == "actor"); err != nil {
				return nil, err
			}
		case "title", "title:":
			q.title = label(strings.TrimLeft(rest, ":"))
		case "autonumber", "activate", "deactivate":
		case "loop", "alt", "opt", "par", "critical", "break":
			q.open = append(q.open, seqOpen{blockLabel(), true, len(q.steps)})
		case "else", "and", "option":
			if len(q.open) == 0 || !q.open[len(q.open)-1].has {
				return nil, fmt.Errorf("%s is outside a block", first)
			}
			if err := q.close(); err != nil {
				return nil, err
			}
			q.open = append(q.open, seqOpen{blockLabel(), true, len(q.steps)})
		case "rect", "box":
			q.open = append(q.open, seqOpen{first: len(q.steps)})
		case "end":
			if err := q.close(); err != nil {
				return nil, err
			}
		case "Note", "note":
			// "Note over A,B: text": a step on its first participant.
			place, text, ok := strings.Cut(rest, ":")
			if !ok {
				return nil, errors.New("a Note has no text")
			}
			place = strings.TrimSpace(place)
			who, found := "", false
			for _, pre := range []string{"right of", "left of", "over"} {
				if r, ok := strings.CutPrefix(place, pre); ok {
					who, found = r, true
					break
				}
			}
			if !found {
				return nil, errors.New("a Note is right of, left of or over a participant")
			}
			id, _, _ := strings.Cut(who, ",")
			id = strings.TrimSpace(id)
			if err := q.participant(id, nil, false); err != nil {
				return nil, err
			}
			if err := q.step(Step{From: id, To: id, Text: "Note: " + label(text)}); err != nil {
				return nil, err
			}
		default:
			if err := message(q, l); err != nil {
				return nil, err
			}
		}
	}
	if len(q.open) > 0 {
		return nil, errors.New("a block is not closed with end")
	}
	if len(q.parts) == 0 {
		return nil, errors.New("the sequence has no participants")
	}
	p := &Picture{Kind: KindSequence, Title: q.title, Steps: q.steps, Groups: q.groups, Participants: make([]Participant, 0, len(q.parts))}
	if p.Steps == nil {
		p.Steps = []Step{}
	}
	for _, x := range q.parts {
		o := Participant{ID: x.id, Label: x.label}
		if x.actor {
			o.Icon = "person"
		}
		p.Participants = append(p.Participants, o)
	}
	return p, nil
}

func message(q *seq, l string) error {
	head, text, _ := strings.Cut(l, ":")
	at, best := -1, -1
	for k, a := range arrows {
		if i := strings.Index(head, a.a); i >= 0 && (at < 0 || i < at || (i == at && len(a.a) > len(arrows[best].a))) {
			at, best = i, k
		}
	}
	if at < 0 {
		return fmt.Errorf("\"%s\" is outside the subset", cut(l, 60))
	}
	a := arrows[best]
	from := strings.TrimSpace(head[:at])
	to := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(head[at+len(a.a):]), "+-"))
	if strings.ContainsFunc(from, unicode.IsSpace) || strings.ContainsFunc(to, unicode.IsSpace) {
		return fmt.Errorf("\"%s\" is outside the subset", cut(l, 60))
	}
	if err := q.participant(from, nil, false); err != nil {
		return err
	}
	if err := q.participant(to, nil, false); err != nil {
		return err
	}
	s := Step{From: from, To: to, Text: label(text), Reply: a.dashed}
	if a.error {
		s.Mark = "error"
	}
	return q.step(s)
}
