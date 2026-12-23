package debug

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/debug/rewrite"
	"github.com/inorbithr/ahto/src/internal/loopback"
)

// maxBody is the most an OTLP request may carry, uncompressed.
const maxBody = 8 << 20

// otlpIntake is the guard of the receiver's routes: the Host is checked for the loopback
// receiver, not the remote intake (read). An Origin header is not refused: the receiver
// never has. Only the head is guarded (Guard): a body over the limit is refused after the
// Content-Type, whatever length it declared.
var otlpIntake = loopback.Intake{Local: true, Limit: maxBody,
	Say: loopback.Say{Host: "the OTLP receiver takes loopback hosts only"}}

// otlp takes OTLP/HTTP (the OpenTelemetry Protocol 1.x over HTTP): POST /v1/traces and
// /v1/logs, binary protobuf (application/x-protobuf) or JSON (application/json), plain
// or gzip. Metrics are not kept: POST /v1/metrics answers 404.
type otlp struct {
	st *Store
	// remote is the authenticated ingest (ingest.go): the Host check is the token's job.
	remote bool
}

// Handler is the OTLP/HTTP receiver over the store.
func (st *Store) Handler() http.Handler {
	o := otlp{st: st}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/traces", o.traces)
	mux.HandleFunc("POST /v1/logs", o.logs)
	mux.HandleFunc("GET /v1/probes", o.probes)
	mux.HandleFunc("POST /v1/sites", o.sites)
	return mux
}

// Listen opens the OTLP/HTTP listener on addr, which must be a loopback address, and
// serves it until ctx ends. It answers the address it listens on.
func (st *Store) Listen(ctx context.Context, addr string) (string, error) {
	return loopback.Serve(ctx, "otlp-listen", addr, st.Handler(), time.Minute)
}

// read checks a request and answers its body, uncompressed, and whether it is JSON.
// Only a loopback Host is taken, so a web page cannot reach the receiver by a DNS name
// that points at this machine.
func (o otlp) read(w http.ResponseWriter, r *http.Request) ([]byte, bool, bool) {
	in := otlpIntake
	in.Local = !o.remote
	if !in.Guard(w, r) {
		return nil, false, false
	}
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var isJSON bool
	switch ct {
	case "application/x-protobuf", "application/protobuf":
	case "application/json":
		isJSON = true
	default:
		http.Error(w, "Content-Type must be application/x-protobuf or application/json", http.StatusUnsupportedMediaType)
		return nil, false, false
	}
	body := io.LimitReader(r.Body, maxBody+1)
	switch r.Header.Get("Content-Encoding") {
	case "", "identity":
	case "gzip":
		zr, err := gzip.NewReader(body)
		if err != nil {
			http.Error(w, "gzip: "+err.Error(), http.StatusBadRequest)
			return nil, false, false
		}
		defer func() { _ = zr.Close() }()
		body = zr
	default:
		http.Error(w, "Content-Encoding must be gzip or none", http.StatusUnsupportedMediaType)
		return nil, false, false
	}
	b, err := in.Append(nil, body)
	if err != nil {
		http.Error(w, fmt.Sprintf("the body is not readable or over %d bytes: %v", maxBody, err), http.StatusRequestEntityTooLarge)
		return nil, false, false
	}
	return b, isJSON, true
}

// unmarshal reads an OTLP message. OTLP JSON writes trace and span ids as hex, where
// protojson wants base64, so they are turned first; unknown fields are skipped, as OTLP
// asks of a receiver.
func unmarshal(b []byte, isJSON bool, m proto.Message) error {
	if !isJSON {
		return proto.Unmarshal(b, m)
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return err
	}
	ids(v)
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(b, m)
}

// ids turns every hex trace and span id in an OTLP JSON value into base64.
func ids(v any) {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			switch k {
			case "traceId", "spanId", "parentSpanId", "trace_id", "span_id", "parent_span_id":
				if s, ok := x.(string); ok {
					if b, err := hex.DecodeString(s); err == nil {
						v[k] = base64.StdEncoding.EncodeToString(b)
					}
				}
			default:
				ids(x)
			}
		}
	case []any:
		for _, x := range v {
			ids(x)
		}
	}
}

