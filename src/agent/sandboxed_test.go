package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/inorbithr/ahto/src/sandbox"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

// TestSandboxScrubRunSecrets: the run's tokens are masked as echoed and JSON-escaped (a
// tool output is a JSON string, so a token with a quote or backslash shows escaped), through
// redact.Values; a model credential and the ahto session go the same way.
func TestSandboxScrubRunSecrets(t *testing.T) {
	r := sandboxRun{mcpToken: `tok"en\with/odd-chars`, mcpSess: strings.Repeat("ab", 32), token: "route-token-0123456789", cred: secret{value: "sk-ant-api03-credential-value"}}
	esc, _ := json.Marshal(r.mcpToken)
	for name, in := range map[string]string{
		"plain":   "x " + r.mcpToken + " y",
		"escaped": "x " + string(esc[1:len(esc)-1]) + " y",
		"session": "s=" + r.mcpSess,
		"route":   "t=" + r.token,
		"model":   "k=" + r.cred.value,
	} {
		got := r.scrub(in)
		if strings.Contains(got, "odd-chars") || strings.Contains(got, r.mcpSess) || strings.Contains(got, r.token) || strings.Contains(got, r.cred.value) {
			t.Errorf("%s: not masked: %q", name, got)
		}
	}
	p := &sandboxParser{claudeParser: claudeParser{names: map[string]string{}}, scrub: r.scrub}
	line := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"echo ` + string(esc[1:len(esc)-1]) + `"}]}}`
	p.line([]byte(line))
	if strings.Contains(fmt.Sprint(p.claudeParser), "odd-chars") {
		t.Errorf("a JSON-escaped token reached an event")
	}
}

func TestHostFullStatus(t *testing.T) {
	err := hostFullStatus(&sandbox.FullError{Msg: "full: parent_memory_mib"})
	st, _ := status.FromError(err)
	if st.Code() != codes.ResourceExhausted {
		t.Fatalf("code %v", st.Code())
	}
	for _, d := range st.Details() {
		if i, ok := d.(*errdetails.ErrorInfo); ok && i.Reason == "SANDBOX_HOST_FULL" {
			return
		}
	}
	t.Fatal("no ErrorInfo with reason SANDBOX_HOST_FULL")
}
