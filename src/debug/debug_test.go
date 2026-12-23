package debug

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"path/filepath"
	"runtime"
	runtimedebug "runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

const rev = "0123456789abcdef0123456789abcdef01234567"

// panicText is what a Go program writes when a goroutine it started panics, with two
// workers parked on the same channel.
const panicText = `2026/11/30 09:00:00 starting
panic: runtime error: index out of range [5] with length 3

goroutine 21 [running]:
github.com/acme/shop/internal/cart.(*Cart).Item(...)
	/build/shop/internal/cart/cart.go:42
github.com/acme/shop/internal/cart.Total(0xc000123456, 0x5)
	/build/shop/internal/cart/total.go:17 +0x1d
main.handle({0x1029f3c40, 0xc0001a0000})
	/build/shop/cmd/shop/main.go:30 +0x5c
created by main.main in goroutine 1
	/build/shop/cmd/shop/main.go:12 +0x88

goroutine 1 [chan receive, 3 minutes]:
main.main()
	/build/shop/cmd/shop/main.go:14 +0x9c

goroutine 7 [chan receive, 3 minutes]:
github.com/acme/shop/internal/queue.(*Q).worker(0xc0000b2000)
	/build/shop/internal/queue/queue.go:55 +0x2c
created by github.com/acme/shop/internal/queue.New in goroutine 1
	/build/shop/internal/queue/queue.go:20 +0x70

goroutine 8 [chan receive, 3 minutes]:
github.com/acme/shop/internal/queue.(*Q).worker(0xc0000b2000)
	/build/shop/internal/queue/queue.go:55 +0x2c
created by github.com/acme/shop/internal/queue.New in goroutine 1
	/build/shop/internal/queue/queue.go:20 +0x70
exit status 2
`

func TestParseCrash(t *testing.T) {
	c := parseCrash(panicText)
	if c.Panic != "runtime error: index out of range [5] with length 3" {
		t.Fatalf("panic %q", c.Panic)
	}
	if len(c.Goroutines) != 4 {
		t.Fatalf("%d goroutines: %+v", len(c.Goroutines), c.Goroutines)
	}
	g := c.Goroutines[0]
	if g.ID != 21 || g.State != "running" || len(g.Frames) != 3 || g.CreatedBy != "main.main" {
		t.Fatalf("crashing goroutine %+v", g)
	}
	if f := g.Frames[1]; f.Function != "github.com/acme/shop/internal/cart.Total" || f.File != "/build/shop/internal/cart/total.go" || f.Line != 17 {
		t.Fatalf("frame %+v", f)
	}
	if g := c.Goroutines[2]; g.WaitMinutes != 3 || g.State != "chan receive" || g.CreatedBy != "github.com/acme/shop/internal/queue.New" {
		t.Fatalf("worker %+v", g)
	}
	if top, _ := c.top(); top.Function != "github.com/acme/shop/internal/cart.(*Cart).Item" || top.Line != 42 {
		t.Fatalf("top %+v", top)
	}
	gs := c.groups()
	if len(gs) != 3 || !slices.Equal(gs[0].IDs, []int64{7, 8}) {
		t.Fatalf("groups %+v", gs)
	}

	// The same bug in another goroutine of the same build joins the group; the next build
	// starts its own.
	again := parseCrash(strings.ReplaceAll(panicText, "goroutine 21 [running]", "goroutine 99 [running]"))
	if groupID("shop", "v1.2.0", c) != groupID("shop", "v1.2.0", again) {
		t.Fatal("one bug, two groups")
	}
	if groupID("shop", "v1.2.0", c) == groupID("shop", "v1.3.0", c) {
		t.Fatal("two builds, one group")
	}

	// GOTRACEBACK=crash headers and a runtime-only stack.
	c = parseCrash("fatal error: all goroutines are asleep - deadlock!\n\ngoroutine 1 gp=0xc000002380 m=0 mp=0x1 [semacquire]:\nruntime.gopark(0x0?)\n\t/usr/local/go/src/runtime/proc.go:435 +0xce\n")
	if c.Panic != "all goroutines are asleep - deadlock!" || len(c.Goroutines) != 1 || c.Goroutines[0].State != "semacquire" {
		t.Fatalf("%+v", c)
	}
	if top, ok := c.top(); !ok || top.Function != "runtime.gopark" {
		t.Fatalf("top %+v", top)
	}
}

