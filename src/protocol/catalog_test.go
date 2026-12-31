package protocol

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// echo is a gRPC service that exists only in this test: test.v1.EchoService with one
// rpc, Say, at POST /v1/echo/say. It stands for a service a program adds in process.
func echo(t *testing.T, name string) Local { return echoCounting(t, name, new(atomic.Int32)) }

// echoCounting is echo with a count of the calls that reach its handler.
func echoCounting(t testing.TB, name string, runs *atomic.Int32) Local {
	t.Helper()
	return echoGated(t, name, runs, nil, "")
}

// echoGated is echoCounting whose call with the text "hold" waits for gate to close. A
// non-empty suffix gives the service its own package, so it can run beside another echo.
func echoGated(t testing.TB, name string, runs *atomic.Int32, gate <-chan struct{}, suffix string) Local {
	t.Helper()
	pkg, path := "test.v1", "test/v1/echo.proto"
	route := "/v1/echo/say"
	if suffix != "" {
		pkg, path, route = "test."+suffix+".v1", "test/"+suffix+"/v1/echo.proto", "/v1/"+suffix+"/say"
	}
	opts := &descriptorpb.MethodOptions{}
	proto.SetExtension(opts, annotations.E_Http, &annotations.HttpRule{Pattern: &annotations.HttpRule_Post{Post: route}, Body: "*"})
	text := []*descriptorpb.FieldDescriptorProto{{
		Name: proto.String("text"), Number: proto.Int32(1), JsonName: proto.String("text"),
		Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
	}}
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name: proto.String(path), Package: proto.String(pkg), Syntax: proto.String("proto3"),
		Dependency:  []string{"google/api/annotations.proto"},
		MessageType: []*descriptorpb.DescriptorProto{{Name: proto.String("SayRequest"), Field: text}, {Name: proto.String("SayResponse"), Field: text}},
		Service: []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("EchoService"), Method: []*descriptorpb.MethodDescriptorProto{{
			Name: proto.String("Say"), InputType: proto.String("." + pkg + ".SayRequest"), OutputType: proto.String("." + pkg + ".SayResponse"), Options: opts,
		}}}},
	}, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	files := new(protoregistry.Files)
	if err := files.RegisterFile(file); err != nil {
		t.Fatal(err)
	}
	in, out := file.Messages().ByName("SayRequest"), file.Messages().ByName("SayResponse")
	return Local{
		Name:  name,
		Files: files,
		Impl:  struct{}{},
		Desc: &grpc.ServiceDesc{
			ServiceName: pkg + ".EchoService",
			HandlerType: (*any)(nil),
			Metadata:    path,
			Methods: []grpc.MethodDesc{{MethodName: "Say", Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
				req := dynamicpb.NewMessage(in)
				if err := dec(req); err != nil {
					return nil, err
				}
				if req.Get(in.Fields().ByName("text")).String() == "fail" {
					return nil, status.Error(codes.FailedPrecondition, "asked to fail")
				}
				if req.Get(in.Fields().ByName("text")).String() == "reasoned" {
					return nil, ReasonStatus(codes.FailedPrecondition, "test_reason", "secret words in the message", nil)
				}
				runs.Add(1)
				switch req.Get(in.Fields().ByName("text")).String() {
				case "internal": // the change may be there, and the call says it broke
					return nil, status.Error(codes.Internal, "broke after the change")
				case "slow": // the change is there, and the call outlives its deadline
					<-ctx.Done()
					return nil, status.FromContextError(ctx.Err()).Err()
				}
				if gate != nil && req.Get(in.Fields().ByName("text")).String() == "hold" {
					<-gate
				}
				res := dynamicpb.NewMessage(out)
				res.Set(out.Fields().ByName("text"), protoreflect.ValueOfString("echo: "+req.Get(in.Fields().ByName("text")).String()))
				return res, nil
			}}},
		},
	}
}

// rpc sends one JSON-RPC body and returns the status and the answer.
func rpc(t *testing.T, url, body string) (int, string) {
	t.Helper()
	return do(t, "POST", url+"/rpc", body, "Content-Type", "application/json")
}

