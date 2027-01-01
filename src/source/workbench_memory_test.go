package source

import (
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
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

// A wrong query may hold the words the engine uses for its own lack, and get them back in the
// message: it stays the caller's mistake, and the query worker is not retired for it.
func TestAWrongQueryAboutMemoryStaysTheCallersMistake(t *testing.T) {
	f := serveLake(t, fixture(t), false)
	for name, sql := range map[string]string{
		"parser":     "SELECT 'out of memory' FROM commits WHERE",
		"binder":     `SELECT "out of memory" FROM commits`,
		"ilike":      "SELECT nope FROM commits WHERE message ILIKE '%out of memory%'",
		"conversion": "SELECT 'out of memory'::INT",
		"spill":      "SELECT 'max_temp_directory_size'::INT",
	} {
		for _, public := range []bool{false, true} {
			f.srv.SetPublic(public)
			_, err := f.srv.RunQuery(t.Context(), &sourcev1.RunQueryRequest{Sql: sql})
			if status.Code(err) != codes.InvalidArgument {
				t.Errorf("%s (public %v): %v, want InvalidArgument", name, public, err)
			}
		}
	}
}
