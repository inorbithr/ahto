package picture

import (
	"bytes"
	"encoding/json"
	"math"
)

// How a picture was made (Made.From).
const (
	MadeView    = "view"    // a view tree the agent gave
	MadeMermaid = "mermaid" // Mermaid converted by [FromMermaid]
	MadeText    = "text"    // Mermaid outside the subset, sent as its text
)

// Masker cleans one word of a picture: control characters out, secrets masked. It is given
// by the caller (the gateway's picture service passes internal/redact), so the checker and
// the gateway hub that import this package do not carry the secret rules.
type Masker func(word string) string

// Made is what [Make] made.
type Made struct {
	// Picture is the picture, checked and masked, with its text form.
	Picture *Picture
	// JSON is the picture as compact JSON with keys in sorted order: what travels.
	JSON []byte
	// From is MadeView, MadeMermaid or MadeText.
	From string
	// Why says why Mermaid was sent as text.
	Why string
}

// Make is the one way in: it makes one picture from what an agent gave, a view tree (JSON
// that starts with an object) or Mermaid text. forCode is the answer code of the option the
// picture belongs to (option_two), or "" for the ask's own picture. It reads, checks strictly
// (a view tree that breaks a rule is refused whole, with a *Refusal), masks the secrets in
// every word, checks again, fills a diagram's board, and writes the picture's text form, so
// nothing is only in the picture. Mermaid outside the subset becomes a text picture of its
// source; Mermaid over MaxText bytes is refused.
func Make(input string, forCode string, mask Masker) (*Made, error) {
	if mask == nil {
		return nil, ref(CodeBadInput, "", "Make needs a masker")
	}
	t := bytes.TrimSpace([]byte(input))
	var p *Picture
	made := &Made{From: MadeView}
	switch {
	case len(t) == 0:
		return nil, ref(CodeBadInput, "", "the picture is empty")
	case t[0] == '{':
		if err := Check(t); err != nil {
			return nil, err
		}
		var err error
		if p, err = Parse(t); err != nil {
			return nil, err
		}
	case t[0] == '[' || t[0] == '"':
		return nil, ref(CodeBadInput, "", "the picture is a view tree (an object) or Mermaid text")
	default:
		if len(t) > MaxText {
			return nil, ref(CodeTooLong, "", "the picture's Mermaid is longer than the 64 KB allowed")
		}
		var err error
		if p, err = FromMermaid(string(t)); err == nil {
			err = checkPicture(p)
		}
		made.From = MadeMermaid
		if err != nil {
			p, made.From, made.Why = &Picture{Kind: KindText, Text: string(t)}, MadeText, err.Error()
		}
	}
	if forCode != "" {
		if p.For != "" && p.For != forCode {
			return nil, ref(CodeBadFor, "for", "the option's picture says for %s, but it belongs to %s", p.For, forCode)
		}
		p.For = forCode
	}
	if err := checkPicture(p); err != nil {
		return nil, err
	}
	Mask(p, mask)
	if err := checkPicture(p); err != nil {
		r := AsRefusal(err)
		if r == nil {
			return nil, err
		}
		return nil, ref(r.Code, r.Field, "the picture no longer holds together once its secrets are masked: %s", r.Msg)
	}
	if p.Kind == KindDiagram {
		board(p)
	}
	if p.Kind != KindText {
		p.Text = TextForm(p)
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if err := Check(b); err != nil {
		return nil, err
	}
	made.Picture, made.JSON = p, b
	return made, nil
}

// checkPicture checks a typed picture by the same checker as bytes: one checker, no second.
func checkPicture(p *Picture) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return Check(b)
}

// board fills a diagram's width and height when the agent left them out: as big as what is
// on it, with a margin, so the phone and the Mac agree on it.
func board(p *Picture) {
	var w, h float64
	for _, n := range p.Nodes {
		w, h = math.Max(w, n.X+n.W), math.Max(h, n.Y+n.H)
	}
	for _, g := range p.Groups {
		w, h = math.Max(w, g.X+g.W), math.Max(h, g.Y+g.H)
	}
	if p.Width == 0 {
		p.Width = math.Min(math.Max(w+16, 1), MaxSize)
	}
	if p.Height == 0 {
		p.Height = math.Min(math.Max(h+16, 1), MaxSize)
	}
}

// Mask cleans every word of p of control characters and masks its secrets, the way terminal
// output is masked. The names from closed lists (kind, icon, style, state, mark, type, for)
// and the image bytes are left alone: masking cannot hide a secret in them, and the checker
// refuses anything outside the list.
func Mask(p *Picture, mask Masker) {
	w := func(s *string) { *s = mask(*s) }
	w(&p.Address)
	w(&p.ID)
	w(&p.Title)
	w(&p.Text)
	w(&p.Unit)
	for _, ss := range [][]string{p.Changes, p.Columns, p.Labels} {
		for i := range ss {
			w(&ss[i])
		}
	}
	for i := range p.Participants {
		w(&p.Participants[i].ID)
		w(&p.Participants[i].Label)
	}
	for i := range p.Steps {
		w(&p.Steps[i].From)
		w(&p.Steps[i].To)
		w(&p.Steps[i].Text)
	}
	for i := range p.Groups {
		w(&p.Groups[i].ID)
		w(&p.Groups[i].Label)
	}
	for i := range p.Nodes {
		n := &p.Nodes[i]
		w(&n.ID)
		w(&n.Name)
		w(&n.Detail)
		w(&n.Group)
		w(&n.Note)
	}
	for i := range p.Edges {
		w(&p.Edges[i].From)
		w(&p.Edges[i].To)
		w(&p.Edges[i].Label)
	}
	for i := range p.Series {
		w(&p.Series[i].Name)
	}
	for i := range p.Shots {
		w(&p.Shots[i].Label)
	}
	for _, r := range p.Rows {
		for i := range r {
			if r[i].Kind == CellText || r[i].Kind == CellState {
				w(&r[i].Text)
			}
		}
	}
}

// Reseal is what the phone's book does with a visual section's body: the picture's compact
// JSON, checked and masked again. ok is false when the body is not a picture (the book then
// keeps it as text).
func Reseal(body string, mask Masker) (sealed string, ok bool) {
	b := []byte(body)
	if Check(b) != nil {
		return "", false
	}
	p, err := Parse(b)
	if err != nil {
		return "", false
	}
	Mask(p, mask)
	out, err := json.Marshal(p)
	if err != nil || Check(out) != nil {
		return "", false
	}
	return string(out), true
}
