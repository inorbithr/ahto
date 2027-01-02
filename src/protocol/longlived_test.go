package protocol

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// Every server stream named Watch*, Follow* or Tail* sets (ahto.options.v1.long_lived), so
// a new long-lived rpc cannot slip past protocol.limits.streams; StreamQuery and the other
// streams that end by themselves do not (RFC 0030).
func TestLongLivedStreamsMarked(t *testing.T) {
	var marked []string
	for _, rpc := range CatalogRpcs() {
		if !rpc.Streaming() {
			continue
		}
		name := string(rpc.Method.Name())
		named := strings.HasPrefix(name, "Watch") || strings.HasPrefix(name, "Follow") || strings.HasPrefix(name, "Tail")
		if named && !LongLived(rpc) {
			t.Errorf("%s is a stream named like a watch but does not set (ahto.options.v1.long_lived)", rpc.Method.FullName())
		}
		if LongLived(rpc) {
			marked = append(marked, name)
		}
	}
	for _, want := range []string{"WatchRun", "Run", "WatchSyncJobs"} {
		found := false
		for _, m := range marked {
			found = found || m == want
		}
		if !found {
			t.Errorf("%s is not long-lived; marked: %v", want, marked)
		}
	}
	for _, rpc := range CatalogRpcs() {
		if n := string(rpc.Method.Name()); n == "StreamQuery" && LongLived(rpc) {
			t.Errorf("StreamQuery ends by itself and must not count")
		}
	}
}

// blockStub holds its streams open until the caller goes away.
type blockStub struct {
	sourcev1.UnimplementedSourceServiceServer
}

func (blockStub) StreamQuery(_ *sourcev1.StreamQueryRequest, s grpc.ServerStreamingServer[sourcev1.StreamQueryResponse]) error {
	<-s.Context().Done()
	return nil
}

func (blockStub) WatchSyncJobs(_ *sourcev1.WatchSyncJobsRequest, s grpc.ServerStreamingServer[sourcev1.WatchSyncJobsResponse]) error {
	<-s.Context().Done()
	return nil
}

// With the limit full of long-lived streams, a short stream (StreamQuery, which a page
// fires many of) is not refused, and the next long-lived one is.
func TestOnlyLongLivedStreamsCount(t *testing.T) {
	const limit = 8
	src := Local{Name: "source", Desc: &sourcev1.SourceService_ServiceDesc, Impl: blockStub{}}
	_, url := serveWith(t, Settings{Limits: Limits{Streams: limit}}, Options{
		Local:    []Local{src},
		Identity: Identity{Authorize: func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "alice", nil }},
	})
	open := func(path string) (*http.Response, context.CancelFunc) {
		ctx, cancel := context.WithCancel(t.Context())
		req, _ := http.NewRequestWithContext(ctx, "GET", url+path, nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res, cancel
	}
	for range limit {
		res, cancel := open("/v1/source/sync-jobs/watch")
		defer func() { _ = res.Body.Close(); cancel() }()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("long-lived stream under the limit: %d", res.StatusCode)
		}
	}
	short, cancel := open("/v1/source/query/stream?sql=select+1")
	defer cancel()
	if short.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(short.Body)
		t.Fatalf("a short stream was refused with %d %s", short.StatusCode, body)
	}
	_ = short.Body.Close()
	ninth, cancel9 := open("/v1/source/sync-jobs/watch")
	defer cancel9()
	body, _ := io.ReadAll(ninth.Body)
	_ = ninth.Body.Close()
	if ninth.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(body), ReasonTooManyStreams) {
		t.Fatalf("ninth long-lived stream: %d %s", ninth.StatusCode, body)
	}
}
