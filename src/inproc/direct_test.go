package inproc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	testpb "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// service answers by what the request's payload says, and reports what its handler saw.
type service struct {
	testpb.UnimplementedTestServiceServer
}

type leakKey struct{}

func (service) UnaryCall(ctx context.Context, in *testpb.SimpleRequest) (*testpb.SimpleResponse, error) {
	if s := in.GetResponseStatus(); s != nil {
		return nil, status.Error(codes.Code(s.GetCode()), s.GetMessage())
	}
	switch string(in.GetPayload().GetBody()) {
	case "wait":
		<-ctx.Done()
		return nil, ctx.Err()
	case "plain":
		return nil, errors.New("boom")
	case "header":
		if err := grpc.SetHeader(ctx, metadata.Pairs("x-set", "1")); err != nil {
			return nil, err
		}
		if err := grpc.SendHeader(ctx, metadata.Pairs("x-sent", "2")); err != nil {
			return nil, err
		}
		if err := grpc.SetHeader(ctx, metadata.Pairs("x-late", "3")); err == nil {
			return nil, errors.New("a header set after SendHeader went through")
		}
		if err := grpc.SetTrailer(ctx, metadata.Pairs("x-trailer", "4")); err != nil {
			return nil, err
		}
	}
	md, _ := metadata.FromIncomingContext(ctx)
	method, _ := grpc.Method(ctx)
	seen := []string{"method=" + method}
	for k, v := range md {
		seen = append(seen, k+"="+strings.Join(v, ","))
	}
	if ctx.Value(leakKey{}) != nil {
		seen = append(seen, "leaked a ctx value")
	}
	if _, ok := ctx.Deadline(); ok {
		seen = append(seen, "deadline")
	}
	slices.Sort(seen)
	return &testpb.SimpleResponse{
		Payload:  &testpb.Payload{Body: append(in.GetPayload().GetBody(), make([]byte, in.GetResponseSize())...)},
		Username: strings.Join(seen, "\n"),
	}, nil
}

func (service) StreamingOutputCall(in *testpb.StreamingOutputCallRequest, stream testpb.TestService_StreamingOutputCallServer) error {
	for range 3 {
		if err := stream.Send(&testpb.StreamingOutputCallResponse{Payload: in.GetPayload()}); err != nil {
			return err
		}
	}
	return nil
}

// intercepted marks every answer, so a test sees that the interceptor ran.
func intercepted(mark string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		if r, ok := resp.(*testpb.SimpleResponse); ok && r != nil {
			r.OauthScope += mark + ":" + info.FullMethod + ";"
		}
		return resp, err
	}
}

