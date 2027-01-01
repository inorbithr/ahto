package protocol

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// With sign-in on, a browser keeps an answer per everything that carries a session, also one it has to ask for again.
func TestImmutableVariesByTheSession(t *testing.T) {
	on := &Gateway{opts: Options{Authorize: func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "", nil }}}
	for g, want := range map[*Gateway][]string{on: {"Cookie", "Authorization", SessionHeader, PageHeader}, {}: nil} {
		for name, set := range map[string]func(http.Header){"immutable": g.SetImmutable, "no-cache": g.SetRevalidate} {
			h := http.Header{}
			set(h)
			if got := h.Values("Vary"); !slices.Equal(got, want) {
				t.Errorf("%s: Vary %v, want %v", name, got, want)
			}
			if got := h.Get("Cache-Control"); !strings.HasSuffix(got, name) || strings.HasPrefix(got, "private") != (g == on) {
				t.Errorf("Cache-Control %q, want one of %s, private with sign-in on", got, name)
			}
		}
	}
}