// Lines the helpers below panic at, recorded where they run so the test needs no source
// file (a -trimpath build has none to read).
var crashLine, nestedLine int

// crashF panics in a map write.
func crashF() {
	var m map[string]int
	_, _, l, _ := runtime.Caller(0)
	crashLine = l + 2
	m["x"] = 1 //nolint:staticcheck // SA5000: the nil map write is the panic under test
}

// recoveredStack runs f; a deferred recover takes the stack, as an HTTP middleware does.
func recoveredStack(f func()) string {
	var stack string
	func() {
		defer func() {
			if recover() != nil {
				stack = string(runtimedebug.Stack())
			}
		}()
		f()
	}()
	return stack
}

// nestedCrash: a deferred function panics again while crashF's panic is running.
func nestedCrash() {
	defer func() {
		_, _, l, _ := runtime.Caller(0)
		nestedLine = l + 2
		panic("second")
	}()
	crashF()
}

// TestCrashTop: the stack a deferred recover records starts at the handler, so top() starts
// after the nearest "panic(" frame (#763). That is the first one: when a deferred function
// panics during a panic, the stack reads handler, panic(second), deferred function,
// panic(first), original frames, and the deferred function is the real crasher.
func TestCrashTop(t *testing.T) {
	const head = "panic: boom\n\ngoroutine 1 [running]:\n"
	frame := func(fn, file string, line int) string {
		return fmt.Sprintf("%s(0x1)\n\t%s:%d +0x1d\n", fn, file, line)
	}
	pnc := frame("panic", "/usr/local/go/src/runtime/panic.go", 800)
	for _, tc := range []struct {
		name  string
		stack string
		fn    string // suffix of the top function
		file  string // base name of the top file
		line  int    // 0: any
	}{
		{"no panic frame", head + frame("main.run", "/b/app/run.go", 7) + frame("main.main", "/b/app/main.go", 3), "main.run", "run.go", 7},
		{"panic is the last frame", head + frame("main.handler", "/b/app/h.go", 9) + pnc, "main.handler", "h.go", 9},
		{"only runtime frames after panic", head + frame("main.handler", "/b/app/h.go", 9) + pnc + frame("runtime.goPanicIndex", "/usr/local/go/src/runtime/panic.go", 115) + frame("runtime.main", "/usr/local/go/src/runtime/proc.go", 283), "runtime.goPanicIndex", "panic.go", 115},
		{"handler then panicking frame", head + frame("runtime/debug.Stack", "/usr/local/go/src/runtime/debug/stack.go", 26) + frame("main.handler", "/b/app/h.go", 9) + pnc + frame("main.crash", "/b/app/c.go", 21) + frame("main.main", "/b/app/main.go", 3), "main.crash", "c.go", 21},
		{"nested panic, synthetic", head + frame("main.handler", "/b/app/h.go", 9) + pnc + frame("main.deferred", "/b/app/d.go", 30) + pnc + frame("main.crash", "/b/app/c.go", 21), "main.deferred", "d.go", 30},
		{"recovered panic", "panic: boom\n\n" + recoveredStack(crashF), ".crashF", "debug_test.go", -1},
		{"recovered nested panic", "panic: boom\n\n" + recoveredStack(nestedCrash), ".nestedCrash.func1", "debug_test.go", -2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			top, ok := parseCrash(tc.stack).top()
			line := tc.line
			switch line {
			case -1:
				line = crashLine
			case -2:
				line = nestedLine
			}
			if !ok || !strings.HasSuffix(top.Function, tc.fn) || filepath.Base(top.File) != tc.file || int(top.Line) != line {
				t.Fatalf("top %+v, want %s at %s:%d", top, tc.fn, tc.file, line)
			}
		})
	}
}

