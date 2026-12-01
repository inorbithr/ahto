package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestSandboxCommandClip: a long shell command is cut at a rune boundary, so the patch
// never carries invalid UTF-8 (a protobuf string must be valid UTF-8).
func TestSandboxCommandClip(t *testing.T) {
	cmd := strings.Repeat("a", maxCommand-1) + "é" + strings.Repeat("b", 10)
	in, _ := json.Marshal(map[string]string{"command": cmd})
	line := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":` + string(in) + `}]}}`
	p := &sandboxParser{claudeParser: claudeParser{names: map[string]string{}}, scrub: func(s string) string { return s }}
	p.line([]byte(line))
	if len(p.commands) != 1 {
		t.Fatalf("commands = %d", len(p.commands))
	}
	got := p.commands[0]
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "...") || len(got) > maxCommand+len("...") {
		t.Errorf("clipped command is %d bytes, valid UTF-8 %v, tail %q", len(got), utf8.ValidString(got), got[len(got)-6:])
	}
}
