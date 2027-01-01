package protocol

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inorbithr/ahto/src/internal/jsonmask"
	"github.com/inorbithr/ahto/src/internal/words"
)

// The call log's limits. A session past maxLogSessions drops the one whose last call is
// oldest; a call past maxLogCalls drops the oldest call the log keeps.
const (
	maxLogSessions  = 100
	maxLogCalls     = 1000
	maxLogArguments = 2 << 10
	maxLogResult    = 4 << 10
	maxLogClient    = 80
	// maxLogScan is the largest answer the log masks and keeps a part of; a larger one
	// keeps only its size, since cutting it unmasked could keep a secret.
	maxLogScan = 256 << 10
	// httpSessionGap ends a stateless HTTP session: its next call starts a new one.
	httpSessionGap = 30 * time.Minute
)

// CallLog keeps the MCP tool calls the gateway served, per session, in memory: the
// Debugger's Agent session frame reads it. A stdio or SSE session is the MCP session; the
// calls of a stateless HTTP client (one User-Agent and sign-in session) are one session
// until httpSessionGap passes with no call. Arguments and results are kept cut, with the
// values of secret-looking keys (probe.Secret, jsonmask) masked; identity tools keep neither.
type CallLog struct {
	mu       sync.Mutex
	now      func() time.Time
	sessions map[string]*logSession // by key
	byID     map[string]*logSession
	queue    []*logCall // the kept calls, oldest first; a dropped session's stay until popped
	kept     int        // calls kept by sessions still in the log
}

// LoggedSession is one session of the log.
type LoggedSession struct {
	ID, Transport, Client string
	Start, Last           time.Time
	Calls, Errors         int
}

// LoggedCall is one tool call of a session.
type LoggedCall struct {
	Seq                     int
	Time                    time.Time
	Tool                    string
	Duration                time.Duration
	Error                   string
	Arguments, Result       string
	ArgumentsCut, ResultCut bool
	ResultBytes             int
	// Person and Grant are who made the call and the grant that let it through ("" with
	// identity off, and no grant for a refused call): atlas/rfc/0047, P7.
	Person, Grant string
}

type logSession struct {
	LoggedSession
	key     string
	calls   []*logCall
	dropped bool
}

type logCall struct {
	LoggedCall
	s *logSession
}

// NewCallLog is an empty log.
func NewCallLog() *CallLog {
	return &CallLog{now: time.Now, sessions: map[string]*logSession{}, byID: map[string]*logSession{}}
}

// Sessions are the sessions in the log, newest call first.
func (l *CallLog) Sessions() []LoggedSession {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]LoggedSession, 0, len(l.byID))
	for _, s := range l.byID {
		out = append(out, s.LoggedSession)
	}
	slices.SortFunc(out, func(a, b LoggedSession) int {
		if c := b.Last.Compare(a.Last); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// Session is one session and the calls the log still keeps, oldest first; false for an
// unknown or dropped id.
func (l *CallLog) Session(id string) (LoggedSession, []LoggedCall, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.byID[id]
	if !ok {
		return LoggedSession{}, nil, false
	}
	calls := make([]LoggedCall, len(s.calls))
	for i, c := range s.calls {
		calls[i] = c.LoggedCall
	}
	return s.LoggedSession, calls, true
}

// middleware records every tools/call the server answers.
func (l *CallLog) middleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if method != "tools/call" || !ok || call.Params == nil {
			return next(ctx, method, req)
		}
		start := l.now()
		ctx = WithCallNote(ctx, &CallNote{})
		res, err := next(ctx, method, req)
		l.record(ctx, call, start, l.now().Sub(start), res, err)
		return res, err
	}
}