func TestRevisionsAndPaths(t *testing.T) {
	for _, tc := range []struct {
		version, vcs string
		want         []string
	}{
		{"v1.2.0", "", []string{"v1.2.0"}},
		{"v0.0.0-20261130093000-0123456789ab", "", []string{"0123456789ab", "v0.0.0-20261130093000-0123456789ab"}},
		{"v1.2.0+0123456789ab+dirty", rev, []string{rev, "0123456789ab", "v1.2.0+0123456789ab+dirty"}},
		{"", "", nil},
	} {
		if got := revisions(tc.version, tc.vcs); !slices.Equal(got, tc.want) {
			t.Errorf("revisions(%q, %q) = %q, want %q", tc.version, tc.vcs, got, tc.want)
		}
	}
	files := []*sourcev1.FileMatch{
		{Path: "internal/cart/total.go", Kind: "file"},
		{Path: "vendor/other/cart/total.go", Kind: "file"},
		{Path: "link/total.go", Kind: "symlink"},
	}
	if got := bestSuffix("/build/shop/internal/cart/total.go", files, ""); got != "internal/cart/total.go" {
		t.Fatalf("best %q", got)
	}
	if got := bestSuffix("total.go", files, ""); got != "" {
		t.Fatalf("a tie maps to %q", got)
	}
	if got := bestSuffix("/build/x/main.go", files, ""); got != "" {
		t.Fatalf("no match maps to %q", got)
	}

	// A Go frame never maps by its base name alone: net/http's server.go is not the
	// module's, while the module's own file still maps.
	srv := []*sourcev1.FileMatch{{Path: "src/protocol/server.go", Kind: "file"}, {Path: "main.go", Kind: "file"}}
	if got := bestSuffix("/usr/local/go/src/net/http/server.go", srv, "ahto"); got != "" {
		t.Errorf("a GOROOT file maps to %q", got)
	}
	if got := bestSuffix("/build/ahto/src/protocol/server.go", srv, "ahto"); got != "src/protocol/server.go" {
		t.Errorf("a module file maps to %q", got)
	}
	if got := bestSuffix("main.go", srv, ""); got != "main.go" {
		t.Errorf("a relative root file maps to %q", got)
	}
	if got := bestSuffix("/build/ahto/main.go", srv, ""); got != "" {
		t.Errorf("an absolute base name alone maps to %q", got)
	}
	// A root file built in a folder named as the repository is that repository's file;
	// in any other folder, or deeper than the root, the base name is still not enough.
	if got := bestSuffix("/build/ahto/main.go", srv, "ahto"); got != "main.go" {
		t.Errorf("a root file in the repository's folder maps to %q", got)
	}
	if got := bestSuffix("/build/Ahto/main.go", srv, "ahto"); got != "main.go" {
		t.Errorf("the folder's name compares without case, got %q", got)
	}
	if got := bestSuffix("/build/other/main.go", srv, "ahto"); got != "" {
		t.Errorf("a root file in another folder maps to %q", got)
	}
	if got := bestSuffix("/build/ahto/server.go", srv, "ahto"); got != "" {
		t.Errorf("a base name matching a deeper file maps to %q", got)
	}
	for _, f := range []string{
		"/app/vendor/github.com/foo/ahto/main.go",
		"/root/go/pkg/mod/github.com/foo/ahto/main.go",
		"/build/third_party/ahto/main.go",
		"/cache/github.com/foo@v1.2.0/ahto/main.go",
	} {
		if got := bestSuffix(f, srv, "ahto"); got != "" {
			t.Errorf("someone else's code %s maps to %q", f, got)
		}
	}
	for _, tc := range []struct {
		file, function string
		want           bool
	}{
		{"/usr/local/go/src/net/http/server.go", "net/http.(*conn).serve", true},
		{"/usr/local/go/src/runtime/netpoll.go", "runtime.netpoll", true},
		{"/opt/homebrew/Cellar/go/1.27.4/libexec/src/net/http/server.go", "", true},
		{"/root/go/pkg/mod/github.com/acme/lib@v1.0.0/x.go", "github.com/acme/lib.X", true},
		{"/build/ahto/src/protocol/server.go", "github.com/inorbithr/ahto/src/protocol.(*Server).serve", false},
		{"/root/go/src/github.com/acme/shop/cart.go", "github.com/acme/shop.Total", false},
		{"src/source/service.go", "source.(*Server).Resolve", false},
		{"/build/x.go", "net/http.HandlerFunc.ServeHTTP", true},
	} {
		if got := stdlib(tc.file, tc.function); got != tc.want {
			t.Errorf("stdlib(%q, %q) = %v", tc.file, tc.function, got)
		}
	}
}

// lake is a Source with one repository at one commit.
type lake struct{ files []string }

