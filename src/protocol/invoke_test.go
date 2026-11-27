package protocol

import (
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
)

// TestCallEventLevel: a canceled call (a closed tab ends a watch, Ctrl-C ends them all) is
// info like an answered one; a failed call is a warning.
func TestCallEventLevel(t *testing.T) {
	for code, want := range map[codes.Code]string{
		codes.OK:               "info",
		codes.Canceled:         "info",
		codes.NotFound:         "warn",
		codes.Internal:         "warn",
		codes.DeadlineExceeded: "warn",
	} {
		var out strings.Builder
		callEvent(zerolog.New(&out), code).Msg("call")
		if !strings.Contains(out.String(), `"level":"`+want+`"`) {
			t.Errorf("%s logged %s, want %s", code, out.String(), want)
		}
	}
}
