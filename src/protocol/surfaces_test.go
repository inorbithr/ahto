package protocol

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"
	"github.com/pb33f/libopenapi"
	validator "github.com/pb33f/libopenapi-validator"
	"github.com/rs/zerolog"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"github.com/inorbithr/ahto/src/internal/testcert"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// listen runs the gateway the way "ahto serve" does, on a free loopback port, and
// returns the address. httptest speaks HTTP/1 only; gRPC and TLS need the real server.
func listen(t *testing.T, s Settings, o Options) (*Gateway, string) {
	t.Helper()
	o.Version, o.Environment, o.Logger = "test", "development", zerolog.Nop()
	ctx, cancel := context.WithCancel(context.Background())
	g, err := New(ctx, s, o)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	lis, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- ServeListener(ctx, g, lis) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
		g.Close()
	})
	return g, lis.Addr().String()
}

// find is a gRPC service that exists only in this test: test.v2.FindService with one
// rpc, Find, at GET /v1/find. Its request has a message in a message, so its query
// parameters have dots. The answer is the page size it was asked for.
func find(t *testing.T) Local {
	t.Helper()
	opts := &descriptorpb.MethodOptions{}
	proto.SetExtension(opts, annotations.E_Http, &annotations.HttpRule{Pattern: &annotations.HttpRule_Get{Get: "/v1/find"}})
	field := func(name string, n int32, kind descriptorpb.FieldDescriptorProto_Type, of string, list bool) *descriptorpb.FieldDescriptorProto {
		f := &descriptorpb.FieldDescriptorProto{
			Name: proto.String(name), Number: proto.Int32(n), JsonName: proto.String(name),
			Type: kind.Enum(), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		}
		if of != "" {
			f.TypeName = proto.String(of)
		}
		if list {
			f.Label = descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
		}
		return f
	}
	const str, num, msg = descriptorpb.FieldDescriptorProto_TYPE_STRING, descriptorpb.FieldDescriptorProto_TYPE_INT32, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name: proto.String("test/v2/find.proto"), Package: proto.String("test.v2"), Syntax: proto.String("proto3"),
		Dependency: []string{"google/api/annotations.proto"},
		MessageType: []*descriptorpb.DescriptorProto{
			{Name: proto.String("Page"), Field: []*descriptorpb.FieldDescriptorProto{field("size", 1, num, "", false)}},
			{Name: proto.String("Filter"), Field: []*descriptorpb.FieldDescriptorProto{field("kind", 1, str, "", false), field("page", 2, msg, ".test.v2.Page", false)}},
			{Name: proto.String("FindRequest"), Field: []*descriptorpb.FieldDescriptorProto{
				field("filter", 1, msg, ".test.v2.Filter", false), field("q", 2, str, "", false), field("tags", 3, str, "", true),
			}},
			{Name: proto.String("FindResponse"), Field: []*descriptorpb.FieldDescriptorProto{field("size", 1, num, "", false)}},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("FindService"), Method: []*descriptorpb.MethodDescriptorProto{{
			Name: proto.String("Find"), InputType: proto.String(".test.v2.FindRequest"), OutputType: proto.String(".test.v2.FindResponse"), Options: opts,
		}}}},
	}, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	files := new(protoregistry.Files)
	if err := files.RegisterFile(file); err != nil {
		t.Fatal(err)
	}
	in, out := file.Messages().ByName("FindRequest"), file.Messages().ByName("FindResponse")
	return Local{
		Name:  "find",
		Files: files,
		Impl:  struct{}{},
		Desc: &grpc.ServiceDesc{
			ServiceName: "test.v2.FindService",
			HandlerType: (*any)(nil),
			Metadata:    "test/v2/find.proto",
			Methods: []grpc.MethodDesc{{MethodName: "Find", Handler: func(_ any, _ context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
				req := dynamicpb.NewMessage(in)
				if err := dec(req); err != nil {
					return nil, err
				}
				filter := req.Get(in.Fields().ByName("filter")).Message()
				page := filter.Get(filter.Descriptor().Fields().ByName("page")).Message()
				res := dynamicpb.NewMessage(out)
				res.Set(out.Fields().ByName("size"), page.Get(page.Descriptor().Fields().ByName("size")))
				return res, nil
			}}},
		},
	}
}