func (lake) ListRepositories(context.Context, *sourcev1.ListRepositoriesRequest) (*sourcev1.ListRepositoriesResponse, error) {
	return &sourcev1.ListRepositoriesResponse{Repositories: []*sourcev1.Repository{{Id: "other", Name: "other"}, {Id: "r1", Name: "acme/shop"}}}, nil
}

func (lake) Resolve(_ context.Context, req *sourcev1.ResolveRequest) (*sourcev1.ResolveResponse, error) {
	if req.GetRepo() == "r1" && (req.GetRev() == rev || req.GetRev() == "v1.2.0") {
		return &sourcev1.ResolveResponse{Repo: "r1", Commit: rev}, nil
	}
	return nil, status.Error(codes.NotFound, "no such revision")
}

func (lake) CommitHolders(_ context.Context, commits []string) (map[string][]string, error) {
	out := map[string][]string{}
	for _, c := range commits {
		if strings.HasPrefix(rev, c) {
			out[c] = []string{"r1"}
		}
	}
	return out, nil
}

func (l lake) FindFiles(_ context.Context, req *sourcev1.FindFilesRequest) (*sourcev1.FindFilesResponse, error) {
	resp := &sourcev1.FindFilesResponse{}
	for _, f := range l.files {
		if strings.Contains(path.Base(f), req.GetText()) {
			resp.Files = append(resp.Files, &sourcev1.FileMatch{Path: f, Kind: "file"})
		}
	}
	return resp, nil
}

