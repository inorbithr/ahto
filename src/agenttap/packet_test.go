package agenttap

import (
	"github.com/inorbithr/ahto/src/internal/racetest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestKindAndDir(t *testing.T) {
	for k, want := range map[Kind]string{KindModelRequest: "model_request", KindSkillLoad: "skill_load", KindHook: "hook", KindMCPConnect: "mcp_connect", 0: "", 99: "unknown"} {
		if got := k.String(); got != want {
			t.Errorf("Kind(%d) = %q, want %q", k, got, want)
		}
		if k != 0 && k != 99 && ParseKind(want) != k {
			t.Errorf("ParseKind(%q) = %d, want %d", want, ParseKind(want), k)
		}
	}
	if ParseKind("") != 0 || ParseKind("unknown") != 0 || ParseKind("Hook") != 0 {
		t.Error("ParseKind of a name that is no kind")
	}
	if DirOut.String() != "out" || DirIn.String() != "in" || Dir(0).String() != "unknown" {
		t.Error("Dir names")
	}
}

// TestAddHeader: a header is shown, its value masked when the name looks secret, with
// the auth scheme kept; long values are cut and there are at most maxHeaders.
func TestAddHeader(t *testing.T) {
	for _, tc := range []struct{ name, value, want string }{
		{"Content-Type", "application/json", "application/json"},
		{"User-Agent", "claude-cli/2.0 (external)", "claude-cli/2.0 (external)"},
		{"Authorization", "Bearer sk-live-abc", "Bearer [masked]"},
		{"Authorization", "Basic dXNlcjpwdw==", "Basic [masked]"},
		{"Authorization", "sk-no-scheme", "[masked]"},
		{"Authorization", "Bearer", "[masked]"},
		{"X-Api-Key", "sk-ant-x", "[masked]"},
		{"Cookie", "a=b; c=d", "[masked]"},
		{"X-Claude-Code-Session-Id", "abc", "[masked]"},
		{"Anthropic-Version", "2023-06-01", "2023-06-01"},
		{"X-Note", strings.Repeat("v", 2*maxField), strings.Repeat("v", maxField)},
	} {
		var p Packet
		p.AddHeader(tc.name, tc.value)
		if got := string(p.Headers[0].Value); got != tc.want || string(p.Headers[0].Name) != tc.name {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	var p Packet
	for i := range maxHeaders + 5 {
		p.AddHeader("X-"+strconv.Itoa(i), "v")
	}
	if len(p.Headers) != maxHeaders {
		t.Errorf("%d headers kept, want %d", len(p.Headers), maxHeaders)
	}
}

func TestScheme(t *testing.T) {
	for in, want := range map[string]string{
		"Bearer x": "Bearer", "AWS4-HMAC-SHA256 Credential=x": "AWS4-HMAC-SHA256", "Digest-MD5 x": "Digest-MD5",
		" x": "", "-a x": "", "4a x": "", "Bearer": "", "sk-ant-key": "", "a=b; c x": "",
		"abcdefghijklmnopqrstuvwx x": "abcdefghijklmnopqrstuvwx", "abcdefghijklmnopqrstuvwxy x": "",
	} {
		if got := scheme(in); got != want {
			t.Errorf("scheme(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestSetBody: a kept body has its secret-looking JSON keys and its secrets masked, and
// is cut to MaxBody.
func TestSetBody(t *testing.T) {
	var p Packet
	p.SetBody([]byte(`{"model":"m","api_key":"k-123","messages":[{"content":"clone https://u:pw@x/r"}]}`))
	got := string(p.Body)
	if strings.Contains(got, "k-123") || strings.Contains(got, "pw@") || !strings.Contains(got, `"model":"m"`) || p.BodyCut {
		t.Errorf("body %q cut %v", got, p.BodyCut)
	}
	p.SetBody([]byte("not json, token=x " + strings.Repeat("a", 3*MaxBody)))
	if len(p.Body) > MaxBody || !p.BodyCut {
		t.Errorf("long body: %d bytes, cut %v", len(p.Body), p.BodyCut)
	}
	p.SetBody([]byte("short"))
	if string(p.Body) != "short" || p.BodyCut {
		t.Errorf("short body %q cut %v", p.Body, p.BodyCut)
	}
}

// sample fills p as the tap fills a response packet.
func sample(p *Packet, i int) {
	p.Reset()
	p.Time, p.Kind, p.Dir = time.Unix(int64(i), 0), KindModelResponse, DirIn
	SetField(&p.Agent, "claude")
	SetField(&p.Provider, "claude")
	SetField(&p.Session, "session-1")
	SetField(&p.Model, "model-x")
	SetField(&p.CallID, "toolu_1")
	p.Turn, p.Status, p.InputTokens, p.OutputTokens = uint64(i), 200, 1200, 340
	p.Latency, p.TTFT, p.Bytes = time.Duration(i)*time.Millisecond, time.Millisecond, 4096
	p.AddHeader("Content-Type", "text/event-stream")
	p.AddHeader("Authorization", "Bearer sk-live")
}

func TestResetKeepsBuffers(t *testing.T) {
	var p Packet
	sample(&p, 1)
	c := cap(p.Agent)
	p.Reset()
	if len(p.Agent) != 0 || cap(p.Agent) != c || len(p.Headers) != 0 || p.Status != 0 || p.Kind != 0 {
		t.Errorf("reset left %+v", p)
	}
}

func TestPacketZeroAlloc(t *testing.T) {
	if racetest.Enabled {
		t.Skip("the race detector allocates")
	}
	var p Packet
	sample(&p, 1)
	if n := testing.AllocsPerRun(100, func() { sample(&p, 2) }); n != 0 {
		t.Errorf("filling a used packet allocates %v times", n)
	}
}

func BenchmarkAddHeader(b *testing.B) {
	var p Packet
	b.ReportAllocs()
	for b.Loop() {
		p.Headers = p.Headers[:0]
		p.AddHeader("Content-Type", "application/json")
		p.AddHeader("Authorization", "Bearer sk-live-abc")
		p.AddHeader("X-Api-Key", "sk-ant-x")
		p.AddHeader("User-Agent", "claude-cli/2.0 (external, cli)")
	}
}

// TestMillis: a count of milliseconds is held to 0 up to the longest duration.
func TestMillis(t *testing.T) {
	most := time.Duration(1<<63 - 1).Truncate(time.Millisecond)
	for _, c := range []struct {
		ms   int64
		want time.Duration
	}{{0, 0}, {40, 40 * time.Millisecond}, {-1, 0}, {-1 << 63, 0}, {1 << 62, most}, {1<<63 - 1, most}} {
		if got := Millis(c.ms); got != c.want {
			t.Errorf("Millis(%d) = %v, want %v", c.ms, got, c.want)
		}
	}
}