// reply answers an export with an empty Export*ServiceResponse (all taken, no
// partial_success) in the request's encoding: no bytes in protobuf, {} in JSON.
func reply(w http.ResponseWriter, isJSON bool) {
	if isJSON {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
		return
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
}

func (o otlp) traces(w http.ResponseWriter, r *http.Request) {
	b, isJSON, ok := o.read(w, r)
	if !ok {
		return
	}
	// TracesData has the fields of ExportTraceServiceRequest, on the wire and in JSON,
	// without the collector package's gRPC gateway dependencies.
	var req tracepb.TracesData
	if err := unmarshal(b, isJSON, &req); err != nil {
		http.Error(w, "not an OTLP trace export: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := o.st.addTraces(r.Context(), req.GetResourceSpans(), !o.remote); err != nil {
		http.Error(w, "the debug store did not take it: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	reply(w, isJSON)
}

func (o otlp) logs(w http.ResponseWriter, r *http.Request) {
	b, isJSON, ok := o.read(w, r)
	if !ok {
		return
	}
	var req logspb.LogsData // the fields of ExportLogsServiceRequest
	if err := unmarshal(b, isJSON, &req); err != nil {
		http.Error(w, "not an OTLP logs export: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := o.st.addLogRecords(r.Context(), req.GetResourceLogs(), !o.remote); err != nil {
		http.Error(w, "the debug store did not take it: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	reply(w, isJSON)
}

// attrs are a list of OTLP attributes by key, their values as text.
type attrs map[string]string

func attrMap(kvs []*commonpb.KeyValue) attrs {
	m := make(attrs, len(kvs))
	for _, kv := range kvs {
		m[kv.GetKey()] = text(kv.GetValue())
	}
	return m
}

func attrList(kvs []*commonpb.KeyValue) []kv {
	out := make([]kv, 0, len(kvs))
	for _, a := range kvs {
		out = append(out, kv{a.GetKey(), text(a.GetValue())})
	}
	return out
}

// first is the value of the first key that is set.
func (a attrs) first(keys ...string) string {
	for _, k := range keys {
		if v := a[k]; v != "" {
			return v
		}
	}
	return ""
}

// text is an OTLP value as text: a string as it is, an array or a map as JSON.
func text(v *commonpb.AnyValue) string {
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		return x.StringValue
	case *commonpb.AnyValue_BoolValue:
		return strconv.FormatBool(x.BoolValue)
	case *commonpb.AnyValue_IntValue:
		return strconv.FormatInt(x.IntValue, 10)
	case *commonpb.AnyValue_DoubleValue:
		return strconv.FormatFloat(x.DoubleValue, 'g', -1, 64)
	case *commonpb.AnyValue_BytesValue:
		return base64.StdEncoding.EncodeToString(x.BytesValue)
	case *commonpb.AnyValue_ArrayValue, *commonpb.AnyValue_KvlistValue:
		return string(jsonValue(v))
	}
	return ""
}

// jsonValue is an OTLP value as JSON, each part with its own type: a struct a probe
// captured shows {"Cents":1200}, not {"Cents":"1200"}.
func jsonValue(v *commonpb.AnyValue) json.RawMessage {
	var out any
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_ArrayValue:
		l := make([]json.RawMessage, 0, len(x.ArrayValue.GetValues()))
		for _, e := range x.ArrayValue.GetValues() {
			l = append(l, jsonValue(e))
		}
		out = l
	case *commonpb.AnyValue_KvlistValue:
		m := map[string]json.RawMessage{}
		for _, e := range x.KvlistValue.GetValues() {
			m[e.GetKey()] = jsonValue(e.GetValue())
		}
		out = m
	case *commonpb.AnyValue_BoolValue:
		out = x.BoolValue
	case *commonpb.AnyValue_IntValue:
		out = x.IntValue // every digit: JSON numbers have no size limit
	case *commonpb.AnyValue_DoubleValue:
		if math.IsInf(x.DoubleValue, 0) || math.IsNaN(x.DoubleValue) {
			out = text(v) // JSON has no NaN or infinity
		} else {
			out = x.DoubleValue
		}
	default:
		out = text(v)
	}
	b, _ := json.Marshal(out)
	return b
}

// resourceBuild is the build a resource names: service.name ("unknown_service" when it
// is not set, as OpenTelemetry says), service.version, and the revision Go stamps.
func resourceBuild(r *resourcepb.Resource) build {
	a := attrMap(r.GetAttributes())
	b := build{Service: a.first("service.name")}
	if b.Service == "" {
		b.Service = "unknown_service"
	}
	rev := a.first("vcs.ref.head.revision", "vcs.repository.ref.revision", "vcs.revision")
	b.Version = a.first("service.version")
	if b.Version == "" {
		b.Version = rev
	}
	b.Modified = a["vcs.modified"] == "true" || strings.HasSuffix(b.Version, "+dirty")
	b.Revisions, b.Commit = revisions(b.Version, rev), commitOf(b.Version, rev)
	return b
}

// code reads where a span or a record says it is in the code, by the current semantic
// conventions (code.file.path, code.line.number, code.function.name) or the older ones
// (code.filepath, code.lineno, code.namespace and code.function).
func code(a attrs) (file string, line int32, function string) {
	file = a.first("code.file.path", "code.filepath")
	if n, err := strconv.ParseInt(a.first("code.line.number", "code.lineno"), 10, 32); err == nil {
		line = int32(n)
	}
	function = a.first("code.function.name")
	if function == "" {
		function = a["code.function"]
		if ns := a["code.namespace"]; ns != "" && function != "" && !strings.HasPrefix(function, ns) {
			function = ns + "." + function
		}
	}
	return file, line, function
}

func us(nanos uint64) int64 {
	if nanos > math.MaxInt64 {
		return math.MaxInt64 / 1000
	}
	return int64(nanos / 1000)
}

var kinds = map[tracepb.Span_SpanKind]string{
	tracepb.Span_SPAN_KIND_INTERNAL: "internal",
	tracepb.Span_SPAN_KIND_SERVER:   "server",
	tracepb.Span_SPAN_KIND_CLIENT:   "client",
	tracepb.Span_SPAN_KIND_PRODUCER: "producer",
	tracepb.Span_SPAN_KIND_CONSUMER: "consumer",
}

// addTraces keeps the spans of an export, and each exception event that carries a Go
// stack as a crash. With divert (the loopback receiver, not the remote intake) and the
// agent tap on, Codex's tool result events go to the tap as packets instead of onto their
// span, which is kept (agentevents.go).
func (st *Store) addTraces(ctx context.Context, rss []*tracepb.ResourceSpans, divert bool) error {
	ring := st.tap.Load()
	for _, rs := range rss {
		b := resourceBuild(rs.GetResource())
		codex := divert && ring != nil && strings.HasPrefix(b.Service, codexService)
		var rows []spanRow
		type exc struct {
			traceID, raw string
			c            crash
		}
		var crashes []exc
		for _, ss := range rs.GetScopeSpans() {
			for _, s := range ss.GetSpans() {
				a := attrMap(s.GetAttributes())
				row := spanRow{
					TraceID: hex.EncodeToString(s.GetTraceId()), SpanID: hex.EncodeToString(s.GetSpanId()),
					Parent: hex.EncodeToString(s.GetParentSpanId()), Service: b.Service, Version: b.Version,
					Name: s.GetName(), Kind: kinds[s.GetKind()], StartUS: us(s.GetStartTimeUnixNano()), EndUS: us(s.GetEndTimeUnixNano()),
					Error:         s.GetStatus().GetCode() == tracepb.Status_STATUS_CODE_ERROR,
					StatusMessage: s.GetStatus().GetMessage(), Attributes: attrList(s.GetAttributes()),
				}
				row.CodeFile, row.CodeLine, row.CodeFunction = code(a)
				if row.EndUS < row.StartUS {
					row.EndUS = row.StartUS
				}
				row.ErrorText = row.StatusMessage
				for _, e := range s.GetEvents() {
					if codex && codexToolResult(e.GetName(), e.GetAttributes()) {
						st.pushCodex(ring, e.GetAttributes(), e.GetTimeUnixNano())
						continue
					}
					ea := attrMap(e.GetAttributes())
					row.Events = append(row.Events, event{Name: e.GetName(), TimeUS: us(e.GetTimeUnixNano()), Attributes: attrList(e.GetAttributes())})
					if e.GetName() != "exception" {
						continue
					}
					if row.ErrorText == "" {
						row.ErrorText = ea.first("exception.message", "exception.type")
					}
					if c, raw, ok := exceptionCrash(ea); ok {
						crashes = append(crashes, exc{row.TraceID, raw, c})
					}
				}
				rows = append(rows, row)
			}
		}
		if err := st.addSpans(ctx, b, rows); err != nil {
			return err
		}
		for _, e := range crashes {
			if _, err := st.addCrash(ctx, b, "otel", e.traceID, e.raw, e.c); err != nil {
				return err
			}
		}
	}
	return nil
}

// exceptionCrash reads an exception (of a span event or a log record) whose
// exception.stacktrace is a Go stack.
func exceptionCrash(a attrs) (crash, string, bool) {
	raw := a["exception.stacktrace"]
	if raw == "" {
		return crash{}, "", false
	}
	c := parseCrash(raw)
	if len(c.Goroutines) == 0 {
		return crash{}, "", false
	}
	if c.Panic == "" {
		c.Panic = strings.TrimPrefix(strings.TrimSpace(a["exception.type"]+": "+a["exception.message"]), ": ")
	}
	return c, raw, true
}

// severities are the OTLP severity numbers' names, by the first number of each range.
var severities = []struct {
	from int32
	name string
}{{21, "FATAL"}, {17, "ERROR"}, {13, "WARN"}, {9, "INFO"}, {5, "DEBUG"}, {1, "TRACE"}}

// severityName is the name of an OTLP severity number; "" for 0.
func severityName(n int32) string {
	for _, s := range severities {
		if n >= s.from {
			return s.name
		}
	}
	return ""
}

// severityNumber is the first number of a severity's range, from its name or a common
// spelling of one ("warning", "err", "critical"); 0 when it is not one.
func severityNumber(name string) int32 {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "TRACE":
		return 1
	case "DEBUG":
		return 5
	case "INFO", "INFORMATION", "NOTICE":
		return 9
	case "WARN", "WARNING":
		return 13
	case "ERROR", "ERR":
		return 17
	case "FATAL", "CRITICAL", "CRIT", "PANIC", "EMERGENCY", "ALERT":
		return 21
	}
	return 0
}

// addLogRecords keeps the records of an export, and each one that carries a Go stack in
// exception.stacktrace as a crash. With divert (the loopback receiver, not the remote
// intake) and the agent tap on, Claude Code's hook, MCP connection, tool result and
// skill events go to the tap as packets instead, and are not stored. Of Codex's log
// records only the skill invocation becomes a packet; the others (a tool result is
// counted from its trace) are dropped, not stored (agentevents.go).
func (st *Store) addLogRecords(ctx context.Context, rls []*logspb.ResourceLogs, divert bool) error {
	ring := st.tap.Load()
	for _, rl := range rls {
		b := resourceBuild(rl.GetResource())
		claude := divert && ring != nil && strings.HasPrefix(b.Service, claudeService)
		codex := divert && ring != nil && strings.HasPrefix(b.Service, codexService)
		var rows []logRow
		type exc struct {
			traceID, raw string
			c            crash
		}
		var crashes []exc
		for _, sl := range rl.GetScopeLogs() {
			for _, l := range sl.GetLogRecords() {
				if claude {
					if k := claudeEvent(l); k != 0 {
						st.pushClaude(ring, k, l)
						continue
					}
				}
				if codex { // Codex's log export: its skill loads only, the rest is dropped
					if codexSkillInvocation(l) {
						st.pushSkill(ring, l, "codex", "conversation.id")
					}
					continue
				}
				a := attrMap(l.GetAttributes())
				n := int32(l.GetSeverityNumber())
				if n == 0 {
					n = severityNumber(l.GetSeverityText())
				}
				t := l.GetTimeUnixNano()
				if t == 0 {
					t = l.GetObservedTimeUnixNano()
				}
				row := logRow{
					TimeUS: us(t), Service: b.Service, Version: b.Version, Severity: severityName(n), SeverityNumber: n,
					Body: text(l.GetBody()), TraceID: hex.EncodeToString(l.GetTraceId()), SpanID: hex.EncodeToString(l.GetSpanId()),
					Attributes: attrList(l.GetAttributes()),
				}
				row.CodeFile, row.CodeLine, row.CodeFunction = code(a)
				row.ProbeID = a["ahto.probe.id"]
				rows = append(rows, row)
				if c, raw, ok := exceptionCrash(a); ok {
					crashes = append(crashes, exc{row.TraceID, raw, c})
				}
			}
		}
		rows, err := st.keepHits(ctx, b, rows)
		if err != nil {
			return err
		}
		if err := st.addLogs(ctx, b, rows); err != nil {
			return err
		}
		for _, e := range crashes {
			if _, err := st.addCrash(ctx, b, "otel", e.traceID, e.raw, e.c); err != nil {
				return err
			}
		}
	}
	return nil
}

// keepHits drops the probe hits among rows that their probe does not take (see
// admitHits): a hit of a probe that is not live for this build, or past its limit. Rows
// that are not hits pass as they are.
func (st *Store) keepHits(ctx context.Context, b build, rows []logRow) ([]logRow, error) {
	want := map[string]int{}
	for _, r := range rows {
		if r.ProbeID != "" {
			want[r.ProbeID]++
		}
	}
	if len(want) == 0 {
		return rows, nil
	}
	got, err := st.admitHits(ctx, b, want)
	if err != nil {
		return nil, err
	}
	out := rows[:0]
	for _, r := range rows {
		if r.ProbeID != "" {
			if got[r.ProbeID] == 0 {
				continue
			}
			got[r.ProbeID]--
		}
		out = append(out, r)
	}
	return out, nil
}

// polledProbe is a live probe as GET /v1/probes gives it to the service that sets it.
type polledProbe struct {
	ID         string `json:"id"`
	File       string `json:"file"`
	Line       int32  `json:"line"`
	Kind       string `json:"kind"`
	Message    string `json:"message,omitempty"`
	Hits       int32  `json:"hits"`
	MaxHits    int32  `json:"max_hits"`
	ExpireTime string `json:"expire_time"`
}

// probes answers GET /v1/probes?service=&version=: the live probes of that build, which
// the probe SDK polls. Like the export routes it takes loopback hosts only, and it sends
// no CORS header, so a web page cannot read it.
func (o otlp) probes(w http.ResponseWriter, r *http.Request) {
	if !otlpIntake.Guard(w, r) {
		return
	}
	q := r.URL.Query()
	service, version := q.Get("service"), q.Get("version")
	if service == "" {
		http.Error(w, "service is required", http.StatusBadRequest)
		return
	}
	live, err := o.st.liveProbes(r.Context(), service, version)
	if err != nil {
		http.Error(w, "the debug store did not answer", http.StatusServiceUnavailable)
		return
	}
	out := struct {
		Probes []polledProbe `json:"probes"`
	}{Probes: make([]polledProbe, 0, len(live))}
	for _, p := range live {
		out.Probes = append(out.Probes, polledProbe{
			ID: p.ID, File: p.File, Line: p.Line, Kind: p.Kind, Message: p.Message, Hits: p.Hits, MaxHits: p.MaxHits,
			ExpireTime: time.UnixMicro(p.ExpiresUS).UTC().Format(time.RFC3339),
		})
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(out)
}

// siteTable is the body of POST /v1/sites: the probe sites of one build, as the build
// wrapper's publish command sends them. Reset drops the build's earlier table first.
type siteTable struct {
	Service string `json:"service"`
	Version string `json:"version"`
	// Revision is the commit the build is of, as vcs.revision is.
	Revision string         `json:"revision"`
	Reset    bool           `json:"reset"`
	Sites    []rewrite.Site `json:"sites"`
}

// sites takes a build's site table (atlas/prd/0005). JSON only, loopback only like the
// rest of the receiver.
func (o otlp) sites(w http.ResponseWriter, r *http.Request) {
	b, isJSON, ok := o.read(w, r)
	if !ok {
		return
	}
	var t siteTable
	if !isJSON || json.Unmarshal(b, &t) != nil || t.Service == "" || t.Version == "" {
		http.Error(w, "the body must be JSON with service, version and sites", http.StatusBadRequest)
		return
	}
	if err := o.st.putSites(r.Context(), t.Service, t.Version, commitOf(t.Version, t.Revision), t.Reset, t.Sites); err != nil {
		http.Error(w, "the site table was not stored", http.StatusInternalServerError)
		return
	}
	reply(w, true)
}
