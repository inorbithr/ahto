package picture

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// TextForm is the words of a picture, for a screen that cannot draw it (the Mac's
// notifications, a phone that has no renderer): the agent's own words first when it gave
// some, then the rule for its kind (RFC 0060). The title is the section's, so it is not
// repeated. It is cut to MaxText bytes, ending in an ellipsis.
func TextForm(p *Picture) string {
	own := strings.TrimSpace(p.Text)
	rule := rule(p)
	var out string
	switch {
	case own == "":
		out = rule
	case rule == "":
		out = own
	default:
		out = own + "\n\n" + rule
	}
	if len(out) > MaxText {
		at := MaxText - 4
		for at > 0 && !utf8.RuneStart(out[at]) {
			at--
		}
		out = out[:at] + "…"
	}
	return out
}

// rule is the text rule of the picture's kind:
//
//   - sequence: one numbered line per step, "3. Gateway → Auth: refresh", with (reply) after
//     the receiver, the state in words (a focused step is "asked"), then one line per group,
//     "2–3: on 401";
//   - diagram: one line per node (name, (detail), (state), ": note"), then one line per edge,
//     "A → B: label (state)";
//   - chart: one line per series, "name (state): label value unit, ...", a missing value as "none"
//     and no spaces around the unit but the one before it;
//   - table: its columns, then one line per row, cells joined by " | ", a cell's state in words;
//   - page: its address, one line per picture, then its changes as "- change".
func rule(p *Picture) string {
	var b strings.Builder
	line := func(s string) {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(s)
	}
	switch p.Kind {
	case KindSequence:
		label := map[string]string{}
		for _, q := range p.Participants {
			label[q.ID] = q.Label
		}
		focus := map[int]bool{}
		for _, f := range p.Focus {
			focus[f] = true
		}
		for i, s := range p.Steps {
			l := strconv.Itoa(i+1) + ". " + label[s.From] + " → " + label[s.To]
			if s.Reply {
				l += " (reply)"
			}
			if s.Text != "" {
				l += ": " + s.Text
			}
			switch {
			case s.Mark != "":
				l += " (" + s.Mark + ")"
			case focus[i+1]:
				l += " (asked)"
			}
			line(l)
		}
		for _, g := range p.Groups {
			r := strconv.Itoa(g.First)
			if g.Last != g.First {
				r += "–" + strconv.Itoa(g.Last)
			}
			line(r + ": " + g.Label)
		}
	case KindDiagram:
		name := map[string]string{}
		for _, n := range p.Nodes {
			name[n.ID] = n.Name
			l := n.Name
			if n.Detail != "" {
				l += " (" + n.Detail + ")"
			}
			if n.State != "" {
				l += " (" + n.State + ")"
			}
			if n.Note != "" {
				l += ": " + n.Note
			}
			line(l)
		}
		for _, e := range p.Edges {
			l := name[e.From] + " → " + name[e.To]
			if e.Label != "" {
				l += ": " + e.Label
			}
			if e.State != "" {
				l += " (" + e.State + ")"
			}
			line(l)
		}
	case KindChart:
		unit := strings.TrimSpace(p.Unit) // " ms" and "ms" both read "120 ms"
		for _, s := range p.Series {
			l := s.Name
			if s.State != "" {
				l += " (" + s.State + ")"
			}
			l += ":"
			for i, v := range s.Values {
				if i > 0 {
					l += ","
				}
				l += " " + p.Labels[i] + " "
				if v == nil {
					l += "none"
					continue
				}
				l += strconv.FormatFloat(*v, 'g', -1, 64)
				if unit != "" {
					l += " " + unit
				}
			}
			line(l)
		}
	case KindTable:
		line(strings.Join(p.Columns, " | "))
		for _, r := range p.Rows {
			cells := make([]string, len(r))
			for i, c := range r {
				cells[i] = c.words()
			}
			line(strings.Join(cells, " | "))
		}
	case KindPage:
		if p.Address != "" {
			line(p.Address)
		}
		for i, s := range p.Shots {
			l := "Picture " + strconv.Itoa(i+1)
			if s.Label != "" {
				l += ": " + s.Label
			}
			line(l + " (" + strconv.FormatFloat(s.Width, 'g', -1, 64) + " wide)")
		}
		for _, c := range p.Changes {
			line("- " + c)
		}
	}
	return b.String()
}

func (c Cell) words() string {
	switch c.Kind {
	case CellText:
		return c.Text
	case CellNum:
		return strconv.FormatFloat(c.Num, 'g', -1, 64)
	case CellBool:
		return strconv.FormatBool(c.Bool)
	case CellState:
		if c.State != "" {
			return c.Text + " (" + c.State + ")"
		}
		return c.Text
	}
	return ""
}
