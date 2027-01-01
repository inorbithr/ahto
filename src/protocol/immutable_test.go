package protocol

import (
	"net/http"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// With sign-in on, a browser keeps an answer that never changes per everything that carries a session.
func TestImmutableVariesByTheSession(t *testing.T) {
	on := &Gateway{opts: Options{Authorize: func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "", nil }}}
	for g, want := range map[*Gateway][]string{on: {"Cookie", "Authorization", SessionHeader, PageHeader}, {}: nil} {
		h := http.Header{}
		g.SetImmutable(h)
		if got := h.Values("Vary"); !slices.Equal(got, want) {
			t.Errorf("Vary %v, want %v", got, want)
		}
	}
}
