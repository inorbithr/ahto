package source

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// discard is a response writer that keeps nothing, so the benchmark counts the surface and
// not a recorder.
type discard struct {
	h    http.Header
	code int
}

func (d *discard) Header() http.Header         { return d.h }
func (d *discard) Write(b []byte) (int, error) { return len(b), nil }
func (d *discard) WriteHeader(code int)        { d.code = code }

// BenchmarkRawBlob is a GET of /raw/v1/<repo>/blob/<oid> through the gateway's router, with
// sign-in off and with sign-in on (an Authorize that allows the call).
func BenchmarkRawBlob(b *testing.B) {
	w := gittest.Init(b)
	gittest.Commit(b, w, "README.md", "# hello\n"+strings.Repeat("a line of text\n", 300), "init")
	gittest.Git(b, w, "tag", "v1")
	srv, repo := benchServer(b, w)
	oid := gittest.Git(b, w, "rev-parse", "HEAD:README.md")
	local, err := srv.Local()
	if err != nil {
		b.Fatal(err)
	}
	allow := func(*protocol.Caller, *transcode.Rpc, proto.Message) (string, error) { return "", nil }
	for _, mode := range []struct {
		name string
		auth protocol.Authorize
	}{{"signin_off", nil}, {"signin_on", allow}} {
		b.Run(mode.name, func(b *testing.B) {
			g, err := protocol.New(b.Context(), protocol.Settings{}, protocol.Options{Version: "bench", Logger: zerolog.Nop(),
				Local: []protocol.Local{local}, Surfaces: srv.Surfaces(), Identity: protocol.Identity{Authorize: mode.auth}})
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(g.Close)
			h := g.Router()
			req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, RawURL(repo, oid, ""), nil)
			req.RemoteAddr, req.Host = "127.0.0.1:4000", "127.0.0.1:8080"
			w := &discard{h: http.Header{}}
			b.ReportAllocs()
			for b.Loop() {
				clear(w.h)
				w.code = 0
				h.ServeHTTP(w, req)
				if w.code != 0 && w.code != http.StatusOK {
					b.Fatalf("status %d", w.code)
				}
			}
		})
	}
}
