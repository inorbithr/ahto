package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

func TestKeep(t *testing.T) {
	if s, c := keep([]byte(`{"secret":"x","q":"y"}`), 100); s != `{"secret":"[masked]","q":"y"}` || c {
		t.Errorf("masked: %s %v", s, c)
	}
	if s, c := keep([]byte("not json"), 100); s != "not json" || c {
		t.Errorf("text: %s %v", s, c)
	}
	if s, c := keep([]byte("ééé"), 3); s != "é" || !c {
		t.Errorf("rune cut: %q %v", s, c)
	}
	if s, c := keep(make([]byte, maxLogScan+1), 100); s != "" || !c {
		t.Errorf("too big: %q %v", s, c)
	}
}

// request is a tools/call as the HTTP transport hands it to the server.
func request(tool, args, ua string) *mcp.CallToolRequest {
	r := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: tool, Arguments: json.RawMessage(args)}}
	if ua != "-" {
		r.Extra = &mcp.RequestExtra{Header: http.Header{"User-Agent": {ua}}}
	}
	return r
}

func textResult(s string, isErr bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}, IsError: isErr}
}

func TestCallLogRecord(t *testing.T) {
	l := NewCallLog()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	ctx := t.Context()
	l.record(ctx, request("source_search", `{"q":"x","token":"t0p"}`, "agent/1"), now, 3*time.Millisecond, textResult(`{"hits":[],"password":"p"}`, false), nil)
	l.record(ctx, request("source_get_file", `{}`, "agent/1"), now.Add(time.Minute), time.Millisecond, textResult(`{"code":"not_found","message":"no such file"}`, true), nil)
	l.record(ctx, request("identity_verify_sign_in", `{"code":"123456"}`, "agent/1"), now.Add(2*time.Minute), time.Millisecond, textResult(`{"session":"s"}`, false), nil)
	l.record(ctx, request("base_ping", `{}`, "other/2"), now.Add(3*time.Minute), time.Millisecond, nil, errors.New("unknown tool"))
	// A gap past httpSessionGap starts a new session for the same client.
	l.record(ctx, request("base_ping", `{}`, "agent/1"), now.Add(34*time.Minute), time.Millisecond, textResult(`{}`, false), nil)
	l.record(ctx, request("base_ping", `{}`, "-"), now.Add(35*time.Minute), time.Millisecond, textResult(`{}`, false), nil)

	list := l.Sessions()
	if len(list) != 4 {
		t.Fatalf("sessions: %+v", list)
	}
	if list[0].Transport != "stdio" || list[1].Client != "agent/1" || list[1].Calls != 1 || list[2].Client != "other/2" || list[2].Errors != 1 {
		t.Fatalf("order or counts: %+v", list)
	}
	first := list[3]
	if first.Calls != 3 || first.Errors != 1 || !first.Start.Equal(now) || !first.Last.Equal(now.Add(2*time.Minute)) {
		t.Fatalf("first session: %+v", first)
	}
	_, calls, ok := l.Session(first.ID)
	if !ok || len(calls) != 3 {
		t.Fatalf("calls: %+v %v", calls, ok)
	}
	if c := calls[0]; c.Seq != 1 || c.Arguments != `{"q":"x","token":"[masked]"}` || c.Result != `{"hits":[],"password":"[masked]"}` || c.Duration != 3*time.Millisecond || c.ResultBytes != len(`{"hits":[],"password":"p"}`) {
		t.Errorf("call 1: %+v", c)
	}
	if c := calls[1]; c.Error != "no such file" || c.Result == "" {
		t.Errorf("call 2: %+v", c)
	}
	if c := calls[2]; c.Arguments != "" || c.Result != "" || c.ResultBytes == 0 {
		t.Errorf("identity call kept its text: %+v", c)
	}
	_, other, _ := l.Session(list[2].ID)
	if other[0].Error != "unknown tool" || other[0].Result != "" {
		t.Errorf("protocol error: %+v", other[0])
	}
	if _, _, ok := l.Session("nope"); ok {
		t.Error("unknown id found")
	}
}

