package protocol

import (
	"net/http"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/protobuf/proto"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// BenchmarkOpenStream opens, reads the first message of and closes one rechecked stream of a
// signed-in person: the path that takes the openStreams lock twice, in add and in del. The
// parallel run has every worker open a stream of the same person, the worst case for the lock.
func BenchmarkOpenStream(b *testing.B) {
	var set Settings
	set.Limits.Streams = 1 << 20
	g, err := New(b.Context(), set, Options{
		Version: "test", Environment: "development", Logger: zerolog.Nop(),
		Identity:     Identity{Authorize: func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "p", nil }, Recheck: func(*Caller, *transcode.Rpc, proto.Message) error { return nil }},
		RecheckEvery: time.Hour,
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(g.Close)
	rpc := &transcode.Rpc{Backend: BaseBackend, Method: basev1.File_ahto_base_v1_base_proto.Services().ByName("BaseService").Methods().ByName("WatchStatus"), Bindings: []transcode.Binding{{Verb: http.MethodGet}}}
	ctx := WithCaller(b.Context(), &Caller{Loopback: true})
	one := func(b *testing.B) {
		s, err := g.Invoke(ctx, SurfaceREST, rpc, &basev1.WatchStatusRequest{})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := s.Recv(); err != nil {
			b.Fatal(err)
		}
		s.Close()
	}
	b.Run("serial", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			one(b)
		}
	})
	b.Run("parallel", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				one(b)
			}
		})
	})
}