// record adds one call. The masking and cutting run outside the lock.
func (l *CallLog) record(ctx context.Context, req *mcp.CallToolRequest, start time.Time, took time.Duration, res mcp.Result, err error) {
	transport, key, client := sessionOf(ctx, req)
	c := &logCall{LoggedCall: LoggedCall{Time: start, Tool: req.Params.Name, Duration: took}}
	nothing := keepsNothing(c.Tool)
	if n, _ := ctx.Value(noteKey{}).(*CallNote); n != nil {
		c.Person, c.Grant = n.Person, n.Grant
		nothing = nothing || n.Private
	}
	text := ""
	if err != nil {
		text = err.Error()
		c.Error = words.Cut(text, 300)
	} else if r, ok := res.(*mcp.CallToolResult); ok && r != nil {
		for _, p := range r.Content {
			if t, ok := p.(*mcp.TextContent); ok {
				text += t.Text
			}
		}
		if r.IsError {
			c.Error = words.Cut(errorText(text), 300)
		}
	}
	c.ResultBytes = len(text)
	if nothing && c.Error != "" {
		c.Error = errorCode(text) // the message can quote what the caller sent
	}
	if !nothing {
		c.Arguments, c.ArgumentsCut = keep(req.Params.Arguments, maxLogArguments)
		if err == nil {
			c.Result, c.ResultCut = keep([]byte(text), maxLogResult)
		}
	}
	l.add(transport, key, client, c)
}

func (l *CallLog) add(transport, key, client string, c *logCall) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.sessions[key]
	if s != nil && transport == "http" && c.Time.Sub(s.Last) > httpSessionGap {
		s = nil
	}
	if s == nil {
		for len(l.byID) >= maxLogSessions {
			l.dropOldestSession()
		}
		s = &logSession{LoggedSession: LoggedSession{ID: newLogID(), Transport: transport, Client: client, Start: c.Time, Last: c.Time}, key: key}
		l.sessions[key] = s
		l.byID[s.ID] = s
	}
	if s.Client == "" {
		s.Client = client
	}
	s.Calls++
	if c.Error != "" {
		s.Errors++
	}
	if c.Time.After(s.Last) {
		s.Last = c.Time
	}
	c.Seq, c.s = s.Calls, s
	s.calls = append(s.calls, c)
	l.queue = append(l.queue, c)
	l.kept++
	for l.kept > maxLogCalls && len(l.queue) > 0 {
		old := l.queue[0]
		l.queue = l.queue[1:]
		if old.s.dropped {
			continue
		}
		old.s.calls = old.s.calls[1:]
		l.kept--
	}
	if len(l.queue) > 2*maxLogCalls {
		l.queue = slices.DeleteFunc(l.queue, func(c *logCall) bool { return c.s.dropped })
	}
}

// dropOldestSession removes the session whose last call is oldest. The caller holds mu.
func (l *CallLog) dropOldestSession() {
	var old *logSession
	for _, s := range l.byID {
		if old == nil || s.Last.Before(old.Last) {
			old = s
		}
	}
	old.dropped = true
	l.kept -= len(old.calls)
	delete(l.byID, old.ID)
	if l.sessions[old.key] == old {
		delete(l.sessions, old.key)
	}
}

// sessionOf names the session of a call: stdio has no HTTP header, SSE has the
// transport's session id, and stateless HTTP is grouped by User-Agent and sign-in
// session.
func sessionOf(ctx context.Context, req *mcp.CallToolRequest) (transport, key, client string) {
	var header map[string][]string
	if e := req.GetExtra(); e != nil {
		header = e.Header
	}
	ua := ""
	if v := header["User-Agent"]; len(v) > 0 {
		ua = v[0]
	}
	client = ua
	ss := req.Session
	if ss != nil {
		if p := ss.InitializeParams(); p != nil && p.ClientInfo != nil && p.ClientInfo.Name != "" {
			client = strings.TrimSpace(p.ClientInfo.Name + " " + p.ClientInfo.Version)
		}
	}
	client = words.Cut(strings.Map(printable, client), maxLogClient)
	switch {
	case header == nil:
		return "stdio", fmt.Sprintf("stdio|%p", ss), client
	case ss != nil && ss.ID() != "":
		return "sse", "sse|" + ss.ID(), client
	}
	who := ""
	if c := CallerOf(ctx); c != nil && c.HasSession {
		who = hex.EncodeToString(c.Session[:8])
	}
	return "http", "http|" + ua + "|" + who, client
}