// dial opens a WebSocket on an http URL of the test server, with the subprotocol when
// one is named and the header pairs, and closes it when the test ends.
func dial(ctx context.Context, t testing.TB, url, subprotocol string, header ...string) *websocket.Conn {
	t.Helper()
	opts := websocket.DialOptions{HTTPHeader: http.Header{}}
	for i := 0; i+1 < len(header); i += 2 {
		opts.HTTPHeader.Set(header[i], header[i+1])
	}
	if subprotocol != "" {
		opts.Subprotocols = []string{subprotocol}
	}
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http"), &opts) //nolint:bodyclose // the library closes it
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	if c.Subprotocol() != subprotocol {
		t.Fatalf("subprotocol %q, want %q", c.Subprotocol(), subprotocol)
	}
	return c
}

func TestWebSocket(t *testing.T) {
	_, url := serve(t, Settings{})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c := dial(ctx, t, url+"/ws", "")
	send := func(f Frame) {
		t.Helper()
		raw, _ := json.Marshal(f)
		if err := c.Write(ctx, websocket.MessageText, raw); err != nil {
			t.Fatal(err)
		}
	}
	recv := func() Frame {
		t.Helper()
		_, raw, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var f Frame
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	// until reads frames until one of the type comes.
	until := func(kind string) Frame {
		t.Helper()
		for {
			if f := recv(); f.Type == kind {
				return f
			}
		}
	}

	send(Frame{Type: FrameCall, ID: "1", Rpc: "base.Ping", Body: json.RawMessage(`{"message":"hi"}`)})
	if f := recv(); f.Type != FrameData || f.ID != "1" || !strings.Contains(string(f.Body), `"message":"hi"`) {
		t.Fatalf("unary data: %+v", f)
	}
	if f := recv(); f.Type != FrameEnd || f.ID != "1" {
		t.Fatalf("unary end: %+v", f)
	}

	// A stream sends as it goes; its id is taken while it runs; cancel ends it.
	send(Frame{Type: FrameCall, ID: "2", Rpc: "base.Watch", Body: json.RawMessage(`{"count":100,"interval_ms":20}`)})
	if f := recv(); f.Type != FrameData || !strings.Contains(string(f.Body), `"sequence":1`) {
		t.Fatalf("stream data: %+v", f)
	}
	send(Frame{Type: FrameCall, ID: "2", Rpc: "base.Ping"})
	if f := until(FrameError); f.Error == nil || f.Error.Code != "already_exists" {
		t.Fatalf("duplicate id: %+v", f)
	}
	send(Frame{Type: FrameCancel, ID: "2"})
	if f := until(FrameError); f.ID != "2" || f.Error == nil || f.Error.Code != "canceled" {
		t.Fatalf("cancel: %+v %+v", f, f.Error)
	}

	send(Frame{Type: FrameCall, ID: "3", Rpc: "no.Such"})
	if f := recv(); f.Type != FrameError || f.ID != "3" || f.Error.Code != "not_found" {
		t.Fatalf("unknown rpc: %+v", f)
	}
	send(Frame{Type: FrameCall, Rpc: "base.Ping"})
	if f := recv(); f.Type != FrameError || f.Error.Code != "invalid_argument" {
		t.Fatalf("no id: %+v", f)
	}
}

// certificate writes a self-signed certificate for 127.0.0.1 and returns the two file
// names and a pool that trusts it.
func certificate(t *testing.T) (certFile, keyFile string, pool *x509.CertPool) {
	t.Helper()
	c := testcert.NewCA(t, nil, testcert.Options{
		CommonName: "ahto test", KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPs: []net.IP{net.ParseIP("127.0.0.1")},
	})
	certFile, keyFile = c.WriteFiles(t, t.TempDir(), "cert")
	return certFile, keyFile, c.Pool()
}

func TestGRPC(t *testing.T) {
	// gRPC clients call the gateway's own port; protocol.rpcs holds there too.
	check := func(t *testing.T, addr string, creds credentials.TransportCredentials) {
		conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(creds))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		client := basev1.NewBaseServiceClient(conn)
		pong, err := client.Ping(ctx, &basev1.PingRequest{Message: "hi"})
		if err != nil || pong.GetMessage() != "hi" {
			t.Fatalf("ping: %v %v", pong, err)
		}
		stream, err := client.Watch(ctx, &basev1.WatchRequest{Count: 3, IntervalMs: 1})
		if err != nil {
			t.Fatal(err)
		}
		ticks := 0
		for {
			tick, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			ticks++
			if int(tick.GetSequence()) != ticks {
				t.Errorf("tick %d has the sequence %d", ticks, tick.GetSequence())
			}
		}
		if ticks != 3 {
			t.Errorf("ticks: %d", ticks)
		}
		if _, err := client.GetInfo(ctx, &basev1.GetInfoRequest{}); status.Code(err) != codes.Unimplemented {
			t.Errorf("a denied rpc: %v", err)
		}
		if err := conn.Invoke(ctx, "/no.Such/Method", &basev1.PingRequest{}, &basev1.PingResponse{}); status.Code(err) != codes.Unimplemented {
			t.Errorf("an unknown method: %v", err)
		}
	}
	deny := Policy{Deny: []string{"base.GetInfo"}}

	t.Run("h2c", func(t *testing.T) {
		_, addr := listen(t, Settings{Rpcs: deny}, Options{})
		check(t, addr, insecure.NewCredentials())
		// HTTP/1 clients still reach the same port.
		if code, body := do(t, "GET", "http://"+addr+"/v1/base/ping?message=one", ""); code != 200 || !strings.Contains(body, "one") {
			t.Errorf("rest next to grpc: %d %s", code, body)
		}
	})
	t.Run("tls", func(t *testing.T) {
		cert, key, pool := certificate(t)
		_, addr := listen(t, Settings{Rpcs: deny, TLS: TLS{CertFile: cert, KeyFile: key}}, Options{})
		check(t, addr, credentials.NewTLS(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}))
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}
		defer client.CloseIdleConnections()
		req, _ := http.NewRequestWithContext(t.Context(), "GET", "https://"+addr+"/v1/base/ping?message=tls", nil)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != 200 || !strings.Contains(string(body), "tls") {
			t.Errorf("https: %d %s", res.StatusCode, body)
		}
	})
	t.Run("off", func(t *testing.T) {
		off := false
		_, addr := listen(t, Settings{Surfaces: map[string]SurfaceSettings{SurfaceGRPC: {Enabled: &off}}}, Options{})
		conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		if _, err := basev1.NewBaseServiceClient(conn).Ping(t.Context(), &basev1.PingRequest{}); err == nil {
			t.Error("grpc answered while it is off")
		}
	})
	t.Run("settings", func(t *testing.T) {
		s := Settings{TLS: TLS{CertFile: "cert.pem"}}
		s.SetDefaults()
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "key_file") {
			t.Errorf("a certificate without a key: %v", err)
		}
	})
}

