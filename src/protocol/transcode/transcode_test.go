package transcode

import (
	"net/url"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/genproto/googleapis/api/httpbody"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/inorbithr/ahto/sdk/go"
	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	decidev1 "github.com/inorbithr/ahto/sdk/go/ahto/decide/v1"
	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

func TestTemplate(t *testing.T) {
	for _, tc := range []struct {
		template, path string
		vars           map[string]string
		ok             bool
	}{
		{"/v1/base/ping", "/v1/base/ping", map[string]string{}, true},
		{"/v1/base/ping", "/v1/base/pong", nil, false},
		{"/v1/base/ping", "/v1/base/ping/more", nil, false},
		{"/v1/items/{id}", "/v1/items/42", map[string]string{"id": "42"}, true},
		{"/v1/items/{id}", "/v1/items/a%2Fb", map[string]string{"id": "a/b"}, true},
		{"/v1/items/{id}", "/v1/items", nil, false},
		{"/v1/{name=shelves/*}/books", "/v1/shelves/7/books", map[string]string{"name": "shelves/7"}, true},
		{"/v1/{name=shelves/*}/books", "/v1/boxes/7/books", nil, false},
		{"/v1/files/{path=**}", "/v1/files/a/b/c", map[string]string{"path": "a/b/c"}, true},
	} {
		tpl, err := ParseTemplate(tc.template)
		if err != nil {
			t.Fatalf("%s: %v", tc.template, err)
		}
		vars, ok := tpl.Match(tc.path)
		if ok != tc.ok || (ok && !reflect.DeepEqual(vars, tc.vars)) {
			t.Errorf("%s on %s: %v, %v; want %v, %v", tc.template, tc.path, vars, ok, tc.vars, tc.ok)
		}
	}
	for _, bad := range []string{"", "v1/x", "/v1/{", "/v1/{=x}", "/v1/{a}b"} {
		if _, err := ParseTemplate(bad); err == nil {
			t.Errorf("ParseTemplate(%q) passed", bad)
		}
	}
}

func TestSnake(t *testing.T) {
	for in, want := range map[string]string{"Ping": "ping", "GetInfo": "get_info", "ListHTTPRoutes": "list_http_routes", "InvalidArgument": "invalid_argument"} {
		if got := Snake(in); got != want {
			t.Errorf("Snake(%q) = %q, want %q", in, got, want)
		}
	}
}

func baseRpcs(t *testing.T) map[string]Rpc {
	t.Helper()
	files, err := pb.Files()
	if err != nil {
		t.Fatal(err)
	}
	d, err := files.FindDescriptorByName("ahto.base.v1.BaseService")
	if err != nil {
		t.Fatal(err)
	}
	rpcs, err := Rpcs("base", []protoreflect.ServiceDescriptor{d.(protoreflect.ServiceDescriptor)})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Rpc{}
	for _, r := range rpcs {
		out[r.Tool] = r
	}
	return out
}

func TestRpcsBindAndSchema(t *testing.T) {
	rpcs := baseRpcs(t)
	if len(rpcs) != 6 {
		t.Fatalf("rpcs: %d, want 6", len(rpcs))
	}
	ping, watch := rpcs["base_ping"], rpcs["base_watch"]
	if ping.FullMethod() != "/ahto.base.v1.BaseService/Ping" || ping.Streaming() || ping.Comment == "" {
		t.Errorf("ping: %s streaming=%v comment=%q", ping.FullMethod(), ping.Streaming(), ping.Comment)
	}
	if b := ping.Bindings[0]; b.Verb != "GET" || b.Template.String() != "/v1/base/ping" || b.Body != "" {
		t.Errorf("ping binding: %+v", b)
	}
	if b := watch.Bindings[0]; !watch.Streaming() || b.Verb != "POST" || b.Body != "*" {
		t.Errorf("watch binding: %+v streaming=%v", b, watch.Streaming())
	}

	// Query on a GET; body on a POST; the body of "*" leaves no room for the query.
	msg, err := Bind(ping.Method.Input(), ping.Bindings[0], nil, url.Values{"message": {"hi"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := ToJSON(msg); string(out) != `{"message":"hi"}` {
		t.Errorf("bind query: %s", out)
	}
	msg, err = Bind(watch.Method.Input(), watch.Bindings[0], nil, nil, []byte(`{"count":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := ToJSON(msg); string(out) != `{"count":2,"interval_ms":0}` {
		t.Errorf("bind body: %s", out)
	}
	if _, err := Bind(ping.Method.Input(), ping.Bindings[0], nil, url.Values{"nope": {"1"}}, nil); err == nil {
		t.Error("an unknown query field passed")
	}
	if _, err := Bind(watch.Method.Input(), watch.Bindings[0], nil, nil, []byte(`{"count":"x"}`)); err == nil {
		t.Error("a wrong body type passed")
	}

	// A time and a duration come from a query as their JSON text.
	get := Binding{Verb: "GET"}
	up := (&sourcev1.GetUpkeepRequest{}).ProtoReflect().Descriptor()
	if msg, err := Bind(up, get, nil, url.Values{"as_of": {"2026-11-23T10:00:00Z"}}, nil); err != nil {
		t.Error(err)
	} else if out, _ := ToJSON(msg); !strings.Contains(string(out), `"as_of":"2026-11-23T10:00:00Z"`) {
		t.Errorf("bind a time: %s", out)
	}
	if _, err := Bind(up, get, nil, url.Values{"as_of": {"yesterday"}}, nil); err == nil {
		t.Error("a wrong time passed")
	}
	if _, err := Bind(up, get, nil, url.Values{"as_of.seconds": {"5"}}, nil); err != nil {
		t.Errorf("bind a time field: %v", err)
	}

	if _, err := FromJSON(ping.Method.Input(), nil); err != nil {
		t.Errorf("empty arguments: %v", err)
	}
	if _, err := FromJSON(ping.Method.Input(), []byte(`{"nope":1}`)); err == nil {
		t.Error("an unknown argument passed")
	}

	schema := Schema(watch.Method.Input())
	props, _ := schema["properties"].(map[string]any)
	count, _ := props["count"].(map[string]any)
	if schema["type"] != "object" || count["type"] != "integer" || len(props) != 2 {
		t.Errorf("schema: %v", schema)
	}
}

// Every field of every rpc's input has a comment, since the comment is all a model reads
// of it in a tool's schema; a field marked REQUIRED is in "required"; a Duration keeps
// its comment and adds its format.
func TestSchemaOfEveryInput(t *testing.T) {
	files, err := pb.Files()
	if err != nil {
		t.Fatal(err)
	}
	var missing []string
	seen := map[protoreflect.FullName]bool{}
	var walk func(md protoreflect.MessageDescriptor)
	walk = func(md protoreflect.MessageDescriptor) {
		if seen[md.FullName()] || strings.HasPrefix(string(md.FullName()), "google.") {
			return
		}
		seen[md.FullName()] = true
		if md.IsMapEntry() {
			return // key and value are the map field's
		}
		for i := range md.Fields().Len() {
			fd := md.Fields().Get(i)
			if Comment(fd) == "" {
				missing = append(missing, string(fd.FullName()))
			}
			if fd.Message() != nil {
				walk(fd.Message())
			}
		}
	}
	files.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		for i := range fd.Services().Len() {
			ms := fd.Services().Get(i).Methods()
			for j := range ms.Len() {
				walk(ms.Get(j).Input())
			}
		}
		return true
	})
	if len(missing) > 0 {
		t.Errorf("%d input fields have no comment:\n%s", len(missing), strings.Join(missing, "\n"))
	}

	get, _ := files.FindDescriptorByName("ahto.source.v1.GetFileRequest")
	if s := Schema(get.(protoreflect.MessageDescriptor)); !reflect.DeepEqual(s["required"], []any{"path"}) {
		t.Errorf("GetFile required: %v", s["required"])
	}
	search, _ := files.FindDescriptorByName("ahto.source.v1.SearchRequest")
	s := Schema(search.(protoreflect.MessageDescriptor))
	timeout, _ := s["properties"].(map[string]any)["timeout"].(map[string]any)
	if d, _ := timeout["description"].(string); !strings.Contains(d, "150 ms") || !strings.Contains(d, `"30s"`) {
		t.Errorf("Search timeout description: %q", d)
	}
	if !reflect.DeepEqual(s["required"], []any{"text"}) {
		t.Errorf("Search required: %v", s["required"])
	}
}

// TestEnumNames checks that an enum is read by the name a caller says, in JSON and in a
// query string, and that a name no value fits is refused with the names it may take.
func TestEnumNames(t *testing.T) {
	md := (&sourcev1.SearchRequest{}).ProtoReflect().Descriptor()
	for _, in := range []string{
		`{"kinds":["commits"]}`, `{"kinds":["Commit"]}`, `{"kinds":["search_kind_commit"]}`,
		`{"kinds":["SEARCH_KIND_COMMIT"]}`, `{"kinds":[3]}`,
	} {
		msg, err := FromJSON(md, []byte(in))
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if out, _ := ToJSON(msg); !strings.Contains(string(out), `"kinds":["SEARCH_KIND_COMMIT"]`) {
			t.Errorf("%s: %s", in, out)
		}
	}
	msg, err := FromJSON(md, []byte(`{"kinds":["files","symbols","code"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := ToJSON(msg); !strings.Contains(string(out), `"kinds":["SEARCH_KIND_FILE","SEARCH_KIND_SYMBOL","SEARCH_KIND_CODE"]`) {
		t.Errorf("several kinds: %s", out)
	}
	// A code search finds lines: "lines" and "line" are the code kind.
	if msg, err := FromJSON(md, []byte(`{"kinds":["lines","Line"]}`)); err != nil {
		t.Errorf("lines: %v", err)
	} else if out, _ := ToJSON(msg); !strings.Contains(string(out), `"kinds":["SEARCH_KIND_CODE","SEARCH_KIND_CODE"]`) {
		t.Errorf("lines: %s", out)
	}
	for _, bad := range []string{`{"kinds":["tags"]}`, `{"kinds":[""]}`} {
		if _, err := FromJSON(md, []byte(bad)); err == nil || !strings.Contains(err.Error(), "SEARCH_KIND_COMMIT") {
			t.Errorf("%s: %v, want an error that lists the names", bad, err)
		}
	}
	kind := md.Fields().ByName("kinds")
	if v, err := parseScalar(kind, "person"); err != nil || v.Enum() != 4 {
		t.Errorf("query person: %v %v", v, err)
	}
	if _, err := parseScalar(kind, "tags"); err == nil || !strings.Contains(err.Error(), "SEARCH_KIND_PERSON") {
		t.Errorf("query tags: %v", err)
	}
}

// TestMapStrings checks that a number or boolean in a map<string, string> reaches the
// request as its text, as written, through the MCP path (FromJSON) and the REST path
// (Bind), and that an object, a list or null is refused with the key named.
func TestMapStrings(t *testing.T) {
	md := (&functionv1.CallRequest{}).ProtoReflect().Descriptor()
	in := []byte(`{"name":"hot_files","args":{"limit":5,"all":true,"merges":false,"ratio":1.50,"big":12345678901234567890,"since":"2021-06-01"}}`)
	want := map[string]string{"limit": "5", "all": "true", "merges": "false", "ratio": "1.50", "big": "12345678901234567890", "since": "2021-06-01"}
	fromJSON, err := FromJSON(md, in)
	if err != nil {
		t.Fatalf("FromJSON: %v", err)
	}
	bound, err := Bind(md, Binding{Verb: "POST", Body: "*"}, map[string]string{"name": "hot_files"}, nil, in)
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	for surface, msg := range map[string]protoreflect.ProtoMessage{"FromJSON": fromJSON, "Bind": bound} {
		var req functionv1.CallRequest
		raw, err := proto.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		if err := proto.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		if got := req.GetArgs(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s args = %v, want %v", surface, got, want)
		}
	}
	for _, bad := range []struct{ in, kind string }{
		{`{"args":{"limit":{"n":5}}}`, "an object"},
		{`{"args":{"limit":[5]}}`, "a list"},
		{`{"args":{"limit":null}}`, "null"},
	} {
		_, err := FromJSON(md, []byte(bad.in))
		if err == nil || !strings.Contains(err.Error(), `key "limit"`) || !strings.Contains(err.Error(), bad.kind) {
			t.Errorf("FromJSON %s: %v, want an error naming the key and %s", bad.in, err, bad.kind)
		}
		_, err = Bind(md, Binding{Verb: "POST", Body: "*"}, nil, nil, []byte(bad.in))
		if err == nil || !strings.Contains(err.Error(), `key "limit"`) {
			t.Errorf("Bind %s: %v, want an error naming the key", bad.in, err)
		}
	}
	if _, err := FromJSON(md, []byte(`{"name":5}`)); err == nil {
		t.Error(`{"name":5}: want an error`)
	}
}

// The schema of a map<string, string> says what mapStrings reads: a string, a number or a
// boolean as a value. A map of another value kind keeps the schema of its value.
func TestSchemaMapScalars(t *testing.T) {
	args := Schema((&functionv1.CallRequest{}).ProtoReflect().Descriptor())["properties"].(map[string]any)["args"].(map[string]any)
	if want := []any{"string", "number", "boolean"}; args["type"] != "object" ||
		!reflect.DeepEqual(args["additionalProperties"], map[string]any{"type": want}) {
		t.Errorf("args schema: %v", args)
	}

	str, i32, opt := descriptorpb.FieldDescriptorProto_TYPE_STRING, descriptorpb.FieldDescriptorProto_TYPE_INT32, descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL
	rep, msg := descriptorpb.FieldDescriptorProto_LABEL_REPEATED, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name: proto.String("maps.proto"), Package: proto.String("maps"), Syntax: proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String("M"),
			Field: []*descriptorpb.FieldDescriptorProto{{
				Name: proto.String("counts"), Number: proto.Int32(1), Label: &rep, Type: &msg,
				TypeName: proto.String(".maps.M.CountsEntry"), JsonName: proto.String("counts"),
			}},
			NestedType: []*descriptorpb.DescriptorProto{{
				Name:    proto.String("CountsEntry"),
				Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("key"), Number: proto.Int32(1), Label: &opt, Type: &str},
					{Name: proto.String("value"), Number: proto.Int32(2), Label: &opt, Type: &i32},
				},
			}},
		}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	counts := Schema(file.Messages().Get(0))["properties"].(map[string]any)["counts"].(map[string]any)
	if !reflect.DeepEqual(counts["additionalProperties"], map[string]any{"type": "integer"}) {
		t.Errorf("map<string, int32> schema: %v", counts)
	}
}

// TestOpenShapes: what the schema does not list is not ours to refuse. A Struct and an Any
// take any keys, and a map of strings fails or passes exactly as protojson says.
func TestOpenShapes(t *testing.T) {
	for _, c := range []struct {
		name string
		md   protoreflect.MessageDescriptor
		body string
	}{
		{"struct", (&structpb.Struct{}).ProtoReflect().Descriptor(), `{"any":{"key":[1,{"deep":true}]},"other":null}`},
		{"any holding a struct", (&httpbody.HttpBody{}).ProtoReflect().Descriptor(), `{"contentType":"a","extensions":[{"@type":"type.googleapis.com/google.protobuf.Struct","value":{"x":1}}]}`},
		{"map of strings, string value", (&functionv1.CallRequest{}).ProtoReflect().Descriptor(), `{"name":"f","args":{"a":"1"}}`},
	} {
		_, err := FromJSON(c.md, []byte(c.body))
		want := protojson.Unmarshal([]byte(c.body), dynamicpb.NewMessage(c.md))
		if err != nil || want != nil {
			t.Errorf("%s: want it accepted; FromJSON says %v, protojson says %v", c.name, err, want)
		}
	}
}

func TestMapOfStrings(t *testing.T) {
	call := (&functionv1.CallRequest{}).ProtoReflect().Descriptor()
	m, err := FromJSON(call, []byte(`{"name":"f","args":{"a":1,"b":true}}`))
	if err != nil {
		t.Fatalf("number and boolean values: %v", err)
	}
	args := m.Get(call.Fields().ByName("args")).Map()
	a := args.Get(protoreflect.ValueOfString("a").MapKey()).String()
	b := args.Get(protoreflect.ValueOfString("b").MapKey()).String()
	if a != "1" || b != "true" {
		t.Errorf("number and boolean values: %q %q", a, b)
	}
	_, err = FromJSON(call, []byte(`{"name":"f","args":{"a":{"x":1}}}`))
	refusal(t, "object value", err, "args", `"a"`)
}

// TestLongEnumValue: an echoed enum value is cut like an echoed key, on the JSON and the
// query path.
func TestLongEnumValue(t *testing.T) {
	long := strings.Repeat("x", 5000)
	task := (&taskv1.UpdateTaskRequest{}).ProtoReflect().Descriptor()
	_, err := FromJSON(task, []byte(`{"task":{"state":"`+long+`"}}`))
	refusal(t, "json", err, "is not a value of State")
	if err != nil && len(err.Error()) > 600 {
		t.Errorf("json: %d characters", len(err.Error()))
	}
	st := task.Fields().ByName("task").Message().Fields().ByName("state")
	err = enumError(st, long)
	if err == nil || len(err.Error()) > 600 {
		t.Errorf("enumError: %v", err)
	}
}

// TestQueryErrors: the query path cuts a long enum value like the JSON path, and a
// refusal written for the caller keeps its words, gains the field name and loses the
// "transcode:" prefix, while a plain parse error is still wrapped.
func TestQueryErrors(t *testing.T) {
	md := (&taskv1.ListTasksRequest{}).ProtoReflect().Descriptor()
	get := Binding{Verb: "GET"}
	_, err := Bind(md, get, nil, url.Values{"states": {strings.Repeat("x", 5000)}}, nil)
	refusal(t, "long enum", err, "field states", "is not a value of State")
	if err != nil && len(err.Error()) > 600 {
		t.Errorf("long enum: %d characters", len(err.Error()))
	}
	_, err = Bind(md, get, nil, url.Values{"states": {"doing", "bogus"}}, nil)
	refusal(t, "enum", err, "field states", `"bogus" is not a value of State`)
	_, err = Bind(md, get, nil, url.Values{"depth": {"x"}}, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "transcode: field") {
		t.Errorf("scalar parse error: %v", err)
	}
}

// refusal checks an answer written for the caller: it names the field and the accepted
// fields and has no decoder prefix.
func refusal(t *testing.T, name string, err error, want ...string) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: want an error", name)
		return
	}
	got := err.Error()
	if strings.Contains(got, "proto:") || strings.Contains(got, "transcode:") {
		t.Errorf("%s: %q has a decoder prefix", name, got)
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s: %q does not say %q", name, got, w)
		}
	}
}

// TestUnknownField checks that a field the request does not have is refused with its
// name and the fields it has, through the MCP path (FromJSON) and the REST path (Bind).
func TestUnknownField(t *testing.T) {
	md := (&sourcev1.SearchRequest{}).ProtoReflect().Descriptor()
	_, err := FromJSON(md, []byte(`{"text":"x","state":"open"}`))
	refusal(t, "FromJSON", err, `"state"`, "text", "kinds")
	_, err = Bind(md, Binding{Verb: "POST", Body: "*"}, nil, nil, []byte(`{"text":"x","state":"open"}`))
	refusal(t, "Bind", err, `"state"`, "text", "kinds")
}

// TestOneofConflict checks that two fields of one oneof are refused, each named, with
// the fields of the oneof.
func TestOneofConflict(t *testing.T) {
	md := (&functionv1.AddRequest{}).ProtoReflect().Descriptor()
	_, err := FromJSON(md, []byte(`{"folder":"/x","fetch":{}}`))
	refusal(t, "FromJSON", err, "folder", "fetch", "exclude each other", "upload")
	if _, err := FromJSON(md, []byte(`{"folder":"/x"}`)); err != nil {
		t.Errorf("one field of the oneof: %v", err)
	}
	if _, err := FromJSON(md, []byte(`{"folder":"/x","fetch":null}`)); err != nil {
		t.Errorf("null is not set: %v", err)
	}
}

// TestNoArguments checks that an argument to a request with no fields says it takes none.
func TestNoArguments(t *testing.T) {
	md := (&basev1.GetInfoRequest{}).ProtoReflect().Descriptor()
	_, err := FromJSON(md, []byte(`{"limit":5}`))
	refusal(t, "FromJSON", err, `"limit"`, "takes no arguments")
}

// TestFieldPaths checks that an error names the field by its path from the request,
// through a nested message, a list item, a map value and a oneof in a list, with the
// keys as the caller wrote them (camelCase too), and the same path for an enum.
func TestFieldPaths(t *testing.T) {
	task := (&taskv1.UpdateTaskRequest{}).ProtoReflect().Descriptor()
	search := (&sourcev1.SearchResponse{}).ProtoReflect().Descriptor()
	decide := (&decidev1.DecideRequest{}).ProtoReflect().Descriptor()
	rule := (&annotations.HttpRule{}).ProtoReflect().Descriptor()
	for _, c := range []struct {
		name string
		md   protoreflect.MessageDescriptor
		body string
		want string
	}{
		{"nested message", task, `{"id":"x","task":{"titel":"a"}}`, `unknown field "task.titel"`},
		{"camelCase", task, `{"expectedVersion":"1","task":{"parentId":"p","bogusField":1}}`, `unknown field "task.bogusField"`},
		{"repeated message", search, `{"groups":[{"total":1,"hits":[{"repo":"r"},{"bogus":1}]}]}`, `unknown field "groups[0].hits[1].bogus"`},
		{"map value", decide, `{"questions":{"a":{"bogus":1}}}`, `unknown field "questions[\"a\"].bogus"`},
		{"oneof in a list", search, `{"groups":[{"hits":[{"repo":"r"},{"file":{},"symbol":{}}]}]}`, `fields groups[0].hits[1].file and groups[0].hits[1].symbol exclude each other`},
		{"enum in a nested message", task, `{"task":{"state":"nowhere"}}`, `field task.state: "nowhere" is not a value of State`},
		{"recursive type", rule, `{"get":"/a","additionalBindings":[{"additionalBindings":[{"bogus":1}]}]}`, `unknown field "additionalBindings[0].additionalBindings[0].bogus"`},
		{"enum in a list item", task, `{"task":{"labels":["a"],"state":["ready","nowhere"]}}`, `field task.state[1]`},
	} {
		_, err := FromJSON(c.md, []byte(c.body))
		refusal(t, c.name, err, c.want)
	}
}

// TestKeyOrderAndLength checks that with several bad keys the first in sorted order is
// named, and that an echoed key is cut to 64 characters with an ellipsis.
func TestKeyOrderAndLength(t *testing.T) {
	md := (&sourcev1.SearchRequest{}).ProtoReflect().Descriptor()
	for range 20 {
		_, err := FromJSON(md, []byte(`{"zeta":1,"mid":2,"alpha":3}`))
		refusal(t, "sorted", err, `unknown field "alpha"`)
		if err != nil && strings.Contains(err.Error(), "zeta") && !strings.Contains(err.Error(), "the fields are") {
			t.Errorf("named a later key: %v", err)
		}
	}
	long := strings.Repeat("k", 100)
	_, err := FromJSON(md, []byte(`{"`+long+`":1}`))
	refusal(t, "long key", err, strings.Repeat("k", 64)+"...")
	if err != nil && strings.Contains(err.Error(), strings.Repeat("k", 65)) {
		t.Errorf("key not cut: %v", err)
	}
}
