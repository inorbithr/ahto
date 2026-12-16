// Package picture is the one copy of the picture format that an owner's ask carries to the
// phone (RFC 0060, which takes over Term's RFC 0021 sections "One picture format with the
// phone" and "Pictures in asks, phase 1").
//
// A picture is one JSON object of a closed set of kinds: sequence, diagram, chart, table,
// page and text. It is data only: nothing in it is fetched, run or opened as a link.
//
//   - [Check] is the strict checker. It reads the JSON bytes in place, builds nothing and
//     refuses the whole picture, with a typed [Refusal], at the first thing it does not know.
//     The phone gateway runs it on every visual section it forwards ([CheckDetail]).
//   - [FromMermaid] reads a safe subset of Mermaid (flowchart, graph, sequenceDiagram) into a
//     [Picture]; anything else is sent as its text ([Make]).
//   - [TextForm] writes the words of a picture, for a screen that cannot draw it.
//   - [Make] is the one way in on the Mac: read, check, mask secrets, check again, fill the
//     board, write the text form. [Reseal] is what the phone's book does again with a body.
//
// The typed [Picture] is for making and masking; its fields are declared in the order of
// their JSON keys (sorted), so json.Marshal writes the canonical key order.
package picture

import (
	"encoding/json"
	"errors"
)

// Schema is the version of the format described here.
const Schema = 1

// Caps. They are the rules of RFC 0060 and the phone's own caps.
const (
	// MaxUnits is the most nodes, rows, items and points in one picture.
	MaxUnits = 20_000
	// MaxText is the longest text, in bytes.
	MaxText = 64 * 1024
	// MaxBytes is the largest picture, as JSON.
	MaxBytes = 1 << 20
	// MaxParts is the most parts in one list of a picture, and points in its chart.
	MaxParts = 400
	// MaxParticipants is the most participants in a sequence.
	MaxParticipants = 8
	// MaxShots is the most pictures of a page.
	MaxShots = 4
	// MaxSize is the largest size or position, in points.
	MaxSize = 4000.0
	// MaxID is the longest id, in bytes.
	MaxID = 128
	// MaxColumns is the most columns in a table.
	MaxColumns = 64
	// MaxSeries is the most series in a chart.
	MaxSeries = 8
)

// The kinds a picture may be.
const (
	KindSequence = "sequence"
	KindDiagram  = "diagram"
	KindChart    = "chart"
	KindTable    = "table"
	KindPage     = "page"
	KindText     = "text"
)

// SectionVisual is the kind of a detail section whose body is a picture.
const SectionVisual = "visual"

// Closed lists. A value outside its list is refused.
var (
	// States says how a part stands in a change.
	States = []string{"new", "changed", "removed", "asked", "error", "ok"}
	// Icons are the small pictures a participant or a diagram node may show.
	Icons = []string{"phone", "mac", "person", "agent", "gateway", "db", "queue", "key", "web", "cloud", "money", "file", "test", "app"}
	// EdgeStyles say how a diagram's edge is drawn.
	EdgeStyles = []string{"flow", "data", "event", "fail", "call", "learn", "lease"}
	// OptionCodes are the answer codes a picture's for names, option_one first.
	OptionCodes = []string{"option_one", "option_two", "option_three", "option_four"}
)

// Code is why a picture was refused.
type Code string

// The refusals. Each one refuses the whole picture.
const (
	CodeNotJSON      Code = "not_json"      // the bytes are not one JSON value
	CodeTooBig       Code = "too_big"       // more than MaxBytes
	CodeNotObject    Code = "not_object"    // a part that must be an object is not
	CodeUnknownKind  Code = "unknown_kind"  // the kind is not one of the six
	CodeUnknownKey   Code = "unknown_key"   // a key Ahto does not know for that part
	CodeDuplicateKey Code = "duplicate_key" // a key twice in one object
	CodeBadType      Code = "bad_type"      // a value of the wrong JSON type
	CodeTooLong      Code = "too_long"      // a text over MaxText, or an id over MaxID
	CodeTooMany      Code = "too_many"      // more parts, participants, shots, columns or series than allowed
	CodeMissing      Code = "missing"       // a required key or a required part is not there
	CodeBadID        Code = "bad_id"        // an id that is empty, too long or already used
	CodeDangling     Code = "dangling"      // names a participant, node, group or step the picture does not have
	CodeBadValue     Code = "bad_value"     // outside a closed list or outside its range
	CodeBadImage     Code = "bad_image"     // a page's picture is not a PNG or JPEG in standard base64
	CodeTooManyUnits Code = "too_many_units"
	CodeBadFor       Code = "bad_for"   // a for that is not option_one to option_four
	CodeBadInput     Code = "bad_input" // what Make was given is empty or not a view tree or Mermaid text
)

// Refusal is the typed error of [Check]: a code for a program, a message for a person.
type Refusal struct {
	Code Code
	// Field is the JSON key the refusal is about, when it has one.
	Field string
	Msg   string
}

func (r *Refusal) Error() string { return r.Msg }

// AsRefusal returns the refusal inside err, or nil.
func AsRefusal(err error) *Refusal {
	var r *Refusal
	if errors.As(err, &r) {
		return r
	}
	return nil
}