func TestCatalog(t *testing.T) {
	g, _ := serve(t, Settings{})
	if len(g.Rpcs()) != 7 {
		t.Errorf("rpcs: %d", len(g.Rpcs()))
	}
	// An rpc answers to its canonical name, its short name and its tool name.
	for _, name := range []string{"base.BaseService.Ping", "base.Ping", "base_ping"} {
		rpc, ok := g.Lookup(name)
		if !ok || rpc.Name != "base.BaseService.Ping" || rpc.Short != "base.Ping" || rpc.Tool != "base_ping" {
			t.Errorf("lookup %s: %+v, %v", name, rpc, ok)
		}
	}
	if _, ok := g.Lookup("base.Nope"); ok {
		t.Error("an unknown name was found")
	}

	// A local service cannot take the name of another backend.
	for name, tc := range map[string]struct {
		s Settings
		o Options
	}{
		"base":       {o: Options{Local: []Local{echo(t, BaseBackend)}}},
		"twice":      {o: Options{Local: []Local{echo(t, "echo"), echo(t, "echo")}}},
		"configured": {s: Settings{Services: map[string]Service{"echo": {Address: "127.0.0.1:1"}}}, o: Options{Local: []Local{echo(t, "echo")}}},
		"no impl":    {o: Options{Local: []Local{{Name: "echo"}}}},
	} {
		tc.o.Logger = zerolog.Nop()
		if g, err := New(t.Context(), tc.s, tc.o); err == nil {
			g.Close()
			t.Errorf("%s: the gateway started", name)
		}
	}
}

