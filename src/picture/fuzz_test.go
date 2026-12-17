package picture

import (
	"encoding/json"
	"testing"
)

// FuzzCheck: Check never panics, and a picture it passes is one the typed model reads and
// writes back as a picture it passes again (so Make's output is always accepted).
func FuzzCheck(f *testing.F) {
	for _, s := range allKinds {
		f.Add([]byte(s))
	}
	f.Add([]byte(`{"kind":"table","columns":["a"],"rows":[[null],[true],[1.5e3],[{"text":"x"}]]}`))
	f.Add([]byte(`{"kind":"text","text":"a😀b\ud800"}`))
	f.Add([]byte(`{"kind":"diagram","nodes":[{"id":"a","name":"A","x":0,"y":0,"w":4000,"h":4000}]}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		_ = CheckDetail(b)
		if Check(b) != nil {
			return
		}
		p, err := Parse(b)
		if err != nil {
			t.Fatalf("passes Check, but does not parse: %v\n%s", err, b)
		}
		out, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := Check(out); err != nil {
			t.Fatalf("passes Check, but its model does not: %v\n%s\n%s", err, b, out)
		}
	})
}

// FuzzFromMermaid: the converter never panics, and what it converts is a picture that Make
// accepts, whatever the text.
func FuzzFromMermaid(f *testing.F) {
	for _, s := range []string{
		"flowchart LR\n a[A] -->|x| b{{B}}\n b -.-> c([C])\n subgraph g [G]\n c\n end",
		"graph TD\nA-->B\nB-->C\nC-->A",
		"sequenceDiagram\n actor U as Owner\n U->>+G: hi\n alt a\n G-->>U: 1\n else b\n G-xU: 2\n end\n Note over U: x",
		"---\ntitle: T\n---\nflowchart BT\n A == x ==> B; B <--> C & D",
		"pie title Pets",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		p, err := FromMermaid(src)
		if err == nil {
			if _, err := json.Marshal(p); err != nil {
				t.Fatal(err)
			}
		}
		if len(src) > MaxText {
			return
		}
		if m, err := Make(src, "", testMask); err == nil {
			if err := Check(m.JSON); err != nil {
				t.Fatalf("Make made what Check refuses: %v\n%s", err, m.JSON)
			}
		}
	})
}
