package picture

import (
	"slices"
	"strings"
	"testing"
)

func TestAMermaidFlowchartBecomesALaidOutDiagram(t *testing.T) {
	src := "---\ntitle: Sign in\n---\nflowchart LR\n  %% a comment\n  app[Phone app] -->|token| gw{{Gateway}}\n  gw -.-> auth([Auth])\n  gw --> db[(Users)] & cache\n  subgraph core [Core services]\n    auth\n    db\n  end\n  db -- fails --x gw\n  classDef hot fill:#f00\n"
	m, err := Make(src, "", testMask)
	if err != nil || m.From != MadeMermaid {
		t.Fatalf("%v from %q: %s", err, m.From, m.Why)
	}
	p := m.Picture
	if p.Kind != KindDiagram || p.Title != "Sign in" {
		t.Fatalf("%s %q", p.Kind, p.Title)
	}
	var names []string
	node := map[string]Node{}
	for _, n := range p.Nodes {
		names = append(names, n.Name)
		node[n.ID] = n
	}
	if want := []string{"Phone app", "Gateway", "Auth", "Users", "cache"}; !slices.Equal(names, want) {
		t.Fatalf("names %q", names)
	}
	if node["db"].Kind != "db" || node["auth"].Group != "core" {
		t.Errorf("db %+v auth %+v", node["db"], node["auth"])
	}
	// Left to right: each layer further right.
	if !(node["app"].X < node["gw"].X && node["gw"].X < node["auth"].X) {
		t.Errorf("layers %v %v %v", node["app"].X, node["gw"].X, node["auth"].X)
	}
	if len(p.Edges) != 5 || p.Edges[0].Label != "token" || p.Edges[1].Style != "event" || p.Edges[4].Label != "fails" || p.Edges[4].Style != "fail" {
		t.Errorf("edges %+v", p.Edges)
	}
	if len(p.Groups) != 1 || p.Groups[0].Label != "Core services" {
		t.Errorf("groups %+v", p.Groups)
	}
	if !strings.Contains(p.Text, "Phone app → Gateway: token") {
		t.Errorf("text %q", p.Text)
	}
	// Top-down, the layers go down, and a cycle still lays out.
	td, err := Make("graph TD\nA-->B\nB-->C\nC-->A", "", testMask)
	if err != nil || td.From != MadeMermaid {
		t.Fatalf("%v %s", err, td.Why)
	}
	y := map[string]float64{}
	for _, n := range td.Picture.Nodes {
		y[n.ID] = n.Y
	}
	if !(y["A"] < y["B"] && y["B"] < y["C"]) {
		t.Errorf("a cycle does not lay out: %v", y)
	}
	// BT and RL turn the layers the other way.
	bt, _ := FromMermaid("graph BT\nA-->B")
	if bt.Nodes[0].Y <= bt.Nodes[1].Y {
		t.Errorf("BT: %+v", bt.Nodes)
	}
	rl, _ := FromMermaid("graph RL\nA-->B")
	if rl.Nodes[0].X <= rl.Nodes[1].X {
		t.Errorf("RL: %+v", rl.Nodes)
	}
	// Both ways, and a link label written either way.
	both, err := FromMermaid("graph TD\nA <--> B\nA == go ==> C")
	if err != nil || len(both.Edges) != 3 || both.Edges[2].Label != "go" {
		t.Errorf("both ways: %v %+v", err, both)
	}
}

func TestAMermaidSequenceBecomesASequence(t *testing.T) {
	src := "sequenceDiagram\n  title Refresh\n  actor U as Owner\n  participant G as Gateway\n  U->>+G: GET /invoices\n  alt expired\n    G-->>U: 401\n  else fresh\n    G-->>U: 200\n  end\n  G-xA: refresh fails\n  Note over A: retries once\n"
	m, err := Make(src, "", testMask)
	if err != nil || m.From != MadeMermaid {
		t.Fatalf("%v from %q: %s", err, m.From, m.Why)
	}
	p := m.Picture
	if p.Kind != KindSequence || p.Title != "Refresh" {
		t.Fatalf("%s %q", p.Kind, p.Title)
	}
	if p.Participants[0] != (Participant{ID: "U", Label: "Owner", Icon: "person"}) || p.Participants[2].Label != "A" {
		t.Errorf("participants %+v", p.Participants)
	}
	if len(p.Steps) != 5 {
		t.Fatalf("steps %+v", p.Steps)
	}
	if p.Steps[0] != (Step{From: "U", To: "G", Text: "GET /invoices"}) || !p.Steps[1].Reply || p.Steps[3].Mark != "error" ||
		p.Steps[4] != (Step{From: "A", To: "A", Text: "Note: retries once"}) {
		t.Errorf("steps %+v", p.Steps)
	}
	want := []Group{{Label: "alt expired", First: 2, Last: 2}, {Label: "else fresh", First: 3, Last: 3}}
	if !slices.Equal(p.Groups, want) {
		t.Errorf("groups %+v", p.Groups)
	}
	if !strings.HasPrefix(p.Text, "1. Owner → Gateway: GET /invoices\n2. Gateway → Owner (reply): 401") {
		t.Errorf("text %q", p.Text)
	}
}

func TestMermaidOutsideTheSubsetIsSentAsItsText(t *testing.T) {
	for _, src := range []string{
		"pie title Pets\n \"Dogs\" : 3",
		"flowchart TD\n A-->B\n click A \"https://example.com\"",
		"flowchart TD\n A@{ shape: rect }",
		"sequenceDiagram\n A->>B: hi\n loop forever\n B->>A: hi",
		"sequenceDiagram\n create participant C\n A->>C: hi",
		"flowchart XX\n A-->B",
		"flowchart TD\n subgraph s\n A-->B",
		"flowchart TD\n A ~~~ B",
	} {
		m, err := Make(src, "", testMask)
		if err != nil {
			t.Errorf("%q: %v", src, err)
			continue
		}
		if m.From != MadeText || m.Why == "" || m.Picture.Kind != KindText || m.Picture.Text != strings.TrimSpace(src) {
			t.Errorf("%q: %+v", src, m)
		}
		if _, err := FromMermaid(src); err == nil {
			t.Errorf("%q converts", src)
		}
	}
	// Nine participants: too many for the phone, so text.
	var nine strings.Builder
	nine.WriteString("sequenceDiagram\n")
	for i := 0; i < 9; i++ {
		nine.WriteString("p" + string(rune('0'+i)) + "->>p" + string(rune('1'+i)) + ": x\n")
	}
	if m, err := Make(nine.String(), "", testMask); err != nil || m.From != MadeText {
		t.Errorf("nine participants: %v %v", err, m)
	}
	// Mermaid over 64 KB is refused, not cut.
	if _, err := Make("graph TD\n"+strings.Repeat("A-->B\n", 12_000), "", testMask); err == nil {
		t.Error("over 64 KB taken")
	}
	// A flowchart too large for 4000 points is text, not a cut diagram.
	var wide strings.Builder
	wide.WriteString("graph LR\nA")
	for i := 0; i < 40; i++ {
		wide.WriteString(" --> N" + string(rune('a'+i%26)) + string(rune('a'+i/26)))
	}
	if m, err := Make(wide.String(), "", testMask); err != nil || m.From != MadeText {
		t.Errorf("wide: %v %+v", err, m)
	}
}

func TestStatementsSplitOutsideBrackets(t *testing.T) {
	if got, want := splitStatements("A-->B; B-->C[x;y]"), []string{"A-->B", "B-->C[x;y]"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}