func TestGraphQL(t *testing.T) {
	_, url := serveWith(t, Settings{}, Options{Local: []Local{echo(t, "echo"), find(t)}})
	query := func(q string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"query": q})
		code, out := do(t, "POST", url+"/graphql", string(body))
		if code != 200 {
			t.Fatalf("%s: %d %s", q, code, out)
		}
		return out
	}
	for q, want := range map[string]string{
		`{ base_ping(message: "hi") { message } }`:                                           `"message":"hi"`,
		`mutation { echo_say(text: "x") { text } }`:                                          `"text":"echo: x"`,
		`{ find_find(filter: {kind: "a", page: {size: 7}}, tags: ["x"]) { size } }`:          `"size":7`,
		`mutation { base_watch(count: 2, interval_ms: 1) { items { sequence } truncated } }`: `"items":[{"sequence":1},{"sequence":2}],"truncated":false`,
		`{ __schema { queryType { name } mutationType { name } } }`:                          `"mutationType":{"name":"Mutation"},"queryType":{"name":"Query"}`,
		`mutation { echo_say(text: "fail") { text } }`:                                       `"extensions":{"code":"failed_precondition"}`,
		`{ echo_say(text: "x") { text } }`:                                                   `Cannot query field`,
	} {
		if out := query(q); !strings.Contains(out, want) {
			t.Errorf("%s: %s", q, out)
		}
	}
	// The text of a query has a largest size, its variables have that of the body.
	for n, want := range map[int]int{maxQuery: http.StatusOK, maxQuery + 1: http.StatusBadRequest} {
		q := "query($m: String) { base_ping(message: $m) { message } }"
		body, _ := json.Marshal(map[string]any{"query": q + strings.Repeat(" ", n-len(q)), "variables": map[string]string{"m": strings.Repeat("m", 100_000)}})
		if code, out := do(t, "POST", url+"/graphql", string(body)); code != want {
			t.Errorf("a query of %d bytes: %d %.200s", n, code, out)
		}
	}
	// A link cannot run a mutation.
	if code, body := do(t, "GET", url+"/graphql?query={base_ping{message}}", ""); code != 405 {
		t.Errorf("GET: %d %s", code, body)
	}
}

