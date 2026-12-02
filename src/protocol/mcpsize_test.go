package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestFit(t *testing.T) {
	items := make([]string, 200)
	for i := range items {
		items[i] = fmt.Sprintf("item-%03d-%s", i, strings.Repeat("x", 40))
	}
	raw, _ := json.Marshal(map[string]any{"repo": "r", "files": items, "count": 200})

	// Under the cap and with no skip, the answer is the same bytes.
	if got := fit(raw, len(raw), 0); string(got) != string(raw) {
		t.Fatalf("fits: %s", got)
	}

	// Read it all in parts: every part fits, keeps the other fields, and the parts put
	// together are the whole list.
	var all []string
	skip, parts := 0, 0
	for {
		out := fit(raw, 2048, skip)
		if len(out) > 2048 {
			t.Fatalf("part of %d bytes over the cap", len(out))
		}
		var got struct {
			Repo  string     `json:"repo"`
			Files []string   `json:"files"`
			Count int        `json:"count"`
			Cut   *Truncated `json:"_truncated"`
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		if got.Repo != "r" || got.Count != 200 || got.Cut == nil || got.Cut.Field != "files" || got.Cut.Unit != "items" ||
			got.Cut.Total != 200 || got.Cut.Skipped != skip || got.Cut.Returned != len(got.Files) || got.Cut.MaxBytes != 2048 {
			t.Fatalf("part %d: %+v %+v", parts, got, got.Cut)
		}
		all = append(all, got.Files...)
		parts++
		if got.Cut.NextSkip == 0 {
			break
		}
		skip = got.Cut.NextSkip
	}
	if strings.Join(all, ",") != strings.Join(items, ",") || parts < 4 {
		t.Errorf("%d parts, %d items", parts, len(all))
	}

	// A text is cut at whole lines.
	var b strings.Builder
	for i := range 300 {
		fmt.Fprintf(&b, "line %d \"quoted\" \\ tab\t\n", i)
	}
	raw, _ = json.Marshal(map[string]any{"path": "a.go", "content": b.String()})
	var text string
	for skip := 0; ; {
		out := fit(raw, 1500, skip)
		var got struct {
			Content string     `json:"content"`
			Cut     *Truncated `json:"_truncated"`
		}
		if len(out) > 1500 || json.Unmarshal(out, &got) != nil || got.Cut == nil || got.Cut.Unit != "lines" || got.Cut.Total != 300 {
			t.Fatalf("text part: %d bytes %s", len(out), out[:min(len(out), 200)])
		}
		if !strings.HasSuffix(got.Content, "\n") {
			t.Fatalf("not cut at a line: %q", got.Content[len(got.Content)-10:])
		}
		text += got.Content
		if got.Cut.NextSkip == 0 {
			break
		}
		skip = got.Cut.NextSkip
	}
	if text != b.String() {
		t.Error("the text parts do not add up to the text")
	}

	// Fields that pass the cap alone still let the reader move on: one item per part.
	raw, _ = json.Marshal(map[string]any{"meta": strings.Repeat("m", 3000), "items": []string{"a", "b", "c"}, "more": []string{strings.Repeat("z", 4000)}})
	for skip, n := 0, 0; ; n++ {
		var got struct {
			Items []string   `json:"items"`
			Cut   *Truncated `json:"_truncated"`
		}
		if json.Unmarshal(fit(raw, 1024, skip), &got) != nil || got.Cut == nil || n > 3 {
			t.Fatalf("over the cap alone, part %d: %+v", n, got)
		}
		if got.Cut.NextSkip == 0 {
			break
		}
		if got.Cut.NextSkip <= skip {
			t.Fatalf("next_skip %d does not move on from %d", got.Cut.NextSkip, skip)
		}
		skip = got.Cut.NextSkip
	}

	// Not an object, or nothing to cut: as it is.
	for _, in := range []string{`[1,2,3]`, `{"a":1,"b":2}`} {
		if got := fit([]byte(in), 1024, 0); string(got) != in {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestSizeOptions(t *testing.T) {
	rest, maxBytes, skip, err := sizeOptions([]byte(`{"path":"a","max_bytes":4096,"skip":10}`), false)
	if err != nil || string(rest) != `{"path":"a"}` || maxBytes != 4096 || skip != 10 {
		t.Errorf("%s %d %d %v", rest, maxBytes, skip, err)
	}
	rest, maxBytes, skip, err = sizeOptions([]byte(`{"path":"a"}`), false)
	if err != nil || string(rest) != `{"path":"a"}` || maxBytes != DefaultMaxBytes || skip != 0 {
		t.Errorf("unset: %s %d %d %v", rest, maxBytes, skip, err)
	}
	// Models often send a number as a string; it is read like the number.
	rest, maxBytes, skip, err = sizeOptions([]byte(`{"path":"a","max_bytes":"400000","skip":" 20"}`), false)
	if err != nil || string(rest) != `{"path":"a"}` || maxBytes != 400000 || skip != 20 {
		t.Errorf("strings: %s %d %d %v", rest, maxBytes, skip, err)
	}
	for _, bad := range []string{`{"max_bytes":10}`, `{"max_bytes":"big"}`, `{"max_bytes":"10"}`, `{"max_bytes":"4096.5"}`,
		`{"skip":-1}`, `{"skip":"-1"}`, `{"max_bytes":99999999}`, `{"max_bytes":true}`} {
		if _, _, _, err := sizeOptions([]byte(bad), false); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
	// A line-paged tool reads on with start_line, never skip.
	if _, _, _, err := sizeOptions([]byte(`{"skip":10}`), true); err == nil {
		t.Error("a line-paged tool took skip")
	}
	if _, maxBytes, _, err := sizeOptions([]byte(`{"max_bytes":2048}`), true); err != nil || maxBytes != 2048 {
		t.Errorf("a line-paged tool's max_bytes: %d %v", maxBytes, err)
	}
}

// TestPrune leaves out fields that hold nothing, at any depth, and keeps list places,
// zeros, false, empty strings and the text of what stays.
func TestPrune(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`{"a":[],"b":null,"c":{},"d":0,"e":false,"f":""}`, `{"d":0,"e":false,"f":""}`},
		// A function's rows, column by column, come back row by row, lifted to the top.
		{`{"rows":{"rows":"2","columns":[{"name":"p","type":"COLUMN_TYPE_VARCHAR","strings":["x",""],"ints":[],"nulls":[]},{"name":"n","type":"COLUMN_TYPE_INT64","ints":["0","4"],"nulls":[true,false]}]},"logs":[],"error":null,"cached":false}`,
			`{"columns":["p","n"],"rows":[["x",null],["",4]],"cached":false}`},
		// Floats, bools and an all-null column; a nested Batch is compacted in place.
		{`{"run":{"rows":{"rows":"2","columns":[{"name":"f","floats":[1.5,"NaN"]},{"name":"b","bools":[true,false]},{"name":"z","nulls":[true,true]}]}}}`,
			`{"run":{"rows":{"columns":["f","b","z"],"rows":[[1.5,true,null],["NaN",false,null]]}}}`},
		{`{"rows":{"rows":"0","columns":[{"name":"p","strings":[]}]}}`, `{"columns":["p"],"rows":[]}`},
		// Not a Batch: another field, or a column without a name, prunes as it was.
		{`{"rows":{"rows":"1","columns":[{"name":"p","strings":["x"]}],"more":1}}`, `{"rows":{"rows":"1","columns":[{"name":"p","strings":["x"]}],"more":1}}`},
		{`{"rows":{"rows":"1","columns":[{"strings":["x"]}]}}`, `{"rows":{"rows":"1","columns":[{"strings":["x"]}]}}`},
		{`{"columns":["a"],"rows":[[1]]}`, `{"columns":["a"],"rows":[[1]]}`},
		{`{"a":{"b":{"c":[]}},"k":1}`, `{"k":1}`},
		{`{"list":[null,{},{"x":[]},[]]}`, `{"list":[null,{},{},[]]}`},
		{`{"t":"a<b & \"c\"\n","n":1.50e3}`, `{"t":"a<b & \"c\"\n","n":1.50e3}`},
		{`{}`, `{}`},
		{`{"a":null}`, `{}`},
		{`[1,{"a":[]}]`, `[1,{}]`},
		{`"text"`, `"text"`},
	} {
		if got := string(prune([]byte(c.in))); got != c.want {
			t.Errorf("prune(%s) = %s, want %s", c.in, got, c.want)
		}
	}
}

// A function's rows, once pruned, page like any top-level list: fit cuts "rows" and
// next_skip reads the rest, each row whole.
func TestPruneFitRows(t *testing.T) {
	const n = 120
	paths := make([]string, n)
	counts := make([]string, n)
	for i := range paths {
		paths[i] = fmt.Sprintf("%q", fmt.Sprintf("src/dir/file-%03d.go", i))
		counts[i] = fmt.Sprintf("%q", fmt.Sprint(n-i))
	}
	raw := []byte(`{"rows":{"rows":"` + fmt.Sprint(n) + `","columns":[` +
		`{"name":"path","type":"COLUMN_TYPE_VARCHAR","strings":[` + strings.Join(paths, ",") + `]},` +
		`{"name":"commits","type":"COLUMN_TYPE_INT64","ints":[` + strings.Join(counts, ",") + `]}]},` +
		`"logs":[],"error":null}`)
	pruned := prune(raw)
	var seen []string
	skip := 0
	for {
		out := fit(pruned, 1024, skip)
		if len(out) > 1024 {
			t.Fatalf("part of %d bytes over the cap", len(out))
		}
		var got struct {
			Columns []string   `json:"columns"`
			Rows    [][]any    `json:"rows"`
			Cut     *Truncated `json:"_truncated"`
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if len(got.Columns) != 2 || got.Columns[0] != "path" {
			t.Fatalf("columns: %s", out)
		}
		for _, r := range got.Rows {
			if len(r) != 2 || r[1] != float64(n-len(seen)) {
				t.Fatalf("row %d: %v", len(seen), r)
			}
			seen = append(seen, r[0].(string))
		}
		if got.Cut == nil {
			break
		}
		if got.Cut.Field != "rows" || got.Cut.Total != n || got.Cut.NextSkip == 0 && len(seen) != n {
			t.Fatalf("cut: %+v", got.Cut)
		}
		if got.Cut.NextSkip == 0 {
			break
		}
		skip = got.Cut.NextSkip
	}
	if len(seen) != n || seen[n-1] != "src/dir/file-119.go" {
		t.Fatalf("read %d rows", len(seen))
	}
}
