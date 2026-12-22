package picture

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/internal/redact"
)

// testMask is the gateway's own masker, as the picture service gives it to Make.
func testMask(s string) string { return redact.Text(s, MaxText) }

// pngHead is a PNG's first twelve bytes, in standard base64.
const pngHead = "iVBORw0KGgoAAAAN"

// Invented data only.
const (
	seqJSON = `{"kind":"sequence","title":"How it runs today",
	 "participants":[{"id":"app","label":"App","icon":"phone"},{"id":"gw","label":"Gateway","icon":"gateway"},{"id":"auth","label":"Auth","icon":"key"}],
	 "steps":[{"from":"app","to":"gw","text":"GET /invoices"},
	          {"from":"gw","to":"app","text":"401 expired","reply":true,"mark":"error"},
	          {"from":"gw","to":"auth","text":"refresh"}],
	 "groups":[{"label":"on 401","first":2,"last":3}],"focus":[3]}`
	diagJSON = `{"kind":"diagram","title":"Each service decides its own",
	 "nodes":[{"id":"c","name":"Client","kind":"phone","x":10,"y":10,"w":120,"h":46},
	          {"id":"g","name":"Gateway","detail":"edge","kind":"gateway","x":200,"y":10,"w":120,"h":46,"group":"edge","state":"new","note":"Checks the token"}],
	 "edges":[{"from":"c","to":"g","label":"calls","style":"data","state":"changed"}],
	 "groups":[{"id":"edge","label":"Edge","x":190,"y":0,"w":140,"h":70}]}`
	chartJSON = `{"kind":"chart","type":"bar","labels":["Mon","Tue"],"series":[{"name":"Builds","values":[3,null],"state":"changed"}],"unit":"min"}`
	tableJSON = `{"kind":"table","columns":["Service","State"],"rows":[["Gateway",{"text":"moved","state":"changed"}],["Auth",2]]}`
	pageJSON  = `{"kind":"page","title":"Pricing page","address":"localhost:5173/pricing","shots":[{"label":"phone","width":390,"png":"` + pngHead + `"}],"changes":["New plan row"]}`
	textJSON  = `{"kind":"text","text":"Plain words."}`
)

var allKinds = []string{seqJSON, diagJSON, chartJSON, tableJSON, pageJSON, textJSON}

