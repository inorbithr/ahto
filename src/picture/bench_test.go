package picture

import (
	"strings"
	"testing"
)

// The hot path: Check runs on every visual section the phone gateway forwards.

func benchCheck(b *testing.B, in string) {
	data := []byte(in)
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		if err := Check(data); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCheckSequence(b *testing.B) { benchCheck(b, seqJSON) }
func BenchmarkCheckDiagram(b *testing.B)  { benchCheck(b, diagJSON) }
func BenchmarkCheckTable(b *testing.B)    { benchCheck(b, tableJSON) }

// A large diagram: 100 nodes and 150 edges.
func BenchmarkCheckLargeDiagram(b *testing.B) {
	var s strings.Builder
	s.WriteString(`{"kind":"diagram","nodes":[`)
	for i := 0; i < 100; i++ {
		if i > 0 {
			s.WriteByte(',')
		}
		s.WriteString(`{"id":"n` + itoa(i) + `","name":"Service ` + itoa(i) + `","x":` + itoa(i*10) + `,"y":` + itoa(i*5) + `,"w":120,"h":46,"state":"ok"}`)
	}
	s.WriteString(`],"edges":[`)
	for i := 0; i < 150; i++ {
		if i > 0 {
			s.WriteByte(',')
		}
		s.WriteString(`{"from":"n` + itoa(i%100) + `","to":"n` + itoa((i*7+1)%100) + `","label":"calls"}`)
	}
	s.WriteString(`]}`)
	benchCheck(b, s.String())
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var d []byte
	for ; i > 0; i /= 10 {
		d = append([]byte{byte('0' + i%10)}, d...)
	}
	return string(d)
}

// CheckDetail on a detail that holds no picture (the common one, most with a backslash)
// and on one that holds a picture.
func BenchmarkCheckDetailNoPicture(b *testing.B) {
	d := []byte(`{"answers":[{"code":"allow_once","label":"Allow once"}],"id":"i","kind":"permission_prompt","sections":[{"body":"run \"ls -la\" in /tmp","title":"Command","kind":"call"}]}`)
	b.ReportAllocs()
	for b.Loop() {
		if err := CheckDetail(d); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCheckDetailWithPicture(b *testing.B) {
	body, _ := jsonString(seqJSON)
	d := []byte(`{"id":"i","kind":"agent_ask","sections":[{"body":"words","title":"Why"},{"body":` + body + `,"kind":"visual","title":"Flow"}]}`)
	b.ReportAllocs()
	for b.Loop() {
		if err := CheckDetail(d); err != nil {
			b.Fatal(err)
		}
	}
}

func jsonString(s string) (string, error) {
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range []byte(s) {
		switch c {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case '\n', '\t':
			b.WriteByte(' ')
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String(), nil
}

const benchFlow = "flowchart LR\n  app[Phone app] -->|token| gw{{Gateway}}\n  gw -.-> auth([Auth])\n  gw --> db[(Users)] & cache\n  subgraph core [Core services]\n    auth\n    db\n  end\n  db -- fails --x gw\n"
const benchSeq = "sequenceDiagram\n  actor U as Owner\n  participant G as Gateway\n  U->>+G: GET /invoices\n  alt expired\n    G-->>U: 401\n  else fresh\n    G-->>U: 200\n  end\n  G-xA: refresh fails\n  Note over A: retries once\n"

func BenchmarkFromMermaidFlowchart(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, err := FromMermaid(benchFlow); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFromMermaidSequence(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, err := FromMermaid(benchSeq); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMakeFlowchart(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Make(benchFlow, "", testMask); err != nil {
			b.Fatal(err)
		}
	}
}