// mqttClient connects an MQTT 5 client to the gateway at url as id, with the header pairs
// on the upgrade, and returns how it writes a packet and reads the next one of the type kind.
func mqttClient(t testing.TB, url, id string, header ...string) (write func(packets.Packet), read func(kind byte) packets.Packet) {
	t.Helper()
	write, read, _ = mqttConnect(t, url, packets.ConnectParams{ProtocolName: []byte("MQTT"), Clean: true, Keepalive: 30, ClientIdentifier: id}, header...)
	return write, read
}

// mqttConnect is mqttClient with the whole CONNECT packet; cut ends the connection without a
// DISCONNECT.
func mqttConnect(t testing.TB, url string, params packets.ConnectParams, header ...string) (write func(packets.Packet), read func(kind byte) packets.Packet, cut func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	c := dial(ctx, t, url+"/mqtt", "mqtt", header...)
	// A client of a broker that never serves is the packet codec of this test.
	codec := mqtt.New(nil).NewClient(websocket.NetConn(ctx, c, websocket.MessageBinary), "test", "test", false)
	codec.Properties.ProtocolVersion = 5
	write = func(pk packets.Packet) {
		t.Helper()
		if err := codec.WritePacket(pk); err != nil {
			t.Fatal(err)
		}
	}
	read = func(kind byte) packets.Packet {
		t.Helper()
		var fh packets.FixedHeader
		if err := codec.ReadFixedHeader(&fh); err != nil {
			t.Fatal(err)
		}
		pk, err := codec.ReadPacket(&fh)
		if err != nil {
			t.Fatal(err)
		}
		if pk.FixedHeader.Type != kind {
			t.Fatalf("packet type %d, want %d: %+v", pk.FixedHeader.Type, kind, pk)
		}
		return pk
	}
	write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Connect}, Connect: params})
	ack := read(packets.Connack)
	if ack.ReasonCode != 0 {
		t.Fatalf("connack: %+v", ack)
	}
	// No client ID: the broker names the client with xid (third_party/xid, ADR 0015).
	if params.ClientIdentifier == "" && len(ack.Properties.AssignedClientID) != 20 {
		t.Fatalf("assigned client id: %+v", ack)
	}
	return write, read, func() { _ = c.CloseNow() }
}

// Nothing of one MQTT client reaches another: no answer, of any kind and on any topic, no last
// will, and no session, also under the same client id.
func TestMQTTClientsApart(t *testing.T) {
	_, url := serveWith(t, Settings{}, Options{Local: []Local{echo(t, "echo")}})
	all := func(write func(packets.Packet), read func(byte) packets.Packet) {
		t.Helper()
		write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Subscribe, Qos: 1}, PacketID: 1, Filters: packets.Subscriptions{{Filter: "#"}, {Filter: "rpc/+/reply"}, {Filter: "private/1"}}})
		read(packets.Suback)
	}
	ask := func(write func(packets.Packet), topic, body, reply string) {
		t.Helper()
		write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Publish}, TopicName: topic, Payload: []byte(body), Properties: packets.Properties{ResponseTopic: reply}})
	}
	// next asks a ping and reads up to its answer: whatever reached the client before shows.
	next := func(who string, write func(packets.Packet), read func(byte) packets.Packet) {
		t.Helper()
		ask(write, "rpc/base.Ping", `{"message":"`+who+`"}`, "mine/"+who)
		for {
			pk := read(packets.Publish)
			if pk.TopicName == "mine/"+who {
				return
			}
			t.Errorf("%s heard %s %s", who, pk.TopicName, pk.Payload)
		}
	}

	listen, hear := mqttClient(t, url, "listener")
	all(listen, hear)
	write, read := mqttClient(t, url, "asker")
	all(write, read)
	for _, c := range []struct {
		topic, body, reply string
		answers            int
	}{
		{"rpc/base.Ping", `{"message":"secret"}`, "", 1},
		{"rpc/base.Ping", `{"message":"secret"}`, "private/1", 1},
		{"rpc/base.Watch", `{"count":2,"interval_ms":1}`, "", 3},
		{"rpc/echo.Say", `{"text":"fail"}`, "", 1},
	} {
		ask(write, c.topic, c.body, c.reply)
		for range c.answers {
			read(packets.Publish)
		}
	}
	next("listener", listen, hear)

	// A last will is not sent.
	_, _, cut := mqttConnect(t, url, packets.ConnectParams{
		ProtocolName: []byte("MQTT"), Clean: true, Keepalive: 30, ClientIdentifier: "will",
		WillFlag: true, WillTopic: "rpc/base.Ping/reply", WillPayload: []byte(`{"message":"forged"}`),
	})
	cut()
	time.Sleep(200 * time.Millisecond)
	next("listener", listen, hear)

	// The same client id is another client: the first stays, and its subscriptions stay its own.
	twin, twinRead, _ := mqttConnect(t, url, packets.ConnectParams{ProtocolName: []byte("MQTT"), Keepalive: 30, ClientIdentifier: "asker"})
	next("asker", write, read)
	all(twin, twinRead)
	next("twin", twin, twinRead)
}