// mut is base with f applied to its decoded form.
func mut(t testing.TB, base string, f func(m map[string]any)) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(base), &m); err != nil {
		t.Fatal(err)
	}
	f(m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func at(m map[string]any, path ...any) any {
	var v any = m
	for _, p := range path {
		switch k := p.(type) {
		case string:
			v = v.(map[string]any)[k]
		case int:
			v = v.([]any)[k]
		}
	}
	return v
}

func set(m map[string]any, v any, path ...any) {
	parent := at(m, path[:len(path)-1]...)
	switch k := path[len(path)-1].(type) {
	case string:
		parent.(map[string]any)[k] = v
	case int:
		parent.([]any)[k] = v
	}
}

func TestEachKindIsTakenWithItsTextForm(t *testing.T) {
	for _, v := range allKinds {
		var k struct{ Kind string }
		_ = json.Unmarshal([]byte(v), &k)
		m, err := Make(v, "", testMask)
		if err != nil {
			t.Fatalf("%s: %v", k.Kind, err)
		}
		if m.From != MadeView {
			t.Errorf("%s: from %q", k.Kind, m.From)
		}
		if m.Picture.Text == "" {
			t.Errorf("%s has no text form", k.Kind)
		}
		if err := Check(m.JSON); err != nil {
			t.Errorf("%s: made JSON fails Check: %v", k.Kind, err)
		}
	}
	// The text rules: one numbered line per step; one line per node, then per edge.
	s, _ := Make(seqJSON, "", testMask)
	if want := "1. App → Gateway: GET /invoices\n2. Gateway → App (reply): 401 expired (error)\n3. Gateway → Auth: refresh (asked)\n2–3: on 401"; s.Picture.Text != want {
		t.Errorf("sequence text:\n%q\nwant\n%q", s.Picture.Text, want)
	}
	d, _ := Make(diagJSON, "", testMask)
	if want := "Client\nGateway (edge) (new): Checks the token\nClient → Gateway: calls (changed)"; d.Picture.Text != want {
		t.Errorf("diagram text:\n%q\nwant\n%q", d.Picture.Text, want)
	}
	// The board the phone and the Mac agree on, when the agent left it out.
	if d.Picture.Width != 346 || d.Picture.Height != 86 {
		t.Errorf("board %v x %v, want 346 x 86", d.Picture.Width, d.Picture.Height)
	}
	// An agent's own words come first, then the rule's.
	own, err := Make(mut(t, seqJSON, func(m map[string]any) { m["text"] = "The refresh is what changes." }), "", testMask)
	if err != nil || !strings.HasPrefix(own.Picture.Text, "The refresh is what changes.\n\n1. App") {
		t.Errorf("own words: %v %q", err, own.Picture.Text)
	}
	// The other rules, as RFC 0060 states them.
	for _, c := range []struct{ in, want string }{
		{chartJSON, "Builds (changed): Mon 3 min, Tue none"},
		{tableJSON, "Service | State\nGateway | moved (changed)\nAuth | 2"},
		{pageJSON, "localhost:5173/pricing\nPicture 1: phone (390 wide)\n- New plan row"},
	} {
		m, err := Make(c.in, "", testMask)
		if err != nil || m.Picture.Text != c.want {
			t.Errorf("text rule: %v\n%q\nwant\n%q", err, m.Picture.Text, c.want)
		}
	}
}

// One space stands before a unit, however the agent spaced it; the picture keeps its unit as
// it was given, and a unit of spaces alone is no unit.
func TestUnitIsOneSpaceFromItsValue(t *testing.T) {
	for unit, want := range map[string]string{
		"ms":   "Builds (changed): Mon 3 ms, Tue none",
		" ms":  "Builds (changed): Mon 3 ms, Tue none",
		" ms ": "Builds (changed): Mon 3 ms, Tue none",
		" ":    "Builds (changed): Mon 3, Tue none",
	} {
		m, err := Make(mut(t, chartJSON, func(m map[string]any) { m["unit"] = unit }), "", testMask)
		if err != nil {
			t.Fatalf("unit %q: %v", unit, err)
		}
		if m.Picture.Text != want {
			t.Errorf("unit %q: text %q, want %q", unit, m.Picture.Text, want)
		}
		if m.Picture.Unit != unit {
			t.Errorf("unit %q became %q in the picture", unit, m.Picture.Unit)
		}
	}
}

func TestEveryRuleRefusesTheWholePicture(t *testing.T) {
	many := make([]any, 401)
	for i := range many {
		many[i] = map[string]any{"from": "app", "to": "gw", "text": "x"}
	}
	rows := make([]any, 401)
	for i := range rows {
		rows[i] = []any{i, i}
	}
	ps := make([]any, 9)
	for i := range ps {
		ps[i] = map[string]any{"id": "p" + string(rune('a'+i)), "label": "P"}
	}
	pg := `{"kind":"page","shots":[{"label":"phone","width":390,"png":"` + pngHead + `"}]}`
	cases := []struct {
		name string
		base string
		f    func(m map[string]any)
		code Code
		msg  string
	}{
		{"unknown kind", seqJSON, func(m map[string]any) { m["kind"] = "canvas" }, CodeUnknownKind, "kind"},
		{"unknown key", seqJSON, func(m map[string]any) { m["script"] = "alert(1)" }, CodeUnknownKey, "script"},
		{"key of another kind", seqJSON, func(m map[string]any) { m["nodes"] = []any{} }, CodeUnknownKey, "nodes"},
		{"link in a node", diagJSON, func(m map[string]any) { set(m, "https://example.com", "nodes", 0, "href") }, CodeUnknownKey, "href"},
		{"number as text", diagJSON, func(m map[string]any) { set(m, "10", "nodes", 0, "x") }, CodeBadValue, "0 to 4000"},
		{"reply not a bool", seqJSON, func(m map[string]any) { set(m, "yes", "steps", 0, "reply") }, CodeBadType, "true or false"},
		{"unknown icon", diagJSON, func(m map[string]any) { set(m, "rocket", "nodes", 0, "kind") }, CodeBadValue, "icon"},
		{"unknown state", diagJSON, func(m map[string]any) { set(m, "great", "edges", 0, "state") }, CodeBadValue, "state"},
		{"401 steps", seqJSON, func(m map[string]any) { m["steps"] = many }, CodeTooMany, "at most 400"},
		{"401 rows", `{"kind":"table","columns":["a","b"]}`, func(m map[string]any) { m["rows"] = rows }, CodeTooMany, "at most 400"},
		{"9 participants", seqJSON, func(m map[string]any) { m["participants"] = ps }, CodeTooMany, "1 to 8 participants"},
		{"edge to nowhere", diagJSON, func(m map[string]any) { set(m, "nowhere", "edges", 0, "to") }, CodeDangling, "does not have"},
		{"step to nobody", seqJSON, func(m map[string]any) { set(m, "db", "steps", 0, "to") }, CodeDangling, "does not have"},
		{"node in no group", diagJSON, func(m map[string]any) { set(m, "core", "nodes", 1, "group") }, CodeDangling, "does not have"},
		{"group past the steps", seqJSON, func(m map[string]any) { set(m, 9, "groups", 0, "last") }, CodeDangling, "1 to 3"},
		{"group backwards", seqJSON, func(m map[string]any) { set(m, 2, "groups", 0, "last"); set(m, 3, "groups", 0, "first") }, CodeBadValue, "ends before"},
		{"negative position", diagJSON, func(m map[string]any) { set(m, -1, "nodes", 0, "x") }, CodeBadValue, "0 to 4000"},
		{"size over 4000", diagJSON, func(m map[string]any) { set(m, 4001, "nodes", 0, "w") }, CodeBadValue, "0 to 4000"},
		{"box past 4000", diagJSON, func(m map[string]any) { set(m, 3950, "nodes", 0, "x") }, CodeBadValue, "past 4000"},
		{"zero board", diagJSON, func(m map[string]any) { m["width"] = 0 }, CodeBadValue, "0 to 4000"},
		{"duplicate node id", diagJSON, func(m map[string]any) { set(m, "c", "nodes", 1, "id") }, CodeBadID, "two of the picture's nodes"},
		{"empty id", diagJSON, func(m map[string]any) { set(m, "", "nodes", 1, "id") }, CodeBadID, "id of 1 to 128"},
		{"long id", diagJSON, func(m map[string]any) { set(m, strings.Repeat("a", 129), "nodes", 1, "id") }, CodeBadID, "id of 1 to 128"},
		{"link as picture", pg, func(m map[string]any) { set(m, "https://example.com/shot.png", "shots", 0, "png") }, CodeBadImage, "PNG or JPEG"},
		{"gif as picture", pg, func(m map[string]any) { set(m, "R0lGODlhLW5vdC1hbi1pbWFnZQ==", "shots", 0, "png") }, CodeBadImage, "PNG or JPEG"},
		{"url on a shot", pg, func(m map[string]any) { set(m, "https://example.com", "shots", 0, "url") }, CodeUnknownKey, "url"},
		{"five shots", pg, func(m map[string]any) {
			s := at(m, "shots", 0)
			m["shots"] = []any{s, s, s, s, s}
		}, CodeTooMany, "1 to 4"},
		{"for is not an option", seqJSON, func(m map[string]any) { m["for"] = "allow_once" }, CodeBadFor, "option_one"},
		{"a view never nests", `{"kind":"layout"}`, func(m map[string]any) {}, CodeUnknownKind, "kind"},
		{"a layout's children", `{"kind":"layout","children":[]}`, func(m map[string]any) {}, CodeUnknownKey, "children"},
		{"empty text picture", textJSON, func(m map[string]any) { m["text"] = "" }, CodeMissing, "has its text"},
		{"chart of 9 series", chartJSON, func(m map[string]any) {
			s := at(m, "series", 0)
			m["series"] = []any{s, s, s, s, s, s, s, s, s}
		}, CodeTooMany, "1 to 8 series"},
		{"chart value not a number", chartJSON, func(m map[string]any) { set(m, "x", "series", 0, "values", 0) }, CodeBadType, "number or null"},
		{"chart short series", chartJSON, func(m map[string]any) { set(m, []any{1}, "series", 0, "values") }, CodeBadValue, "one value per label"},
		{"table row too short", tableJSON, func(m map[string]any) { set(m, []any{"x"}, "rows", 0) }, CodeBadType, "as long as its columns"},
		{"table cell a list", tableJSON, func(m map[string]any) { set(m, []any{1}, "rows", 0, 0) }, CodeBadType, "a table cell"},
		{"table cell state", tableJSON, func(m map[string]any) { set(m, "great", "rows", 0, 1, "state") }, CodeBadValue, "state"},
		{"text over 64 KB", textJSON, func(m map[string]any) { m["text"] = strings.Repeat("a", MaxText+1) }, CodeTooLong, "64"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := mut(t, c.base, c.f)
			_, err := Make(in, "", testMask)
			r := AsRefusal(err)
			if r == nil {
				t.Fatalf("not refused: %v", err)
			}
			if r.Code != c.code || !strings.Contains(r.Msg, c.msg) {
				t.Errorf("refused as %s %q, want %s containing %q", r.Code, r.Msg, c.code, c.msg)
			}
			if got := AsRefusal(Check([]byte(in))); got == nil || got.Code != c.code {
				t.Errorf("Check says %v", got)
			}
		})
	}
	for _, in := range []string{"", "[]", `"x"`, `{"kind":"text","text":"a"} x`, `{"kind":"text","text":"a","text":"b"}`, `{"kind":"text","text":"a\u00"}`} {
		if Check([]byte(in)) == nil {
			t.Errorf("%q passes", in)
		}
	}
	if _, err := Make("[1]", "", testMask); err == nil {
		t.Error("a list is a picture")
	}
	if r := AsRefusal(Check(make([]byte, MaxBytes+1))); r == nil || r.Code != CodeTooBig {
		t.Errorf("a megabyte over: %v", r)
	}
}