// Picture is a picture as a program builds and masks it: every kind's fields in one struct,
// of which only the ones its kind allows are set (Check refuses the rest).
type Picture struct {
	Address      string        `json:"address,omitempty"`
	Changes      []string      `json:"changes,omitzero"`
	Columns      []string      `json:"columns,omitzero"`
	Edges        []Edge        `json:"edges,omitzero"`
	Focus        []int         `json:"focus,omitzero"`
	For          string        `json:"for,omitempty"`
	Groups       []Group       `json:"groups,omitzero"`
	Height       float64       `json:"height,omitempty"`
	ID           string        `json:"id,omitempty"`
	Kind         string        `json:"kind"`
	Labels       []string      `json:"labels,omitzero"`
	Nodes        []Node        `json:"nodes,omitzero"`
	Participants []Participant `json:"participants,omitzero"`
	Rows         [][]Cell      `json:"rows,omitzero"`
	Series       []Series      `json:"series,omitzero"`
	Shots        []Shot        `json:"shots,omitzero"`
	Steps        []Step        `json:"steps,omitzero"`
	Text         string        `json:"text,omitempty"`
	Title        string        `json:"title,omitempty"`
	Type         string        `json:"type,omitempty"`
	Unit         string        `json:"unit,omitempty"`
	Width        float64       `json:"width,omitempty"`
}

// Participant is one lane of a sequence.
type Participant struct {
	ID    string `json:"id"`
	Icon  string `json:"icon,omitempty"`
	Label string `json:"label"`
}

// Step is one message of a sequence, naming two participants.
type Step struct {
	From  string `json:"from"`
	Mark  string `json:"mark,omitempty"`
	Reply bool   `json:"reply,omitempty"`
	Text  string `json:"text,omitempty"`
	To    string `json:"to"`
}

// Group is a labelled run of steps (a sequence: First and Last are step numbers from 1) or a
// labelled box (a diagram: ID and the box; First is 0).
type Group struct {
	First int
	H     float64
	ID    string
	Label string
	Last  int
	W     float64
	X     float64
	Y     float64
}

// MarshalJSON writes the sequence form when First is set, else the box form.
func (g Group) MarshalJSON() ([]byte, error) {
	if g.First > 0 {
		return json.Marshal(struct {
			First int    `json:"first"`
			Label string `json:"label"`
			Last  int    `json:"last"`
		}{g.First, g.Label, g.Last})
	}
	return json.Marshal(struct {
		H     float64 `json:"h"`
		ID    string  `json:"id"`
		Label string  `json:"label"`
		W     float64 `json:"w"`
		X     float64 `json:"x"`
		Y     float64 `json:"y"`
	}{g.H, g.ID, g.Label, g.W, g.X, g.Y})
}

// UnmarshalJSON reads either form.
func (g *Group) UnmarshalJSON(b []byte) error {
	var o struct {
		First int     `json:"first"`
		H     float64 `json:"h"`
		ID    string  `json:"id"`
		Label string  `json:"label"`
		Last  int     `json:"last"`
		W     float64 `json:"w"`
		X     float64 `json:"x"`
		Y     float64 `json:"y"`
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return err
	}
	*g = Group(o)
	return nil
}

// Node is one box of a diagram.
type Node struct {
	Detail string  `json:"detail,omitempty"`
	Group  string  `json:"group,omitempty"`
	H      float64 `json:"h"`
	ID     string  `json:"id"`
	Kind   string  `json:"kind,omitempty"`
	Name   string  `json:"name"`
	Note   string  `json:"note,omitempty"`
	State  string  `json:"state,omitempty"`
	W      float64 `json:"w"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
}

// Edge is one arrow of a diagram, naming two nodes.
type Edge struct {
	From  string `json:"from"`
	Label string `json:"label,omitempty"`
	State string `json:"state,omitempty"`
	Style string `json:"style,omitempty"`
	To    string `json:"to"`
}

// Series is one line or bar set of a chart: a value per label, nil for none.
type Series struct {
	Name   string     `json:"name"`
	State  string     `json:"state,omitempty"`
	Values []*float64 `json:"values"`
}

// Shot is one picture of a page: a PNG or JPEG in standard base64.
type Shot struct {
	Label string  `json:"label,omitempty"`
	PNG   string  `json:"png"`
	Width float64 `json:"width"`
}

// Cell is one table cell: a text, a number, true or false, null, or a text with a state.
type Cell struct {
	Kind  CellKind
	Text  string
	Num   float64
	Bool  bool
	State string
}

// CellKind says which value a Cell holds.
type CellKind uint8

// The cell kinds. The zero value is null.
const (
	CellNull CellKind = iota
	CellText
	CellNum
	CellBool
	CellState // an object {text, state}
)

// MarshalJSON writes the cell as the format has it.
func (c Cell) MarshalJSON() ([]byte, error) {
	switch c.Kind {
	case CellText:
		return json.Marshal(c.Text)
	case CellNum:
		return json.Marshal(c.Num)
	case CellBool:
		return json.Marshal(c.Bool)
	case CellState:
		return json.Marshal(struct {
			State string `json:"state,omitempty"`
			Text  string `json:"text"`
		}{c.State, c.Text})
	}
	return []byte("null"), nil
}

// UnmarshalJSON reads a cell (a picture that passed Check holds nothing else).
func (c *Cell) UnmarshalJSON(b []byte) error {
	*c = Cell{}
	if len(b) == 0 {
		return errors.New("picture: empty cell")
	}
	switch b[0] {
	case 'n':
	case 't', 'f':
		c.Kind = CellBool
		return json.Unmarshal(b, &c.Bool)
	case '"':
		c.Kind = CellText
		return json.Unmarshal(b, &c.Text)
	case '{':
		c.Kind = CellState
		var o struct {
			State string `json:"state"`
			Text  string `json:"text"`
		}
		if err := json.Unmarshal(b, &o); err != nil {
			return err
		}
		c.Text, c.State = o.Text, o.State
	default:
		c.Kind = CellNum
		return json.Unmarshal(b, &c.Num)
	}
	return nil
}

// Parse reads picture JSON that has passed [Check].
func Parse(b []byte) (*Picture, error) {
	var p Picture
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	return &p, nil
}