func TestMQTT(t *testing.T) {
	_, url := serveWith(t, Settings{}, Options{Local: []Local{echo(t, "echo")}})
	write, read := mqttClient(t, url, "")
	state := func(pk packets.Packet) string {
		for _, u := range pk.Properties.User {
			if u.Key == "status" {
				return u.Val
			}
		}
		return ""
	}
	publish := func(topic, body, reply, correlation string) {
		t.Helper()
		write(packets.Packet{
			FixedHeader: packets.FixedHeader{Type: packets.Publish}, TopicName: topic, Payload: []byte(body),
			Properties: packets.Properties{ResponseTopic: reply, CorrelationData: []byte(correlation)},
		})
	}

	// The client hears every topic, so a request handed to subscribers would show.
	write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Subscribe, Qos: 1}, PacketID: 1, Filters: packets.Subscriptions{{Filter: "#"}}})
	read(packets.Suback)

	publish("rpc/base.Ping", `{"message":"hi"}`, "replies/1", "c1")
	if pk := read(packets.Publish); pk.TopicName != "replies/1" || !strings.Contains(string(pk.Payload), `"message":"hi"`) ||
		string(pk.Properties.CorrelationData) != "c1" || state(pk) != "ok" || pk.Properties.ContentType != "application/json" {
		t.Errorf("unary: %s %s %+v", pk.TopicName, pk.Payload, pk.Properties)
	}

	publish("rpc/echo.Say", `{"text":"fail"}`, "", "")
	if pk := read(packets.Publish); pk.TopicName != "rpc/echo.Say/error" || state(pk) != "error" || !strings.Contains(string(pk.Payload), `"code":"failed_precondition"`) {
		t.Errorf("failure: %s %s", pk.TopicName, pk.Payload)
	}
	publish("rpc/no.Such", `{}`, "", "")
	if pk := read(packets.Publish); pk.TopicName != "rpc/no.Such/error" || !strings.Contains(string(pk.Payload), `"code":"not_found"`) {
		t.Errorf("unknown rpc: %s %s", pk.TopicName, pk.Payload)
	}

	publish("rpc/base.Watch", `{"count":2,"interval_ms":1}`, "replies/2", "c2")
	var got []string
	for range 3 {
		pk := read(packets.Publish)
		got = append(got, pk.TopicName+" "+state(pk)+" "+string(pk.Properties.CorrelationData))
		if state(pk) == "end" && string(pk.Payload) != `{"truncated":false}` {
			t.Errorf("end: %s", pk.Payload)
		}
	}
	if want := []string{"replies/2 data c2", "replies/2 data c2", "replies/2 end c2"}; !slices.Equal(got, want) {
		t.Errorf("stream: %v", got)
	}

	// A client writes requests only: this is dropped, and the next answer is the ping's.
	publish("replies/1", `{"forged":true}`, "", "")
	publish("rpc/base.Ping", `{"message":"after"}`, "", "")
	if pk := read(packets.Publish); pk.TopicName != "rpc/base.Ping/reply" || !strings.Contains(string(pk.Payload), "after") {
		t.Errorf("after a refused write: %s %s", pk.TopicName, pk.Payload)
	}
}