func pipe(t testing.TB, opts ...Option) *Pipe {
	t.Helper()
	p, err := New(append([]Option{ChainUnaryInterceptor(intercepted("a"), intercepted("b"))}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	testpb.RegisterTestServiceServer(p, service{})
	p.Serve()
	t.Cleanup(p.Close)
	return p
}

// result is everything a caller can see of one unary call.
type result struct {
	reply           *testpb.SimpleResponse
	code            codes.Code
	msg             string
	header, trailer metadata.MD
}

func call(ctx context.Context, conn grpc.ClientConnInterface, req *testpb.SimpleRequest, opts ...grpc.CallOption) result {
	var r result
	opts = append(opts, grpc.Header(&r.header), grpc.Trailer(&r.trailer))
	reply := new(testpb.SimpleResponse)
	err := conn.Invoke(ctx, testpb.TestService_UnaryCall_FullMethodName, req, reply, opts...)
	if err == nil {
		r.reply = reply
	}
	st := status.Convert(err)
	r.code, r.msg = st.Code(), st.Message()
	return r
}

func body(s string) *testpb.Payload { return &testpb.Payload{Body: []byte(s)} }

// TestDirectMatchesBufconn runs each call over Conn and over Direct: the caller and the
// handler must see the same.
func TestDirectMatchesBufconn(t *testing.T) {
	p := pipe(t, MaxRecvMsgSize(64<<10))
	type tc struct {
		name string
		ctx  func() (context.Context, context.CancelFunc)
		req  *testpb.SimpleRequest
		opts []grpc.CallOption
		want codes.Code
		// codeOnly skips the message comparison. A deadline that expires while the call is
		// in flight is raced by the transport: bufconn reports either "context deadline
		// exceeded" or "stream terminated by RST_STREAM ...", the code is the same.
		codeOnly bool
	}
	bg := func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }
	cases := []tc{
		{name: "reply", ctx: bg, req: &testpb.SimpleRequest{Payload: body("hello")}},
		{name: "status error", ctx: bg, req: &testpb.SimpleRequest{ResponseStatus: &testpb.EchoStatus{Code: int32(codes.NotFound), Message: "no such symbol"}}, want: codes.NotFound},
		{name: "plain error", ctx: bg, req: &testpb.SimpleRequest{Payload: body("plain")}, want: codes.Unknown},
		{name: "metadata", ctx: func() (context.Context, context.CancelFunc) {
			ctx := metadata.AppendToOutgoingContext(context.Background(), "x-person", "ann", "X-Client", "cli", "x-raw-bin", "\x00\x01", "user-agent", "mine", "grpc-timeout", "1S")
			ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("x-external", "must not pass"))
			ctx = context.WithValue(ctx, leakKey{}, true)
			return context.WithTimeout(ctx, time.Minute)
		}, req: &testpb.SimpleRequest{Payload: body("hello")}},
		{name: "header and trailer", ctx: bg, req: &testpb.SimpleRequest{Payload: body("header")}},
		{name: "deadline expires", ctx: func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 30*time.Millisecond)
		}, req: &testpb.SimpleRequest{Payload: body("wait")}, want: codes.DeadlineExceeded, codeOnly: true},
		{name: "deadline already passed", ctx: func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		}, req: &testpb.SimpleRequest{Payload: body("hello")}, want: codes.DeadlineExceeded},
		{name: "canceled before", ctx: func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, cancel
		}, req: &testpb.SimpleRequest{Payload: body("hello")}, want: codes.Canceled},
		{name: "canceled during", ctx: func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(30*time.Millisecond, cancel)
			return ctx, cancel
		}, req: &testpb.SimpleRequest{Payload: body("wait")}, want: codes.Canceled},
		{name: "request over the server limit", ctx: bg, req: &testpb.SimpleRequest{Payload: body(strings.Repeat("x", 70<<10))}, want: codes.ResourceExhausted},
		{name: "reply over the client limit", ctx: bg, req: &testpb.SimpleRequest{ResponseSize: 5 << 20}, want: codes.ResourceExhausted},
		{name: "reply under a raised client limit", ctx: bg, req: &testpb.SimpleRequest{ResponseSize: 5 << 20}, opts: []grpc.CallOption{grpc.MaxCallRecvMsgSize(8 << 20)}},
		{name: "request over the client send limit", ctx: bg, req: &testpb.SimpleRequest{Payload: body("hello")}, opts: []grpc.CallOption{grpc.MaxCallSendMsgSize(4)}, want: codes.ResourceExhausted},
		{name: "invalid metadata", ctx: func() (context.Context, context.CancelFunc) {
			return context.WithCancel(metadata.NewOutgoingContext(context.Background(), metadata.MD{"bad key": {"v"}}))
		}, req: &testpb.SimpleRequest{Payload: body("hello")}, want: codes.Internal},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got [2]result
			for i, conn := range []grpc.ClientConnInterface{p.Conn, p.Direct} {
				ctx, cancel := c.ctx()
				got[i] = call(ctx, conn, c.req, c.opts...)
				cancel()
			}
			viaConn, viaDirect := got[0], got[1]
			if viaConn.code != c.want {
				t.Fatalf("over bufconn: %v %q, want %v", viaConn.code, viaConn.msg, c.want)
			}
			if viaDirect.code != viaConn.code || (!c.codeOnly && viaDirect.msg != viaConn.msg) {
				t.Errorf("status: direct %v %q, bufconn %v %q", viaDirect.code, viaDirect.msg, viaConn.code, viaConn.msg)
			}
			if !proto.Equal(viaDirect.reply, viaConn.reply) {
				t.Errorf("reply:\ndirect  %v\nbufconn %v", brief(viaDirect.reply), brief(viaConn.reply))
			}
			if c.want == codes.OK {
				if !mdEqual(viaDirect.header, viaConn.header) {
					t.Errorf("header: direct %v, bufconn %v", viaDirect.header, viaConn.header)
				}
				if !mdEqual(viaDirect.trailer, viaConn.trailer) {
					t.Errorf("trailer: direct %v, bufconn %v", viaDirect.trailer, viaConn.trailer)
				}
			}
		})
	}
	t.Run("handler sees", func(t *testing.T) {
		ctx := metadata.AppendToOutgoingContext(context.Background(), "x-person", "ann")
		ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("x-external", "must not pass"))
		r := call(context.WithValue(ctx, leakKey{}, true), p.Direct, &testpb.SimpleRequest{Payload: body("hello")})
		for _, want := range []string{"method=/grpc.testing.TestService/UnaryCall", "x-person=ann", ":authority=in-process"} {
			if !strings.Contains(r.reply.GetUsername(), want) {
				t.Errorf("the handler saw %q, want %q in it", r.reply.GetUsername(), want)
			}
		}
		for _, leak := range []string{"x-external", "leaked", "deadline"} {
			if strings.Contains(r.reply.GetUsername(), leak) {
				t.Errorf("the handler saw %q of the caller's ctx: %q", leak, r.reply.GetUsername())
			}
		}
		if got := r.reply.GetOauthScope(); got != "b:/grpc.testing.TestService/UnaryCall;a:/grpc.testing.TestService/UnaryCall;" {
			t.Errorf("the interceptors ran as %q", got)
		}
	})
	t.Run("header metadata", func(t *testing.T) {
		r := call(context.Background(), p.Direct, &testpb.SimpleRequest{Payload: body("header")})
		if r.header.Get("x-set") == nil || r.header.Get("x-sent") == nil || r.header.Get("x-late") != nil || r.trailer.Get("x-trailer") == nil {
			t.Errorf("header %v, trailer %v", r.header, r.trailer)
		}
	})
}