func openStore(t testing.TB) *Store {
	t.Helper()
	st, err := Open(t.Context(), Settings{Path: filepath.Join(t.TempDir(), "debug.duckdb"), RetentionDays: 7})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// traceJSON is an OTLP/HTTP JSON trace export, as the OpenTelemetry Go SDK sends it: hex
// ids, integer enums, a failed child span with an exception event carrying a Go stack.
var traceJSON = `{"resourceSpans":[{"resource":{"attributes":[
  {"key":"service.name","value":{"stringValue":"shop"}},
  {"key":"service.version","value":{"stringValue":"v1.2.0"}},
  {"key":"vcs.revision","value":{"stringValue":"0123456789abcdef0123456789abcdef01234567"}},
  {"key":"vcs.revision","value":{"stringValue":"` + rev + `"}}]},
 "scopeSpans":[{"scope":{"name":"shop"},"spans":[
  {"traceId":"5b8efff798038103d269b633813fc60c","spanId":"eee19b7ec3c1b174","name":"GET /cart","kind":2,
   "startTimeUnixNano":"1764493200000000000","endTimeUnixNano":"1764493200250000000",
   "attributes":[{"key":"http.route","value":{"stringValue":"/cart"}}]},
  {"traceId":"5b8efff798038103d269b633813fc60c","spanId":"eee19b7ec3c1b175","parentSpanId":"eee19b7ec3c1b174",
   "name":"cart.Total","kind":1,"startTimeUnixNano":"1764493200010000000","endTimeUnixNano":"1764493200200000000",
   "status":{"code":2,"message":"index out of range"},
   "attributes":[{"key":"code.file.path","value":{"stringValue":"/build/shop/internal/cart/total.go"}},
     {"key":"code.line.number","value":{"intValue":"17"}},
     {"key":"code.function.name","value":{"stringValue":"github.com/acme/shop/internal/cart.Total"}}],
   "events":[{"name":"exception","timeUnixNano":"1764493200190000000","attributes":[
     {"key":"exception.type","value":{"stringValue":"runtime.Error"}},
     {"key":"exception.message","value":{"stringValue":"index out of range [5] with length 3"}},
     {"key":"exception.stacktrace","value":{"stringValue":` + jsonString(panicText[strings.Index(panicText, "goroutine 21"):]) + `}}]}]}
 ]}]}]}`

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// post sends body to url. header is name, value pairs set on the request; a "Host" pair sets
// the request's Host.
func post(t *testing.T, url, ct string, body []byte, gz bool, header ...string) (int, string) {
	t.Helper()
	if gz {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write(body)
		_ = zw.Close()
		body = buf.Bytes()
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", ct)
	if gz {
		req.Header.Set("Content-Encoding", "gzip")
	}
	for i := 0; i+1 < len(header); i += 2 {
		if header[i] == "Host" {
			req.Host = header[i+1]
			continue
		}
		req.Header.Set(header[i], header[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func str(s string) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: s}}
}

// TestIngest sends a JSON trace and a gzip protobuf log export to the OTLP receiver and
// reads them back through the service, with the code mapped to the lake.
func TestIngest(t *testing.T) {
	st := openStore(t)
	hs := httptest.NewServer(st.Handler())
	t.Cleanup(hs.Close)

	if code, body := post(t, hs.URL+"/v1/traces", "application/json", []byte(traceJSON), false); code != http.StatusOK || body != "{}" {
		t.Fatalf("traces: %d %s", code, body)
	}
	logs := &logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{{Key: "service.name", Value: str("shop")}, {Key: "service.version", Value: str("v1.2.0")}, {Key: "vcs.revision", Value: str(rev)}}},
		ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{
			{TimeUnixNano: 1764493200100000000, SeverityText: "warning", Body: str("cart is slow"),
				TraceId: []byte{0x5b, 0x8e, 0xff, 0xf7, 0x98, 0x03, 0x81, 0x03, 0xd2, 0x69, 0xb6, 0x33, 0x81, 0x3f, 0xc6, 0x0c}},
			{TimeUnixNano: 1764493200000000000, SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_DEBUG, Body: str("tick"),
				Attributes: []*commonpb.KeyValue{{Key: "code.filepath", Value: str("/build/shop/cmd/shop/main.go")}, {Key: "code.lineno", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: 30}}}}},
		}}},
	}}}
	b, err := proto.Marshal(logs)
	if err != nil {
		t.Fatal(err)
	}
	if code, body := post(t, hs.URL+"/v1/logs", "application/x-protobuf", b, true); code != http.StatusOK || body != "" {
		t.Fatalf("logs: %d %q", code, body)
	}

	s := NewServer(st, nil, lake{files: []string{"internal/cart/total.go", "internal/cart/cart.go", "cmd/shop/main.go"}})
	s.SetIngest("loopback:4318")
	s.SetOpenRepository(func(id string) bool { return id == "r1" })
	ctx := filtered(t)

	found, err := s.FindTraces(ctx, &debugv1.FindTracesRequest{ErrorsOnly: true})
	if err != nil || len(found.GetTraces()) != 1 {
		t.Fatalf("find: %v %v", found, err)
	}
	sum := found.GetTraces()[0]
	if sum.GetRoot() != "GET /cart" || sum.GetSpans() != 2 || sum.GetDurationUs() != 250000 || !sum.GetError() || sum.GetErrorMessage() != "index out of range" {
		t.Fatalf("summary %v", sum)
	}
	tr, err := s.GetTrace(ctx, &debugv1.GetTraceRequest{TraceId: sum.GetTraceId()})
	if err != nil || len(tr.GetSpans()) != 2 || len(tr.GetLogs()) != 1 {
		t.Fatalf("trace: %v %v", tr, err)
	}
	child := tr.GetSpans()[1]
	// Every record names what its build is from, with or without a mapped frame.
	if got := slices.Concat(sum.GetBuiltFrom(), sum.GetErrorBuiltFrom(), tr.GetSpans()[0].GetBuiltFrom(), child.GetBuiltFrom(), tr.GetLogs()[0].GetBuiltFrom()); !slices.Equal(got, []string{"r1", "r1", "r1", "r1", "r1"}) {
		t.Fatalf("repositories %q", got)
	}
	if c := child.GetCode(); c.GetRepository() != "r1" || c.GetCommit() != rev || c.GetPath() != "internal/cart/total.go" || c.GetLine() != 17 {
		t.Fatalf("code %v", c)
	}
	if child.GetParentSpanId() != "eee19b7ec3c1b174" || child.GetKind() != "internal" || len(child.GetEvents()) != 1 {
		t.Fatalf("child %v", child)
	}

	ls, err := s.ListLogs(ctx, &debugv1.ListLogsRequest{MinSeverity: "warn"})
	if err != nil || len(ls.GetLogs()) != 1 || ls.GetLogs()[0].GetSeverity() != "WARN" {
		t.Fatalf("warn logs: %v %v", ls, err)
	}
	ls, err = s.ListLogs(ctx, &debugv1.ListLogsRequest{PageSize: 1})
	if err != nil || len(ls.GetLogs()) != 1 || ls.GetNextPageToken() == "" {
		t.Fatalf("page 1: %v %v", ls, err)
	}
	ls, err = s.ListLogs(ctx, &debugv1.ListLogsRequest{PageSize: 1, PageToken: ls.GetNextPageToken()})
	if err != nil || len(ls.GetLogs()) != 1 || ls.GetNextPageToken() != "" || ls.GetLogs()[0].GetCode().GetPath() != "cmd/shop/main.go" {
		t.Fatalf("page 2: %v %v", ls, err)
	}
	if _, err := s.ListLogs(ctx, &debugv1.ListLogsRequest{MinSeverity: "loud"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("bad severity: %v", err)
	}

	// The exception event's Go stack is a crash from OpenTelemetry; the same panic sent
	// as text twice joins its group (same stack, same build), which then crashed three
	// times.
	cs, err := s.ListCrashes(ctx, &debugv1.ListCrashesRequest{})
	if err != nil || len(cs.GetCrashes()) != 1 || cs.GetCrashes()[0].GetSource() != "otel" || cs.GetCrashes()[0].GetPanic() != "runtime.Error: index out of range [5] with length 3" {
		t.Fatalf("otel crash: %v %v", cs, err)
	}
	var id string
	for range 2 {
		r, err := s.ReportCrash(ctx, &debugv1.ReportCrashRequest{Service: "shop", Version: "v1.2.0", Text: panicText})
		if err != nil {
			t.Fatal(err)
		}
		id = r.GetCrash().GetId()
	}
	if _, err := s.GetCrash(ctx, &debugv1.GetCrashRequest{Id: id}); status.Code(err) != codes.NotFound {
		t.Fatalf("a crash reported with a tag only, for a filtered caller: %v", err)
	}
	got, err := s.GetCrash(t.Context(), &debugv1.GetCrashRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetSummary().GetCount() != 3 || got.GetSummary().GetSource() != "report" || got.GetCrashing().GetId() != 21 || len(got.GetGroups()) != 3 {
		t.Fatalf("crash %v", got)
	}
	if top := got.GetSummary().GetTop().GetCode(); top.GetPath() != "internal/cart/cart.go" || top.GetCommit() != rev {
		t.Fatalf("top code %v", top)
	}
	if _, err := s.ReportCrash(ctx, &debugv1.ReportCrashRequest{Text: "just a log line"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("no crash: %v", err)
	}
	if _, err := s.GetCrash(ctx, &debugv1.GetCrashRequest{Id: "nope"}); status.Code(err) != codes.NotFound {
		t.Fatalf("missing crash: %v", err)
	}

	// That crash can be from anywhere, so the build is no longer shown to a filtered caller.
	if tg, err := s.ListTargets(ctx, &debugv1.ListTargetsRequest{}); err != nil || len(tg.GetTargets()) != 0 {
		t.Fatalf("filtered targets: %v %v", tg, err)
	}
	ctx = t.Context()
	tg, err := s.ListTargets(ctx, &debugv1.ListTargetsRequest{})
	if err != nil || len(tg.GetTargets()) != 1 || !tg.GetIngestOn() || tg.GetRetentionDays() != 7 {
		t.Fatalf("targets: %v %v", tg, err)
	}
	if t0 := tg.GetTargets()[0]; t0.GetTraces() != 1 || t0.GetErrors() != 1 || t0.GetLogs() != 2 || t0.GetCrashes() != 1 ||
		len(t0.GetBuilds()) != 1 || t0.GetBuilds()[0].GetRepository() != "r1" {
		t.Fatalf("target %v", t0)
	}

	// Eight days on, the retention drops it all.
	st.now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
	if n, err := st.Prune(ctx); err != nil || n == 0 {
		t.Fatalf("prune: %d %v", n, err)
	}
	if found, _ := s.FindTraces(ctx, &debugv1.FindTracesRequest{}); len(found.GetTraces()) != 0 {
		t.Fatalf("kept %v", found)
	}
}

// The error message of a trace can come from another service than its root, and the summary
// names what that build is from apart.
func TestSummaryNamesTheErrorBuild(t *testing.T) {
	st := openStore(t)
	hs := httptest.NewServer(st.Handler())
	t.Cleanup(hs.Close)
	span := `{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":%q}},{"key":"service.version","value":{"stringValue":%q}}]},` +
		`"scopeSpans":[{"spans":[{"traceId":"5b8efff798038103d269b633813fc60c","spanId":%q,"parentSpanId":%q,"name":"s","startTimeUnixNano":"1764493200000000000","endTimeUnixNano":"1764493200100000000"%s}]}]}`
	body := `{"resourceSpans":[` + fmt.Sprintf(span, "shop", openRev, "eee19b7ec3c1b173", "", "") + `,` +
		fmt.Sprintf(span, "billing", listedRev, "eee19b7ec3c1b174", "eee19b7ec3c1b173", `,"status":{"code":2,"message":"boom"}`) + `]}`
	if code, got := post(t, hs.URL+"/v1/traces", "application/json", []byte(body), false); code != http.StatusOK {
		t.Fatalf("traces: %d %s", code, got)
	}
	srv := NewServer(st, nil, twoRepos{})
	srv.SetOpenRepository(func(string) bool { return true })
	tr, err := srv.GetTrace(filtered(t), &debugv1.GetTraceRequest{TraceId: "5b8efff798038103d269b633813fc60c"})
	if err != nil {
		t.Fatal(err)
	}
	if sum := tr.GetSummary(); !slices.Equal(sum.GetBuiltFrom(), []string{"open"}) || sum.GetErrorMessage() != "boom" || !slices.Equal(sum.GetErrorBuiltFrom(), []string{"listed"}) {
		t.Fatalf("summary %v", sum)
	}
}

func TestReceiverRefuses(t *testing.T) {
	st := openStore(t)
	hs := httptest.NewServer(st.Handler())
	t.Cleanup(hs.Close)
	if code, _ := post(t, hs.URL+"/v1/traces", "text/plain", []byte("{}"), false); code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain: %d", code)
	}
	if code, _ := post(t, hs.URL+"/v1/traces", "application/json", []byte("{nope"), false); code != http.StatusBadRequest {
		t.Fatalf("bad JSON: %d", code)
	}
	if code, _ := post(t, hs.URL+"/v1/metrics", "application/json", []byte("{}"), false); code != http.StatusNotFound {
		t.Fatalf("metrics: %d", code)
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, hs.URL+"/v1/traces", strings.NewReader("{}"))
	req.Host = "ahto.example:4318"
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("a DNS name: %d", res.StatusCode)
	}
	if _, err := st.Listen(t.Context(), "0.0.0.0:0"); err == nil {
		t.Fatal("listened on every interface")
	}
	addr, err := st.Listen(t.Context(), "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := post(t, "http://"+addr+"/v1/traces", "application/json", []byte(`{"resourceSpans":[]}`), false); code != http.StatusOK {
		t.Fatalf("listener: %d", code)
	}
}