// TestMQTTWriteGate: an MQTT call carries the caller of the upgrade request, so with identity
// off the write token is checked as on REST and WebSocket: a write without the Ahto-Write
// header is refused, with it the write runs, and a read needs no header.
func TestMQTTWriteGate(t *testing.T) {
	const token = "mqtt-write-token"
	_, url := serveWith(t, Settings{WriteToken: token}, Options{Local: []Local{echo(t, "echo")}})
	publish := func(header []string, topic, body string) packets.Packet {
		t.Helper()
		write, read := mqttClient(t, url, "", header...)
		write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Subscribe, Qos: 1}, PacketID: 1, Filters: packets.Subscriptions{{Filter: "rpc/#"}}})
		read(packets.Suback)
		write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Publish}, TopicName: topic, Payload: []byte(body)})
		return read(packets.Publish)
	}
	if pk := publish(nil, "rpc/echo.Say", `{"text":"x"}`); pk.TopicName != "rpc/echo.Say/error" || !strings.Contains(string(pk.Payload), `"code":"permission_denied"`) {
		t.Errorf("write without the header: %s %s", pk.TopicName, pk.Payload)
	}
	if pk := publish([]string{WriteHeader, "wrong"}, "rpc/echo.Say", `{"text":"x"}`); !strings.Contains(string(pk.Payload), `"code":"permission_denied"`) {
		t.Errorf("write with a wrong header: %s %s", pk.TopicName, pk.Payload)
	}
	if pk := publish([]string{WriteHeader, token}, "rpc/echo.Say", `{"text":"x"}`); pk.TopicName != "rpc/echo.Say/reply" || !strings.Contains(string(pk.Payload), "echo: x") {
		t.Errorf("write with the header: %s %s", pk.TopicName, pk.Payload)
	}
	if pk := publish(nil, "rpc/base.Ping", `{"message":"hi"}`); !strings.Contains(string(pk.Payload), `"message":"hi"`) {
		t.Errorf("read without the header: %s %s", pk.TopicName, pk.Payload)
	}
}

// A connection that is not the handler's own (no caller of an upgrade request) is refused
// a publish, never run with no caller.
func TestMQTTPublishFailsClosed(t *testing.T) {
	g, _ := serveWith(t, Settings{WriteToken: "tok"}, Options{Local: []Local{echo(t, "echo")}})
	h := &mqttHook{g: g}
	pk := packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Publish}, TopicName: MQTTTopic + "echo.Say", Payload: []byte(`{"text":"x"}`)}
	for name, conn := range map[string]net.Conn{"plain": &net.TCPConn{}, "no caller": visitConn{}} {
		cl := &mqtt.Client{}
		cl.Net.Conn = conn
		if _, err := h.OnPublish(cl, pk); !errors.Is(err, packets.ErrRejectPacket) {
			t.Errorf("%s: err = %v, want ErrRejectPacket", name, err)
		}
	}
}

func TestMQTTStreamLimit(t *testing.T) {
	_, url := serve(t, Settings{Streams: Streams{MaxItems: 2}})
	write, read := mqttClient(t, url, "limit")
	write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Subscribe, Qos: 1}, PacketID: 1, Filters: packets.Subscriptions{{Filter: "rpc/base.Watch/end"}}})
	read(packets.Suback)
	write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Publish}, TopicName: "rpc/base.Watch", Payload: []byte(`{"count":50,"interval_ms":1}`)})
	if pk := read(packets.Publish); string(pk.Payload) != `{"truncated":true,"reason":"max_items"}` {
		t.Errorf("end: %s %s", pk.TopicName, pk.Payload)
	}
}

// TestMQTTAuthorize proves MQTT takes the gateway's one path through Identity.Authorize:
// a call, unary or stream, is decided with no Caller, as a remote one without a session,
// and a refusal is the error answer and never reaches the backend.
func TestMQTTAuthorize(t *testing.T) {
	var (
		mu    sync.Mutex
		calls []string
	)
	_, url := serveWith(t, Settings{}, Options{Identity: Identity{Authorize: func(c *Caller, rpc *transcode.Rpc, _ proto.Message) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, fmt.Sprintf("%s %t", rpc.Short, c != nil))
		return "", status.Error(codes.Unauthenticated, "no session")
	}}})
	write, read := mqttClient(t, url, "remote")
	write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Subscribe, Qos: 1}, PacketID: 1, Filters: packets.Subscriptions{{Filter: "#"}}})
	read(packets.Suback)
	for _, rpc := range []string{"base.Ping", "base.Watch"} {
		write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Publish}, TopicName: MQTTTopic + rpc, Payload: []byte(`{}`)})
		if pk := read(packets.Publish); pk.TopicName != MQTTTopic+rpc+"/error" || !strings.Contains(string(pk.Payload), `"code":"unauthenticated"`) {
			t.Errorf("%s: %s %s", rpc, pk.TopicName, pk.Payload)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"base.Ping true", "base.Watch true"}; !slices.Equal(calls, want) {
		t.Errorf("authorized %v, want %v", calls, want)
	}
}