func TestAnOptionsPictureKeepsItsForAndAWrongOneIsRefused(t *testing.T) {
	m, err := Make(diagJSON, "option_two", testMask)
	if err != nil || m.Picture.For != "option_two" {
		t.Fatalf("%v %+v", err, m)
	}
	_, err = Make(mut(t, diagJSON, func(m map[string]any) { m["for"] = "option_one" }), "option_two", testMask)
	if err == nil || !strings.Contains(err.Error(), "belongs to option_two") {
		t.Errorf("wrong for: %v", err)
	}
	// Mermaid sent as text keeps it too.
	tx, err := Make("pie title Pets\n \"Dogs\" : 3", "option_three", testMask)
	if err != nil || tx.From != MadeText || tx.Picture.For != "option_three" {
		t.Errorf("%v %+v", err, tx)
	}
}

func TestSecretsAreMaskedWordByWordAndTheJSONStaysWhole(t *testing.T) {
	secret := "sk-ant-" + "abcdefghij1234567890" // short and made up: no secret rule knows it, the cautious mask does
	in := mut(t, seqJSON, func(m map[string]any) { set(m, "refresh with key="+secret, "steps", 2, "text") })
	m, err := Make(in, "", testMask)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(m.JSON), secret) || strings.Contains(m.Picture.Text, secret) {
		t.Errorf("secret kept: %s", m.JSON)
	}
	if err := Check(m.JSON); err != nil {
		t.Error(err)
	}
	// The book masks again and keeps a picture a picture; anything else is not one.
	again, ok := Reseal(in, testMask)
	if !ok || strings.Contains(again, secret) {
		t.Errorf("reseal: %v %s", ok, again)
	}
	if _, ok := Reseal(`{"kind":"canvas","x":"`+secret+`"}`, testMask); ok {
		t.Error("a canvas resealed")
	}
	if _, ok := Reseal("not json", testMask); ok {
		t.Error("text resealed")
	}
	// Names from closed lists are never masked, so a masked word cannot break them.
	if sealed, ok := Reseal(diagJSON, testMask); !ok || !strings.Contains(sealed, `"kind":"gateway"`) {
		t.Errorf("closed names: %v %s", ok, sealed)
	}
}