// printable drops control characters from a client name.
func printable(r rune) rune {
	if r < 0x20 || r == 0x7f {
		return -1
	}
	return r
}

// keep is what the log keeps of a JSON argument object or a result: masked, then cut to
// n bytes; cut says it was cut. A text that is not JSON is kept as it is, cut. Over
// maxLogScan nothing is kept.
func keep(raw []byte, n int) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	if len(raw) > maxLogScan {
		return "", true
	}
	s := string(raw)
	if m, err := jsonmask.Mask(raw); err == nil {
		s = string(m)
	}
	out := words.Cut(s, n)
	return out, len(out) < len(s)
}

// errorText is the message of a tool error's JSON ({"code":..,"message":..}), else the
// text.
func errorText(text string) string {
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(text), &e) == nil && e.Message != "" {
		return e.Message
	}
	return text
}

// errorCode is the code of a tool error's JSON, else "error".
func errorCode(text string) string {
	var e struct {
		Code string `json:"code"`
	}
	if json.Unmarshal([]byte(text), &e) == nil && e.Code != "" {
		return words.Cut(e.Code, 60)
	}
	return "error"
}

func newLogID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// secretTools are the tools whose rpc is Secret, from the catalog.
var secretTools = sync.OnceValue(func() map[string]bool {
	out := map[string]bool{}
	for _, rpc := range CatalogRpcs() {
		if Secret(rpc) || strings.HasPrefix(rpc.FullMethod(), phoneLinkService) || rpc.FullMethod() == addCommentMethod || rpc.FullMethod() == putBlobMethod || rpc.FullMethod() == forgetNotesMethod || slices.Contains(lessonMethods, rpc.FullMethod()) || slices.Contains(taskLogMethods, rpc.FullMethod()) {
			out[rpc.Tool] = true
		}
	}
	return out
})

// phoneLinkService is the link between the terminal app and a person's phones. What its calls carry
// is that person's own data, so this log keeps nothing of any of them, a new call included.
const phoneLinkService = "/ahto.p2p.v1.PhoneLinkService/"

// addCommentMethod is the artifact comment write: a comment's text is kept by the artifact,
// never by the call log (RFC 0066, Security). It stays replayable, unlike a Secret rpc.
const addCommentMethod = "/ahto.artifact.v1.ArtifactService/AddComment"

// putBlobMethod is the blob upload, named here as well as marked secret in its proto: the
// call log keeps the head of every call's arguments, and for this one that is file bytes.
const putBlobMethod = "/ahto.artifact.v1.ArtifactService/PutBlob"

// forgetNotesMethod names a role's key, and a key can be what somebody wants forgotten. Its
// answer has numbers only, so the request record may keep that.
const forgetNotesMethod = "/ahto.task.v1.TaskService/ForgetRoleNotes"

// lessonMethods are the calls that carry a role's entries to or from its holder. They are private
// to the role (atlas/rfc/0068), so this log keeps nothing of them and the request record keeps the
// key of such a call without its answer: a repeat is answer_expired and never a second write.
var lessonMethods = []string{
	"/ahto.task.v1.TaskService/NoteRole", "/ahto.task.v1.TaskService/GetRole", "/ahto.task.v1.TaskService/ClaimRole", "/ahto.task.v1.TaskService/TakeOverRole", "/ahto.task.v1.TaskService/ReleaseRole",
}

// taskLogMethods carry parts of the task log, in which the notes of the roles stand. This log
// keeps nothing of them, so a note that is forgotten later is not still here until the restart.
var taskLogMethods = []string{
	"/ahto.task.v1.TaskService/ListHistory", "/ahto.task.v1.TaskService/WatchTasks", "/ahto.task.v1.TaskService/Export", "/ahto.task.v1.TaskService/Import",
}

// keepsNothing reports whether a tool's arguments and result are kept in no form, and of an
// error only its code: a tool whose rpc is Secret (the identity tools, an invite, a one-time
// code, a role's record, the task log) or that is on the phone link.
func keepsNothing(tool string) bool { return secretTools()[tool] }