func TestPolicy(t *testing.T) {
	ctx := t.Context()
	s := NewServer(openStore(t), nil, nil)
	s.SetPublic(true)
	if _, err := s.ListTargets(ctx, &debugv1.ListTargetsRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("public: %v", err)
	}
	s.SetPublic(false)
	s.AllowRemote(true)
	if _, err := s.ReportCrash(ctx, &debugv1.ReportCrashRequest{Text: panicText}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("remote: %v", err)
	}
	s.AllowRemote(false)
	if _, err := s.ListTargets(ctx, &debugv1.ListTargetsRequest{}); err != nil {
		t.Fatal(err)
	}
	down := NewServer(nil, errors.New("held by another process"), nil)
	if _, err := down.ListCrashes(ctx, &debugv1.ListCrashesRequest{}); status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "held by another process") {
		t.Fatalf("down: %v", err)
	}
}

// TestReopen: a store that did not open (another process held the file) opens on a later
// call once the file is free, with no restart, and is not opened again after that. Tries
// are at most one per reopenEvery.
func TestReopen(t *testing.T) {
	ctx := t.Context()
	held := errors.New("debug store x: another process holds it")
	free, calls := false, 0
	open := func(context.Context) (*Store, error) {
		calls++
		if !free {
			return nil, held
		}
		return openStore(t), nil
	}
	s := NewServer(nil, held, nil)
	s.Reopen(open)

	reopenEvery = time.Hour // throttled: the first call tries, the second does not
	t.Cleanup(func() { reopenEvery = time.Second })
	for range 2 {
		if _, err := s.ListTargets(ctx, &debugv1.ListTargetsRequest{}); status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "another process holds it") {
			t.Fatalf("held: %v", err)
		}
	}
	if calls != 1 {
		t.Fatalf("throttled: %d opens, want 1", calls)
	}

	reopenEvery = 0
	free = true
	if _, err := s.ListTargets(ctx, &debugv1.ListTargetsRequest{}); err != nil {
		t.Fatalf("freed: %v", err)
	}
	if _, err := s.ReportCrash(ctx, &debugv1.ReportCrashRequest{Text: panicText}); err != nil {
		t.Fatalf("write after reopen: %v", err)
	}
	if got, err := s.ListCrashes(ctx, &debugv1.ListCrashesRequest{}); err != nil || len(got.GetCrashes()) != 1 {
		t.Fatalf("read after reopen: %v %v", got, err)
	}
	if calls != 2 {
		t.Fatalf("opens: %d, want 2 (open once, then the store stays)", calls)
	}
}