func TestCallLogCaps(t *testing.T) {
	l := NewCallLog()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	ctx := t.Context()
	// One busy session past the call cap keeps its newest calls.
	for i := range maxLogCalls + 10 {
		l.record(ctx, request("base_ping", `{}`, "busy"), now.Add(time.Duration(i)*time.Millisecond), 0, textResult(`{}`, false), nil)
	}
	s := l.Sessions()[0]
	_, calls, _ := l.Session(s.ID)
	if s.Calls != maxLogCalls+10 || len(calls) != maxLogCalls || calls[0].Seq != 11 {
		t.Fatalf("call cap: %d calls counted, %d kept, first %d", s.Calls, len(calls), calls[0].Seq)
	}
	// Sessions past the cap drop the one whose last call is oldest, the busy one first.
	for i := range maxLogSessions {
		l.record(ctx, request("base_ping", `{}`, fmt.Sprint("c", i)), now.Add(time.Hour+time.Duration(i)*time.Second), 0, textResult(`{}`, false), nil)
	}
	list := l.Sessions()
	if len(list) != maxLogSessions || list[len(list)-1].Client != "c0" {
		t.Fatalf("session cap: %d sessions, oldest %+v", len(list), list[len(list)-1])
	}
	if _, _, ok := l.Session(s.ID); ok {
		t.Fatal("the oldest session is still there")
	}
	if l.kept != maxLogSessions || len(l.queue) > 2*maxLogCalls {
		t.Fatalf("kept %d, queue %d", l.kept, len(l.queue))
	}
	// The dropped session's calls no longer count against the cap.
	for i := range maxLogCalls - maxLogSessions {
		l.record(ctx, request("base_ping", `{}`, "c0"), now.Add(2*time.Hour+time.Duration(i)*time.Millisecond), 0, textResult(`{}`, false), nil)
	}
	for _, ss := range l.Sessions() {
		if _, calls, _ := l.Session(ss.ID); len(calls) != 1 && ss.Client != "c0" {
			t.Fatalf("session %s lost a call: %d", ss.Client, len(calls))
		}
	}
}

// TestCallLogGateway calls tools over the gateway's streamable HTTP and reads them back.
func TestCallLogGateway(t *testing.T) {
	l := NewCallLog()
	var s Settings
	s.SetDefaults()
	_, url := serveWith(t, s, Options{Calls: l})
	session := connect(t, url)
	if _, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_ping", Arguments: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "no_such_tool", Arguments: map[string]any{}}); err == nil {
		t.Fatal("unknown tool answered")
	}
	list := l.Sessions()
	if len(list) != 1 || list[0].Transport != "http" || list[0].Calls != 2 || list[0].Errors != 1 || list[0].Client == "" {
		t.Fatalf("sessions: %+v", list)
	}
	_, calls, _ := l.Session(list[0].ID)
	if calls[0].Tool != "base_ping" || calls[0].Error != "" || !strings.HasPrefix(calls[0].Result, "{") || calls[1].Tool != "no_such_tool" || calls[1].Error == "" {
		t.Fatalf("calls: %+v", calls)
	}
}

// The p2p tools that carry an invite, a fingerprint or a one-time code keep neither their
// arguments nor their result in the call log (issue #281).
func TestCallLogKeepsNoInvite(t *testing.T) {
	l := NewCallLog()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	ctx := t.Context()
	l.record(ctx, request("p2p_create_invite", `{"network":"acme"}`, "agent/1"), now, time.Millisecond, textResult(`{"invite":"abc","code":"xyz"}`, false), nil)
	l.record(ctx, request("p2p_join_network", `{"invite":"abc","code":"xyz"}`, "agent/1"), now, time.Millisecond, textResult(`{"peer_id":"p"}`, false), nil)
	l.record(ctx, request("p2p_admit_member", `{"network":"acme","peer_id":"p","grant_key":"k"}`, "agent/1"), now, time.Millisecond, textResult(`{"grant":"g"}`, false), nil)
	l.record(ctx, request("p2p_finish_join", `{"grant":"g"}`, "agent/1"), now, time.Millisecond, textResult(`{"network":"acme"}`, false), nil)
	l.record(ctx, request("p2p_list_networks", `{}`, "agent/1"), now, time.Millisecond, textResult(`{"networks":[]}`, false), nil)
	_, calls, _ := l.Session(l.Sessions()[0].ID)
	if len(calls) != 5 {
		t.Fatalf("calls: %+v", calls)
	}
	for _, c := range calls[:4] {
		if c.Arguments != "" || c.Result != "" {
			t.Errorf("%s kept its text: %+v", c.Tool, c)
		}
	}
	if calls[4].Result == "" {
		t.Errorf("a read lost its result: %+v", calls[2])
	}
}