func TestMadeJSONIsInSortedKeyOrder(t *testing.T) {
	m, err := Make(diagJSON, "", testMask)
	if err != nil {
		t.Fatal(err)
	}
	// What the phone hashes is the section's body: keys sorted at every level, as a
	// map-based writer would write them.
	var v any
	_ = json.Unmarshal(m.JSON, &v)
	sorted, _ := json.Marshal(v)
	if string(sorted) != string(m.JSON) {
		t.Errorf("not in sorted key order:\n%s\n%s", m.JSON, sorted)
	}
}

func TestCheckDetailRefusesABadVisualAndPassesTheRest(t *testing.T) {
	sec := func(kind, body string) string {
		b, _ := json.Marshal(body)
		return `{"body":` + string(b) + `,"kind":"` + kind + `","title":"t"}`
	}
	detail := func(secs ...string) []byte {
		return []byte(`{"answers":[],"id":"i","kind":"agent_ask","sections":[` + strings.Join(secs, ",") + `]}`)
	}
	good := sec("visual", seqJSON)
	for name, in := range map[string][]byte{
		"no sections":       []byte(`{"id":"i","kind":"agent_ask","sections":[]}`),
		"plain text":        []byte("plain words with a \\ and visual"),
		"a text section":    detail(sec("text", `{"kind":"canvas"}`)),
		"a good picture":    detail(sec("text", "hi"), good),
		"visual in a title": []byte(`{"sections":[{"body":"x","title":"visual"}]}`),
		"no hint at all":    []byte(`{"sections":[{"body":"x","title":"t"}]}`),
		"a quoted command":  []byte(`{"sections":[{"body":"go test \"./...\"","kind":"call"}]}`),
	} {
		if err := CheckDetail(in); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	artSec := func(extra string) string {
		b, _ := json.Marshal(seqJSON)
		return `{"body":` + string(b) + `,"kind":"visual"` + extra + `}`
	}
	for name, in := range map[string][]byte{
		"from an artifact":        detail(artSec(`,"artifact":"flow","version":2`)),
		"no artifact":             detail(artSec(``)),
		"a text section's claims": detail(`{"artifact":1,"body":"x","kind":"text","version":0}`),
	} {
		if err := CheckDetail(in); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, extra := range map[string]string{
		"artifact alone":    `,"artifact":"flow"`,
		"version alone":     `,"version":2`,
		"version 0":         `,"artifact":"flow","version":0`,
		"version a text":    `,"artifact":"flow","version":"2"`,
		"version negative":  `,"artifact":"flow","version":-1`,
		"version too big":   `,"artifact":"flow","version":4294967296`,
		"artifact empty":    `,"artifact":"","version":1`,
		"artifact a number": `,"artifact":7,"version":1`,
		"artifact too long": `,"artifact":"` + strings.Repeat("a", MaxID+1) + `","version":1`,
		"artifact twice":    `,"artifact":"a","artifact":"b","version":1`,
		"version twice":     `,"artifact":"a","version":1,"version":2`,
	} {
		if AsRefusal(CheckDetail(detail(artSec(extra)))) == nil {
			t.Errorf("%s: passes", name)
		}
	}
	deep := strings.Repeat("[", 100) + strings.Repeat("]", 100)
	for name, in := range map[string][]byte{
		"a canvas":             detail(good, sec("visual", `{"kind":"canvas"}`)),
		"not JSON body":        detail(sec("visual", "text")),
		"a link as shot":       detail(sec("visual", strings.Replace(pageJSON, pngHead, "https://example.com/a.png", 1))),
		"no body":              []byte(`{"sections":[{"kind":"visual","title":"t"}]}`),
		"a null body":          []byte(`{"sections":[{"body":null,"kind":"visual"}]}`),
		"a number body":        []byte(`{"sections":[{"body":1,"kind":"visual"}]}`),
		"escaped kind":         detail(strings.Replace(sec("text", "hi"), `"text"`, `"\u0076isual"`, 1)),
		"kind twice":           []byte(`{"sections":[{"kind":"text","body":"x","kind":"visual"}]}`),
		"kind twice, bad last": []byte(`{"sections":[{"kind":"visual","body":"{\"kind\":\"canvas\"}","kind":"text"}]}`),
		"body twice":           []byte(`{"sections":[{"body":"x","body":"y","kind":"visual"}]}`),
		"sections twice":       []byte(`{"sections":[],"sections":[{"kind":"visual"}]}`),
		"deep value before":    []byte(`{"a":` + deep + `,"sections":[{"body":"{\"kind\":\"canvas\"}","kind":"visual"}]}`),
		"broken before":        []byte(`{"a":tru,"sections":[{"body":"{}","kind":"visual"}]}`),
		"bytes after":          append(detail(good), " x"...),
		"unclosed":             []byte(`{"sections":[{"body":"{}","kind":"visual"}]`),
	} {
		r := AsRefusal(CheckDetail(in))
		if r == nil {
			t.Errorf("%s: passes", name)
		}
	}
	// A deep value that is fine does not hide a good picture, nor refuse it.
	if err := CheckDetail([]byte(`{"a":` + deep + `,"sections":[` + good + `]}`)); err != nil {
		t.Errorf("deep and good: %v", err)
	}
	if r := AsRefusal(CheckDetail(detail(good, sec("visual", "text")))); r == nil || !strings.Contains(r.Msg, "visual section 2") {
		t.Errorf("which section: %v", r)
	}
}

// The claims of the benchmarks, held as tests: a picture that passes and a detail that has
// none allocate nothing.
func TestCheckAllocatesNothingWhenItPasses(t *testing.T) {
	if raceOn {
		t.Skip("the race detector makes sync.Pool drop items")
	}
	d := []byte(`{"id":"i","kind":"permission_prompt","sections":[{"body":"go test \"./...\"","kind":"call"}]}`)
	plain := []byte(`{"id":"i","kind":"agent_ask","sections":[{"body":"Should the gateway refresh the token?","title":"Ask"}]}`)
	body, _ := json.Marshal(seqJSON)
	withPicture := []byte(`{"sections":[{"body":` + string(body) + `,"kind":"visual"}]}`)
	seq, diag, table := []byte(seqJSON), []byte(diagJSON), []byte(tableJSON)
	for name, f := range map[string]func(){
		"Check sequence": func() { _ = Check(seq) },
		"Check diagram":  func() { _ = Check(diag) },
		"Check table":    func() { _ = Check(table) },
		"detail quoted":  func() { _ = CheckDetail(d) },
		"detail plain":   func() { _ = CheckDetail(plain) },
		"detail picture": func() { _ = CheckDetail(withPicture) },
	} {
		f() // warm the pool
		if n := testing.AllocsPerRun(100, f); n != 0 {
			t.Errorf("%s allocates %v", name, n)
		}
	}
	if err := CheckDetail(withPicture); err != nil {
		t.Fatal(err)
	}
}

// The checker's scratch is pooled: many goroutines at once see the same answers (run with -race).
func TestCheckIsSafeAcrossGoroutines(t *testing.T) {
	bad := []byte(mut(t, seqJSON, func(m map[string]any) { set(m, "db", "steps", 0, "to") }))
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				for _, v := range allKinds {
					if err := Check([]byte(v)); err != nil {
						t.Error(err)
						return
					}
				}
				if r := AsRefusal(Check(bad)); r == nil || r.Code != CodeDangling {
					t.Errorf("bad picture: %v", r)
					return
				}
			}
		}()
	}
	wg.Wait()
}
