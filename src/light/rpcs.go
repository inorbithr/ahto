package light

import (
	"slices"

	"google.golang.org/grpc"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
)

// The rpcs of SourceService a light build and the query service allow, in one place. The
// proto service descriptor is the list of rpcs that exist; the two allow lists below are
// filters on it, and the only names written by hand. Rpcs, Typed and Handler are derived,
// so a rpc that leaves the proto leaves them, and a test (rpcs_test.go) fails when an
// allowed name is not in the proto.
var (
	// sqlAllowed are the rpcs the light build answers itself, over a Selector.
	sqlAllowed = []string{"RunQuery", "StreamQuery"}
	// typedAllowed are the read-only unary rpcs the query service answers as typed calls
	// (actions.go). Add one here with its method on Service; nothing else changes.
	typedAllowed = []string{
		"GetBlame", "GetSchema", "ListRepositories", "ListRefs", "Resolve",
		"GetTree", "GetFile", "GetSyntax", "ListHistory", "GetCommit", "GetReview", "FindFiles",
		"GetActivity", "ListFileStats", "GetFileSummary", "ListAuthors", "GetUpkeep", "Search",
	}

	// Rpcs are the rpcs of SourceService the light build answers. Every other rpc needs the
	// engine in process, so the gateway of a light build allows only these (Policy).
	Rpcs = qualified(sqlAllowed)
	// Typed are the read-only unary rpcs of SourceService the service answers as typed calls
	// and the light gateway offers on top of RunQuery and StreamQuery.
	Typed []string

	typedHandlers = map[string]*grpc.MethodDesc{}
)

func init() {
	desc := &sourcev1.SourceService_ServiceDesc
	for _, n := range typedAllowed {
		for i := range desc.Methods {
			if m := &desc.Methods[i]; m.MethodName == n {
				Typed = append(Typed, n)
				typedHandlers[n] = m
			}
		}
	}
}

// qualified keeps the names the proto has (a method or a stream) and prefixes each with
// the backend name.
func qualified(allowed []string) []string {
	have := map[string]bool{}
	for _, m := range sourcev1.SourceService_ServiceDesc.Methods {
		have[m.MethodName] = true
	}
	for _, s := range sourcev1.SourceService_ServiceDesc.Streams {
		have[s.StreamName] = true
	}
	var out []string
	for _, n := range allowed {
		if have[n] {
			out = append(out, Name+"."+n)
		}
	}
	return slices.Clip(out)
}

// Handler is the method of SourceService for the typed call rpc: found only for a name in
// Typed, so the proto's other methods stay unreachable (the query service answers
// Unimplemented).
func Handler(rpc string) (*grpc.MethodDesc, bool) {
	m, ok := typedHandlers[rpc]
	return m, ok
}
