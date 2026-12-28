package source

import (
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/query"
)

// TestQueryStatusOutOfMemory: a query the engine had no memory for is the gateway's lack, not
// a fault of the arguments, which an agent would then change for nothing.
func TestQueryStatusOutOfMemory(t *testing.T) {
	const text = "failed to pin block of size 256.0 KiB (1.3 GiB/1.3 GiB used)"
	for _, err := range []error{
		errors.New("Out of Memory Error: " + text),
		&query.QueryError{Kind: "out of memory", Message: text, Position: -1},
	} {
		for _, public := range []bool{false, true} {
			if got := status.Code(queryStatus(t.Context(), public, err)); got != codes.ResourceExhausted {
				t.Errorf("%v (public %v) answers %v, want ResourceExhausted", err, public, got)
			}
		}
	}
	if got := status.Code(queryStatus(t.Context(), false, &query.QueryError{Kind: "binder", Message: "no column x", Position: -1})); got != codes.InvalidArgument {
		t.Errorf("a wrong column answers %v, want InvalidArgument", got)
	}
}