// TestREST calls the service through the gateway's REST routes the UI uses.
func TestREST(t *testing.T) {
	local, err := NewServer(openStore(t), nil, nil).Local()
	if err != nil {
		t.Fatal(err)
	}
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{Version: "test", Logger: zerolog.Nop(), Local: []protocol.Local{local}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	hs := httptest.NewServer(g.Router())
	t.Cleanup(hs.Close)
	origin := ""
	call := func(method, p, body string) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, hs.URL+p, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		raw, _ := io.ReadAll(res.Body)
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s %s: %s", method, p, raw)
		}
		return res.StatusCode, out
	}
	body, _ := json.Marshal(map[string]string{"service": "shop", "version": "v1.2.0", "text": panicText})
	code, out := call(http.MethodPost, "/v1/debug/crashes", string(body))
	if code != http.StatusOK {
		t.Fatalf("report: %d %v", code, out)
	}
	id := out["crash"].(map[string]any)["id"].(string)
	for _, p := range []string{"/v1/debug/targets", "/v1/debug/crashes?page_size=10", "/v1/debug/crashes/" + id, "/v1/debug/traces", "/v1/debug/logs?min_severity=ERROR"} {
		if code, out := call(http.MethodGet, p, ""); code != http.StatusOK {
			t.Fatalf("GET %s: %d %v", p, code, out)
		}
	}
	if code, out := call(http.MethodGet, "/v1/debug/crashes/"+id, ""); out["crashing"] == nil || out["raw"] == nil {
		t.Fatalf("crash: %d %v", code, out)
	}
	if code, _ := call(http.MethodGet, "/v1/debug/traces/zz", ""); code != http.StatusBadRequest {
		t.Fatalf("bad trace id: %d", code)
	}

	// With sign-in off, the gateway still tells the service a call came from a page: a
	// page approves a probe, a client with no Origin (an agent, curl) does not.
	code, out = call(http.MethodPost, "/v1/debug/probes", `{"service":"shop","version":"v1.2.0","file":"a.go","line":3,"kind":"snapshot"}`)
	if code != http.StatusOK {
		t.Fatalf("create probe: %d %v", code, out)
	}
	pid := out["probe"].(map[string]any)["id"].(string)
	if code, out := call(http.MethodPost, "/v1/debug/probes/"+pid+":approve", "{}"); code != http.StatusForbidden {
		t.Fatalf("approve with no Origin: %d %v", code, out)
	}
	origin = hs.URL // the gateway's own origin: a page it served (ownOrigin requires the port match)
	code, out = call(http.MethodPost, "/v1/debug/probes/"+pid+":approve", "{}")
	if code != http.StatusOK || out["probe"].(map[string]any)["state"] != "live" {
		t.Fatalf("approve from a page: %d %v", code, out)
	}
}

// thirdParty uses filerole's vendor directory rule, not go-enry's wider patterns.
func TestThirdPartyVendorDir(t *testing.T) {
	for p, want := range map[string]bool{
		"third_party/x/y.go": true, "/app/third_party/x/y.go": true, "/app/vendor/x/y.go": true,
		"/app/node_modules/x/y.js": true, "/go/pkg/mod/x/y.go": true, "/go/x@v1.0.0/y.go": true,
		"src/y.go": false, "/app/dist/server.js": false, "/app/cache/x.go": false, "/app/external/x.go": false,
	} {
		if got := thirdParty(strings.Split(strings.Trim(p, "/"), "/")); got != want {
			t.Errorf("thirdParty(%q) = %v, want %v", p, got, want)
		}
	}
}