// The call log keeps who made a call and the grant it relied on, for a call that was allowed
// and for one that was refused (atlas/rfc/0047, P7): what Identity.Authorize notes.
func TestCallLogNotesPersonAndGrant(t *testing.T) {
	l := NewCallLog()
	var s Settings
	s.SetDefaults()
	_, url := serveWith(t, s, Options{Calls: l, Identity: Identity{Authorize: func(c *Caller, rpc *transcode.Rpc, _ proto.Message) (string, error) {
		if rpc.Tool == "base_ping" {
			c.Note("p1", "read")
			return "p1", nil
		}
		c.Note("p1", "")
		return "", status.Error(codes.PermissionDenied, "needs network.admin; you hold read")
	}}})
	session := connect(t, url)
	_, _ = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_ping", Arguments: map[string]any{}})
	_, _ = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_get_info", Arguments: map[string]any{}})
	list := l.Sessions()
	if len(list) != 1 {
		t.Fatalf("sessions: %+v", list)
	}
	_, calls, _ := l.Session(list[0].ID)
	if len(calls) != 2 || calls[0].Person != "p1" || calls[0].Grant != "read" || calls[1].Person != "p1" || calls[1].Grant != "" || calls[1].Error == "" {
		t.Fatalf("calls: %+v", calls)
	}
}

// A blob's bytes and a comment's text are never in the call log: the artifact blob tools and
// the comment write keep neither arguments nor result (RFC 0066, Security), and the version
// write beside them still does.
func TestCallLogKeepsNoBlobOrComment(t *testing.T) {
	l := NewCallLog()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	ctx := t.Context()
	l.record(ctx, request("artifact_put_blob", `{"project":"p","data":"BLOBHEAD`+strings.Repeat("A", 4096)+`"}`, "agent/1"), now, time.Millisecond, textResult(`{"received":5}`, false), nil)
	l.record(ctx, request("artifact_get_blob", `{"sha256":"ab"}`, "agent/1"), now, time.Millisecond, textResult(`{"data":"aGVsbG8="}`, false), nil)
	l.record(ctx, request("artifact_add_comment", `{"id":"a","text":"private words"}`, "agent/1"), now, time.Millisecond, textResult(`{"op":{}}`, false), nil)
	l.record(ctx, request("artifact_retitle_artifact", `{"id":"a","title":"t"}`, "agent/1"), now, time.Millisecond, textResult(`{"op":{}}`, false), nil)
	_, calls, _ := l.Session(l.Sessions()[0].ID)
	if len(calls) != 4 {
		t.Fatalf("calls: %+v", calls)
	}
	for _, c := range calls[:3] {
		if c.Arguments != "" || c.Result != "" || strings.Contains(c.Arguments+c.Result, "BLOBHEAD") {
			t.Errorf("%s kept its text: %+v", c.Tool, c)
		}
	}
	if !keepsNothing("artifact_put_blob") || !keepsNothing("artifact_get_blob") || !keepsNothing("artifact_add_comment") || !keepsNothing("task_forget_role_notes") {
		t.Error("a blob or comment tool is not in the keep-nothing set")
	}
	if calls[3].Arguments == "" {
		t.Errorf("a retitle lost its arguments: %+v", calls[3])
	}
}

// The call log keeps nothing of any call of the phone link: a call added later is covered too.
func TestCallLogKeepsNothingOfThePhoneLink(t *testing.T) {
	n := 0
	for _, rpc := range CatalogRpcs() {
		if !strings.HasPrefix(rpc.FullMethod(), "/ahto.p2p.v1.PhoneLinkService/") {
			continue
		}
		n++
		if !keepsNothing(rpc.Tool) {
			t.Errorf("%s: the call log keeps its arguments", rpc.Tool)
		}
	}
	if n < 13 {
		t.Errorf("%d calls of the phone link in the catalog, want all 13", n)
	}
}
