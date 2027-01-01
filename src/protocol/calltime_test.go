package protocol

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/internal/selectlimits"
)

// clockStub notes how long each call may take.
type clockStub struct {
	sourcev1.UnimplementedSourceServiceServer
	left chan time.Duration
}

func (s clockStub) note(ctx context.Context) {
	end, ok := ctx.Deadline()
	if !ok {
		s.left <- 0
		return
	}
	s.left <- time.Until(end)
}

func (s clockStub) RunQuery(ctx context.Context, _ *sourcev1.RunQueryRequest) (*sourcev1.RunQueryResponse, error) {
	s.note(ctx)
	return &sourcev1.RunQueryResponse{}, nil
}

func (s clockStub) ListRepositories(ctx context.Context, _ *sourcev1.ListRepositoriesRequest) (*sourcev1.ListRepositoriesResponse, error) {
	s.note(ctx)
	return &sourcev1.ListRepositoriesResponse{}, nil
}

// A query may take the longest timeout its caller can ask for, and every other call of the service keeps the usual time (#2188).
func TestTimeOfOneMethod(t *testing.T) {
	s := clockStub{left: make(chan time.Duration, 1)}
	src := Local{Name: "source", Desc: &sourcev1.SourceService_ServiceDesc, Impl: s, Times: selectlimits.CallTimes()}
	_, url := serveWith(t, Settings{}, Options{Local: []Local{src}})
	for _, c := range []struct {
		method, path, body string
		over, most         time.Duration
	}{
		{http.MethodPost, "/v1/source/query", `{"sql":"select 1"}`, selectlimits.MaxTime, selectlimits.MaxTime + 5*time.Second},
		{http.MethodGet, "/v1/source/repositories", "", DefaultTimeout / 2, DefaultTimeout},
	} {
		if code, body := do(t, c.method, url+c.path, c.body); code != http.StatusOK {
			t.Fatalf("%s: %d %s", c.path, code, body)
		}
		if left := <-s.left; left <= c.over || left > c.most {
			t.Errorf("%s may take %s, want over %s and at most %s", c.path, left, c.over, c.most)
		}
	}
}

// A time for a method that is not there, for a stream or of nothing is a mistake in the program, and the gateway says so at its start.
func TestTimeOfNoMethod(t *testing.T) {
	for name, d := range map[string]time.Duration{"RunQuerry": time.Minute, "StreamQuery": time.Minute, "RunQuery": 0} {
		src := Local{Name: "source", Desc: &sourcev1.SourceService_ServiceDesc, Impl: clockStub{}, Times: map[string]time.Duration{name: d}}
		g, err := New(t.Context(), Settings{}, Options{Version: "test", Logger: zerolog.Nop(), Local: []Local{src}})
		if err == nil {
			g.Close()
		}
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s with %s: %v, want an error that names it", name, d, err)
		}
	}
}