// TestDirectFallsThrough checks what Direct sends to Conn: streams, methods it does not
// know, and calls after Close.
func TestDirectFallsThrough(t *testing.T) {
	p := pipe(t)
	client := testpb.NewTestServiceClient(p.Direct)
	stream, err := client.StreamingOutputCall(context.Background(), &testpb.StreamingOutputCallRequest{Payload: body("s")})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for {
		_, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		n++
	}
	if n != 3 {
		t.Errorf("the stream sent %d answers, want 3", n)
	}

	for _, method := range []string{"/grpc.testing.TestService/Nope", "/grpc.testing.Nope/UnaryCall", "malformed"} {
		var errs [2]error
		for i, conn := range []grpc.ClientConnInterface{p.Conn, p.Direct} {
			errs[i] = conn.Invoke(context.Background(), method, &testpb.SimpleRequest{}, new(testpb.SimpleResponse))
		}
		if fmt.Sprint(errs[0]) != fmt.Sprint(errs[1]) || status.Code(errs[0]) == codes.OK {
			t.Errorf("%s: direct %v, bufconn %v", method, errs[1], errs[0])
		}
	}

	p.Close()
	var errs [2]error
	for i, conn := range []grpc.ClientConnInterface{p.Conn, p.Direct} {
		errs[i] = conn.Invoke(context.Background(), testpb.TestService_UnaryCall_FullMethodName, &testpb.SimpleRequest{}, new(testpb.SimpleResponse))
	}
	if fmt.Sprint(errs[0]) != fmt.Sprint(errs[1]) || status.Code(errs[1]) != codes.Canceled {
		t.Errorf("after Close: direct %v, bufconn %v", errs[1], errs[0])
	}
}

// TestDirectCopies checks that neither side shares the other's message.
func TestDirectCopies(t *testing.T) {
	p := pipe(t)
	req := &testpb.SimpleRequest{Payload: body("hello")}
	r := call(context.Background(), p.Direct, req)
	r.reply.Payload.Body[0] = 'j'
	if string(req.GetPayload().GetBody()) != "hello" {
		t.Errorf("the reply shares the request's bytes: %q", req.GetPayload().GetBody())
	}
}

func brief(r *testpb.SimpleResponse) string {
	if r == nil {
		return "<nil>"
	}
	return fmt.Sprintf("payload %d bytes, username %q, scope %q", len(r.GetPayload().GetBody()), r.GetUsername(), r.GetOauthScope())
}

func mdEqual(a, b metadata.MD) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !slices.Equal(v, b[k]) {
			return false
		}
	}
	return true
}

// BenchmarkDirect compares one unary call over bufconn and over Direct, and prices the
// encode and decode Direct keeps instead of sharing the messages.
func BenchmarkDirect(b *testing.B) {
	p := pipe(b)
	for _, size := range []int{64, 9 << 10} {
		req := &testpb.SimpleRequest{Payload: body("hello"), ResponseSize: int32(size)}
		for _, path := range []struct {
			name string
			conn grpc.ClientConnInterface
		}{{"bufconn", p.Conn}, {"direct", p.Direct}} {
			b.Run(fmt.Sprintf("%s/%dB", path.name, size), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if r := call(context.Background(), path.conn, req); r.code != codes.OK {
						b.Fatal(r.msg)
					}
				}
			})
		}
		b.Run(fmt.Sprintf("copy/%dB", size), func(b *testing.B) {
			reply := &testpb.SimpleResponse{Payload: &testpb.Payload{Body: make([]byte, size)}, Username: strings.Repeat("u", 64)}
			b.ReportAllocs()
			for b.Loop() {
				for _, m := range []proto.Message{req, reply} {
					raw, err := proto.Marshal(m)
					if err != nil {
						b.Fatal(err)
					}
					if err := proto.Unmarshal(raw, m.ProtoReflect().New().Interface()); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
