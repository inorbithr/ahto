package light

import (
	"slices"
	"testing"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
)

// Both allow lists are subsets of the proto's rpcs: nothing in them was dropped by the
// derivation, and every other rpc of the proto has no handler here.
func TestAllowListsAreProtoSubsets(t *testing.T) {
	desc := &sourcev1.SourceService_ServiceDesc
	unary := map[string]bool{}
	all := map[string]bool{}
	for _, m := range desc.Methods {
		unary[m.MethodName], all[m.MethodName] = true, true
	}
	for _, s := range desc.Streams {
		all[s.StreamName] = true
	}
	for _, n := range sqlAllowed {
		if !all[n] {
			t.Errorf("sqlAllowed %q is not a rpc of SourceService", n)
		}
	}
	if len(Rpcs) != len(sqlAllowed) {
		t.Errorf("Rpcs = %v, want one for each of %v", Rpcs, sqlAllowed)
	}
	for _, n := range typedAllowed {
		if !unary[n] {
			t.Errorf("typedAllowed %q is not a unary rpc of SourceService", n)
		}
	}
	if !slices.Equal(Typed, typedAllowed) {
		t.Errorf("Typed = %v, want %v", Typed, typedAllowed)
	}
	for n := range all {
		_, ok := Handler(n)
		if want := slices.Contains(typedAllowed, n); ok != want {
			t.Errorf("Handler(%q) found = %v, want %v", n, ok, want)
		}
	}
}