func TestNestedQuery(t *testing.T) {
	// A message in a message is a dotted query parameter, in the document and on the wire.
	_, url := serveWith(t, Settings{}, Options{Local: []Local{find(t)}})
	if code, body := do(t, "GET", url+"/v1/find?filter.page.size=5&filter.kind=a&q=x&tags=1&tags=2", ""); code != 200 || !strings.Contains(body, `"size":5`) {
		t.Fatalf("rest: %d %s", code, body)
	}
	code, body := do(t, "GET", url+"/openapi.json", "")
	var doc struct {
		Paths map[string]map[string]struct{ Parameters []struct{ Name, In string } }
	}
	if err := json.Unmarshal([]byte(body), &doc); code != 200 || err != nil {
		t.Fatalf("document: %d %v", code, err)
	}
	var names []string
	for _, p := range doc.Paths["/v1/find"]["get"].Parameters {
		if p.In == "query" {
			names = append(names, p.Name)
		}
	}
	slices.Sort(names)
	if got := strings.Join(names, " "); got != "filter.kind filter.page.size q tags" {
		t.Errorf("query parameters: %s", got)
	}
}

func TestCatalogEdges(t *testing.T) {
	// A program replaces a built-in surface by its name.
	mine := NewSurface(SurfaceGraphQL, "/graphql", func(*Gateway) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "mine") })
	})
	g, url := serveWith(t, Settings{}, Options{Surfaces: []Surface{mine}})
	count := 0
	for _, m := range g.Surfaces() {
		if m.Name() == SurfaceGraphQL {
			count++
		}
	}
	if code, body := do(t, "GET", url+"/graphql", ""); count != 1 || code != 200 || body != "mine" {
		t.Errorf("a replaced surface: %d mounts, %d %s", count, code, body)
	}

	// One gRPC service is served once in a process: a second copy under another
	// backend name is refused when the gateway is built.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := New(ctx, Settings{}, Options{Logger: zerolog.Nop(), Local: []Local{echo(t, "one"), echo(t, "two")}})
	if err == nil || !strings.Contains(err.Error(), "already serves test.v1.EchoService") {
		t.Errorf("the same service twice: %v", err)
	}
	if _, err := New(ctx, Settings{}, Options{Logger: zerolog.Nop(), Local: []Local{echo(t, "one"), find(t), echo(t, "one")}}); err == nil || !strings.Contains(err.Error(), "taken") {
		t.Errorf("the same backend name twice: %v", err)
	}
}