func TestPolicy(t *testing.T) {
	// protocol.rpcs holds for every surface; protocol.mcp narrows MCP further. A rule
	// matches any of the three names.
	g, url := serve(t, Settings{
		Rpcs: Policy{Allow: []string{"base.*"}, Deny: []string{"base.BaseService.GetInfo", "base_list_*"}},
		MCP:  MCP{Brief: briefOff(), Deny: []string{"base.Watch"}},
	})
	if _, ok := g.Lookup("base.GetInfo"); ok {
		t.Error("a denied rpc is in the catalog")
	}
	for path, want := range map[string]int{"/v1/base/ping": 200, "/v1/base/info": 404, "/v1/base/services": 404} {
		if code, body := do(t, "GET", url+path, ""); code != want {
			t.Errorf("GET %s: %d %s", path, code, body)
		}
	}
	if got := strings.Join(toolNames(t, connect(t, url)), ","); got != "base_check_update,base_get_sandbox,base_ping,base_watch_status" {
		t.Errorf("tools: %s", got)
	}
	if _, body := rpc(t, url, `{"jsonrpc":"2.0","id":1,"method":"base.GetInfo"}`); !strings.Contains(body, `"code":-32601`) {
		t.Errorf("a denied method: %s", body)
	}
	// What only MCP refuses stays on the other surfaces.
	if _, body := rpc(t, url, `{"jsonrpc":"2.0","id":1,"method":"base.Watch","params":{"count":1,"interval_ms":1}}`); !strings.Contains(body, `"sequence":1`) {
		t.Errorf("watch: %s", body)
	}
	_, doc := do(t, "GET", url+"/openapi.json", "")
	// A refused rpc stays documented, marked as not served; a served one is not.
	var spec struct {
		Paths map[string]map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal([]byte(doc), &spec); err != nil {
		t.Fatal(err)
	}
	if got := spec.Paths["/v1/base/info"]["get"]["x-served"]; got != false {
		t.Errorf("a denied rpc is not marked unserved: %v", got)
	}
	watch, ok := spec.Paths["/v1/base/watch"]["post"]
	if !ok {
		t.Fatal("a served rpc is missing from the document")
	}
	if got := watch["x-served"]; got != nil {
		t.Errorf("a served rpc is marked: %v", got)
	}

	// GetInfo names what protocol.rpcs refuses, so a client can disable it; what only
	// MCP refuses is not among them.
	_, url = serve(t, Settings{Rpcs: Policy{Deny: []string{"base_list_*", "base.Watch*"}}, MCP: MCP{Deny: []string{"base_ping"}}})
	want := `"denied_rpcs":["ahto.base.v1.BaseService.ListServices","ahto.base.v1.BaseService.Watch","ahto.base.v1.BaseService.WatchStatus"]`
	if _, body := do(t, "GET", url+"/v1/base/info", ""); !strings.Contains(body, want) {
		t.Errorf("info: %s", body)
	}
	if _, body := do(t, "GET", url+"/v1/base/info", ""); strings.Contains(body, "Ping") {
		t.Errorf("an rpc only MCP refuses is listed: %s", body)
	}

	for name, s := range map[string]Settings{
		"bad glob":      {Rpcs: Policy{Allow: []string{"[a"}}},
		"stream items":  {Streams: Streams{MaxItems: -1}},
		"mcp override":  {MCP: MCP{MaxStreamItems: -1}},
		"surface path":  {Surfaces: map[string]SurfaceSettings{"rest": {Path: "api"}}},
		"stream budget": {Streams: Streams{Timeout: -1}},
	} {
		s.SetDefaults()
		if err := s.Validate(); err == nil {
			t.Errorf("%s passed validation", name)
		}
	}
}

func TestStreamLimits(t *testing.T) {
	// protocol.streams is the limit of every surface; protocol.mcp overrides it for MCP.
	_, url := serve(t, Settings{Streams: Streams{MaxItems: 3}, MCP: MCP{MaxStreamItems: 2}})
	var answer struct{ Result Collected }
	_, body := rpc(t, url, `{"jsonrpc":"2.0","id":1,"method":"base.Watch","params":{"count":5,"interval_ms":1}}`)
	if err := json.Unmarshal([]byte(body), &answer); err != nil || len(answer.Result.Items) != 3 || answer.Result.Reason != "max_items" {
		t.Errorf("jsonrpc: %s, %v", body, err)
	}
	res, err := connect(t, url).CallTool(t.Context(), &mcp.CallToolParams{Name: "base_watch", Arguments: map[string]any{"count": 5, "interval_ms": 1}})
	var got Collected
	if err != nil || json.Unmarshal([]byte(text(t, res)), &got) != nil || len(got.Items) != 2 || !got.Truncated {
		t.Errorf("mcp: %+v, %v", res, err)
	}
	// The bytes of the items have a limit too. The test is not parallel: it lowers it.
	before := maxCollected
	maxCollected = 1
	t.Cleanup(func() { maxCollected = before })
	answer.Result = Collected{}
	_, body = rpc(t, url, `{"jsonrpc":"2.0","id":2,"method":"base.Watch","params":{"count":5,"interval_ms":1}}`)
	if err := json.Unmarshal([]byte(body), &answer); err != nil || len(answer.Result.Items) != 1 || !answer.Result.Truncated || answer.Result.Reason != "max_bytes" {
		t.Errorf("over the bytes: %s, %v", body, err)
	}
}

// TestRequestAnswersTogether: the calls of one request share a size: a batch, and the fields of a GraphQL request. Not
// parallel: it lowers the sizes.
func TestRequestAnswersTogether(t *testing.T) {
	collected, graph := maxCollected, maxGraphQL
	maxCollected, maxGraphQL = 100, 100
	t.Cleanup(func() { maxCollected, maxGraphQL = collected, graph })
	_, url := serve(t, Settings{})
	watch := func(id int) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"base.Watch","params":{"count":4,"interval_ms":1}}`, id)
	}
	var batch []struct {
		Result *Collected
		Error  *rpcError
	}
	_, body := rpc(t, url, "["+watch(1)+","+watch(2)+","+watch(3)+"]")
	if err := json.Unmarshal([]byte(body), &batch); err != nil || len(batch) != 3 || batch[0].Result == nil || batch[0].Result.Reason != "max_bytes" {
		t.Fatalf("batch: %s, %v", body, err)
	}
	for _, a := range batch[1:] {
		if a.Result != nil || a.Error == nil || !strings.Contains(a.Error.Message, "too large together") {
			t.Errorf("a call after the size: %s", body)
		}
	}
	var graphAnswer struct {
		Data   map[string]*struct{ Items []any }
		Errors []struct {
			Message    string
			Extensions map[string]any
		}
	}
	const field = `: base_watch(count: 4, interval_ms: 1) { items { sequence } reason } `
	query, _ := json.Marshal(map[string]string{"query": "mutation { a" + field + "b" + field + "c" + field + "}"})
	_, body = do(t, "POST", url+"/graphql", string(query))
	if err := json.Unmarshal([]byte(body), &graphAnswer); err != nil || graphAnswer.Data["a"] == nil || len(graphAnswer.Data["a"].Items) == 0 || graphAnswer.Data["b"] != nil || graphAnswer.Data["c"] != nil || len(graphAnswer.Errors) != 2 {
		t.Errorf("graphql: %s, %v", body, err)
	}
}

func TestSurfaces(t *testing.T) {
	// A program adds a surface; the config turns one off and moves another.
	off := false
	hello := NewSurface("hello", "/hello/", func(g *Gateway) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rpc, ok := g.Lookup("base.Ping")
			if !ok {
				http.NotFound(w, r)
				return
			}
			msg, err := Decode(rpc, fmt.Appendf(nil, `{"message":%q}`, r.URL.Path))
			if err != nil {
				writeProblem(w, FromError(err))
				return
			}
			out, err := g.Call(r.Context(), "hello", rpc, msg)
			if err != nil {
				writeProblem(w, FromError(err))
				return
			}
			WriteJSON(w, http.StatusOK, out)
		})
	})
	g, url := serveWith(t, Settings{Surfaces: map[string]SurfaceSettings{
		SurfaceMCP:  {Enabled: &off},
		SurfaceREST: {Path: "/api/"},
	}}, Options{Surfaces: []Surface{hello}})

	var names []string
	for _, m := range g.Surfaces() {
		names = append(names, m.Name()+"="+m.At)
	}
	if got := strings.Join(names, " "); got != "mcp_sse=/sse jsonrpc=/rpc openapi=/openapi.json ws=/ws graphql=/graphql mqtt=/mqtt llms=/llms.txt llms-full=/llms-full.txt agent=/agent rest=/api/ hello=/hello/" {
		t.Errorf("surfaces: %s", got)
	}
	for _, tc := range []struct {
		method, path string
		code         int
		want         string
	}{
		{"GET", "/hello/there", 200, `"message":"/there"`},
		{"GET", "/api/v1/base/ping?message=moved", 200, `"message":"moved"`},
		{"GET", "/v1/base/ping", 404, ""},
		{"POST", "/mcp", 404, ""},
		{"GET", "/healthz", 200, "ok"},
		{"GET", "/openapi.json", 200, `"/api/v1/base/ping"`},
	} {
		if code, body := do(t, tc.method, url+tc.path, ""); code != tc.code || !strings.Contains(body, tc.want) {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, code, body)
		}
	}
}

func TestLocal(t *testing.T) {
	// A service added in process is on every surface, like the base service.
	g, url := serveWith(t, Settings{}, Options{Local: []Local{echo(t, "echo")}})
	if rpc, ok := g.Lookup("echo.EchoService.Say"); !ok || rpc.Tool != "echo_say" {
		t.Fatalf("lookup: %+v, %v", rpc, ok)
	}
	if code, body := do(t, "POST", url+"/v1/echo/say", `{"text":"rest"}`); code != 200 || !strings.Contains(body, `"text":"echo: rest"`) {
		t.Errorf("rest: %d %s", code, body)
	}
	session := connect(t, url)
	if names := toolNames(t, session); !slices.Contains(names, "echo_say") || !slices.Contains(names, "base_ping") {
		t.Errorf("tools: %v", names)
	}
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "echo_say", Arguments: map[string]any{"text": "mcp"}})
	if err != nil || res.IsError || !strings.Contains(text(t, res), "echo: mcp") {
		t.Errorf("mcp: %+v, %v", res, err)
	}
	if _, body := rpc(t, url, `{"jsonrpc":"2.0","id":"a","method":"echo.Say","params":{"text":"rpc"}}`); !strings.Contains(body, "echo: rpc") {
		t.Errorf("jsonrpc: %s", body)
	}
	if _, doc := do(t, "GET", url+"/openapi.json", ""); !strings.Contains(doc, `"/v1/echo/say"`) {
		t.Errorf("openapi: %s", doc)
	}
	ready := false
	for _, b := range g.Backends() {
		ready = ready || (b.GetName() == "echo" && b.GetReady())
	}
	if !ready {
		t.Errorf("backends: %v", g.Backends())
	}
}

func TestJSONRPC(t *testing.T) {
	_, url := serve(t, Settings{})
	for name, tc := range map[string]struct {
		body string
		code int
		want []string
	}{
		"canonical name": {`{"jsonrpc":"2.0","id":1,"method":"base.BaseService.Ping","params":{"message":"hi"}}`, 200, []string{`"result":{`, `"message":"hi"`, `"id":1`}},
		"short name":     {`{"jsonrpc":"2.0","id":"x","method":"base.Ping"}`, 200, []string{`"result":{`, `"id":"x"`}},
		"tool name":      {`{"jsonrpc":"2.0","id":null,"method":"base_ping","params":null}`, 200, []string{`"result":{`, `"id":null`}},
		"stream":         {`{"jsonrpc":"2.0","id":1,"method":"base.Watch","params":{"count":2,"interval_ms":1}}`, 200, []string{`"items":[{"sequence":1`, `"sequence":2`}},
		"notification":   {`{"jsonrpc":"2.0","method":"base.Ping"}`, 204, nil},
		"batch": {`[{"jsonrpc":"2.0","id":1,"method":"base.Ping","params":{"message":"a"}},{"jsonrpc":"2.0","method":"base.Ping"},{"jsonrpc":"2.0","id":2,"method":"nope"},7]`, 200,
			[]string{`[{"jsonrpc":"2.0","result":{"message":"a"`, `"id":1}`, `"code":-32601`, `"id":2}`, `"code":-32600`}},
		"batch of notifications": {`[{"jsonrpc":"2.0","method":"base.Ping"},{"jsonrpc":"2.0","method":"nope"}]`, 204, nil},
		"empty batch":            {`[]`, 200, []string{`"code":-32600`, `"id":null`}},
		"large batch":            {"[" + strings.Repeat(`{"jsonrpc":"2.0","method":"base.Ping"},`, MaxBatch) + `{"jsonrpc":"2.0","method":"base.Ping"}]`, 200, []string{`"code":-32600`}},
		"parse error":            {`{"jsonrpc":`, 200, []string{`"code":-32700`, `"id":null`}},
		"not a call":             {`{"id":1,"method":"base.Ping"}`, 200, []string{`"code":-32600`}},
		"bad id":                 {`{"jsonrpc":"2.0","id":{},"method":"base.Ping"}`, 200, []string{`"code":-32600`}},
		"unknown method":         {`{"jsonrpc":"2.0","id":1,"method":"base.Nope"}`, 200, []string{`"code":-32601`, `"id":1`}},
		"params by position":     {`{"jsonrpc":"2.0","id":1,"method":"base.Ping","params":["hi"]}`, 200, []string{`"code":-32602`}},
		"unknown field":          {`{"jsonrpc":"2.0","id":1,"method":"base.Ping","params":{"nope":1}}`, 200, []string{`"code":-32602`}},
		"backend failure":        {`{"jsonrpc":"2.0","id":1,"method":"base.Watch","params":{"count":-1}}`, 200, []string{`"code":-32000`, `"data":{`, `"code":"invalid_argument"`}},
		"discover":               {`{"jsonrpc":"2.0","id":1,"method":"rpc.discover"}`, 200, []string{`"openrpc":"1.3.2"`, `"name":"base.BaseService.Watch"`, `"paramStructure":"by-name"`, `"name":"interval_ms"`}},
	} {
		code, body := rpc(t, url, tc.body)
		if code != tc.code {
			t.Errorf("%s: status %d, %s", name, code, body)
		}
		for _, want := range tc.want {
			if !strings.Contains(body, want) {
				t.Errorf("%s: %s lacks %s", name, body, want)
			}
		}
		if tc.code == 204 && body != "" {
			t.Errorf("%s: a notification was answered: %s", name, body)
		}
	}
	if code, _ := do(t, "GET", url+"/rpc", ""); code != 405 {
		t.Errorf("GET /rpc: %d", code)
	}
	// The guard holds here as on every surface.
	if code, _ := do(t, "POST", url+"/rpc", `{"jsonrpc":"2.0","id":1,"method":"base.Ping"}`, "Origin", "https://example.com"); code != 403 {
		t.Errorf("a foreign origin: %d", code)
	}
}

func TestOpenAPI(t *testing.T) {
	g, url := serveWith(t, Settings{}, Options{Local: []Local{echo(t, "echo")}})
	code, body := do(t, "GET", url+"/openapi.json", "")
	var doc struct {
		OpenAPI string
		Info    struct{ Title, Version string }
		Paths   map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Summary     string
			Description string
			Parameters  []struct{ Name, In string }
			RequestBody *struct{ Content map[string]any } `json:"requestBody"`
			Responses   map[string]struct{ Content map[string]any }
		}
		Components struct{ Schemas map[string]any }
	}
	if err := json.Unmarshal([]byte(body), &doc); code != 200 || err != nil {
		t.Fatalf("document: %d %v %s", code, err, body)
	}
	if doc.OpenAPI != "3.1.0" || doc.Info.Title != ServerName || doc.Info.Version != "test" || doc.Components.Schemas["Problem"] == nil {
		t.Errorf("head: %+v", doc)
	}
	// Every route of every rpc is an operation, and each operation has its own id.
	ids, routes := map[string]bool{}, 0
	for _, rpc := range g.Rpcs() {
		for _, b := range rpc.Bindings {
			routes++
			path := templateVar.ReplaceAllString(b.Template.String(), "{$1}")
			op, ok := doc.Paths[path][strings.ToLower(b.Verb)]
			if !ok || op.OperationID == "" || ids[op.OperationID] || op.Responses["200"].Content == nil || op.Responses["default"].Content == nil {
				t.Errorf("%s %s: %+v, %v", b.Verb, path, op, ok)
			}
			ids[op.OperationID] = true
			// The summary is the first sentence of the rpc's comment; the description is all of it.
			if op.Summary != firstSentence(rpc.Comment) || op.Description != rpc.Comment {
				t.Errorf("%s %s: summary %q, description %q, comment %q", b.Verb, path, op.Summary, op.Description, rpc.Comment)
			}
			if (b.Body != "") != (op.RequestBody != nil) {
				t.Errorf("%s %s: body %q, requestBody %v", b.Verb, path, b.Body, op.RequestBody)
			}
			if rpc.Streaming() && op.Responses["200"].Content["text/event-stream"] == nil {
				t.Errorf("%s %s: a stream is not server-sent events", b.Verb, path)
			}
		}
	}
	if routes != 8 || len(ids) != routes {
		t.Errorf("routes: %d, operations: %d", routes, len(ids))
	}
	if p := doc.Paths["/v1/base/ping"]["get"].Parameters; len(p) != 1 || p[0].Name != "message" || p[0].In != "query" {
		t.Errorf("ping parameters: %+v", p)
	}
	if code, _ := do(t, "POST", url+"/openapi.json", ""); code != 405 {
		t.Errorf("POST /openapi.json: %d", code)
	}
}