func TestOpenAPIValid(t *testing.T) {
	// The document passes the OpenAPI 3.1 schema, with every kind of rpc in it: GET
	// and POST, a stream, and nested query parameters.
	_, url := serveWith(t, Settings{}, Options{Local: []Local{echo(t, "echo"), find(t)}})
	code, body := do(t, "GET", url+"/openapi.json", "")
	if code != 200 {
		t.Fatalf("document: %d", code)
	}
	doc, err := libopenapi.NewDocument([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if v := doc.GetVersion(); !strings.HasPrefix(v, "3.1") {
		t.Errorf("version: %s", v)
	}
	check, errs := validator.NewValidator(doc)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if ok, problems := check.ValidateDocument(); !ok {
		for _, p := range problems {
			t.Errorf("%s: %s", p.Message, p.Reason)
			for _, e := range p.SchemaValidationErrors {
				t.Errorf("  %s", e.Reason)
			}
		}
	}
	// The validator does refuse a document that breaks the schema.
	bad, err := libopenapi.NewDocument([]byte(`{"openapi":"3.1.0","info":{"title":1},"paths":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	if refuse, errs := validator.NewValidator(bad); len(errs) == 0 {
		if ok, _ := refuse.ValidateDocument(); ok {
			t.Error("a broken document passed")
		}
	}
}

// With Identity.Authorize set, a surface that does not say how it authorizes is not served: it
// answers 403 for everyone, while the same surface is served when sign-in is off.
func TestMountRefusesUnauthorizedSurface(t *testing.T) {
	plain := NewSurface("plain", "/plain/", func(*Gateway) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "plain-answer") })
	})
	allow := func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "", nil }

	_, off := serveWith(t, Settings{}, Options{Surfaces: []Surface{plain}})
	if code, body := do(t, "GET", off+"/plain/x", ""); code != http.StatusOK || body != "plain-answer" {
		t.Errorf("sign-in off: %d %s", code, body)
	}
	_, on := serveWith(t, Settings{}, Options{Surfaces: []Surface{plain}, Identity: Identity{Authorize: allow}})
	if code, body := do(t, "GET", on+"/plain/x", ""); code != http.StatusForbidden || strings.Contains(body, "plain-answer") {
		t.Errorf("sign-in on: %d %s", code, body)
	}
	// The built-in surfaces still answer, and so does the document and the health check.
	for _, p := range []string{"/healthz", "/openapi.json", "/v1/base/ping"} {
		if code, _ := do(t, "GET", on+p, ""); code != http.StatusOK {
			t.Errorf("GET %s with sign-in on: %d", p, code)
		}
	}
}

// TestGraphQLAnswerSize: what a request writes has a size, however it comes to be large. Not parallel: it lowers the sizes.
func TestGraphQLAnswerSize(t *testing.T) {
	most, room := maxWritten, maxGraphQL
	maxWritten, maxGraphQL = 100_000, 150_000
	t.Cleanup(func() { maxWritten, maxGraphQL = most, room })
	_, url := serveWith(t, Settings{}, Options{Local: []Local{echo(t, "echo"), find(t)}})
	names := func(n int, field string) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "a%d: %s ", i, field)
		}
		return b.String()
	}
	deep := "name"
	for range 6 {
		deep = "name fields { type { " + deep + " } }"
	}
	text := strings.Repeat("m", 20_000)
	for name, c := range map[string]struct{ query, want string }{
		"one name":             {"query($m: String) { base_ping(message: $m) { " + names(1, "message") + "} }", `"a0":"mmm`},
		"many names":           {"query($m: String) { base_ping(message: $m) { " + names(8, "message") + "} }", "too large"},
		"one argument, often":  {"query($m: String) { " + names(5, "base_ping(message: $m) { __typename }") + "}", "too large together"},
		"many calls":           {"{ " + names(MaxBatch+1, "base_ping { message }") + "}", "a request makes at most 50 calls"},
		"the schema":           {"{ __schema { queryType { name fields { name } } } }", `"name":"base_ping"`},
		"the schema, often":    {"{ " + names(200, "__schema { ...S }") + "} fragment S on __Schema { types { name kind } }", "too large"},
		"the schema, deep":     {"{ __schema { types { " + deep + " } } }", "too large"},
		"many skipped, a list": {"{ __schema { types { kind " + names(2000, "name @skip(if: true)") + "} } }", "too large"},
	} {
		body, _ := json.Marshal(map[string]any{"query": c.query, "variables": map[string]string{"m": text}})
		start := time.Now()
		code, out := do(t, "POST", url+"/graphql", string(body))
		if code != http.StatusOK || !strings.Contains(out, c.want) || len(out) > 200_000 || (c.want == "too large") != strings.Contains(out, `{"data":null,"errors":[{"message":"the answer of this request is too large;`) {
			t.Errorf("%s: %d, %d bytes: %.300s", name, code, len(out), out)
		}
		t.Logf("%s: %d bytes in %v", name, len(out), time.Since(start))
	}
}

// TestGraphQLEndsClean: a request that is ended for its size leaves nothing running. Not parallel: it counts goroutines and
// lowers the size.
func TestGraphQLEndsClean(t *testing.T) {
	most := maxWritten
	maxWritten = 10_000
	t.Cleanup(func() { maxWritten = most })
	_, url := serve(t, Settings{})
	ask := func() {
		body, _ := json.Marshal(map[string]string{"query": "{ __schema { types { name fields { name type { name fields { name } } } } } }"})
		if _, out := do(t, "POST", url+"/graphql", string(body)); !strings.Contains(out, "too large") {
			t.Fatalf("%.300s", out)
		}
	}
	for range 20 {
		ask()
	}
	before := runtime.NumGoroutine()
	for range 500 {
		ask()
	}
	after := runtime.NumGoroutine()
	for range 50 { // the last ones may still end
		if after <= before+5 {
			break
		}
		time.Sleep(20 * time.Millisecond)
		after = runtime.NumGoroutine()
	}
	t.Logf("%d goroutines before, %d after 500 requests", before, after)
	if after > before+5 {
		t.Errorf("%d goroutines before, %d after 500 requests", before, after)
	}
}
