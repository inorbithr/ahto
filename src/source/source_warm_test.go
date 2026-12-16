package source

import (
	"context"
	"errors"
	"testing"
)

// Repositories do not share a warm-up entry: B working must not reset A, which always fails.
func TestRecordWarmKeepsRepositoriesApart(t *testing.T) {
	s := &Server{}
	ctx := context.Background()
	for range 2 {
		s.recordWarm(ctx, "warm_chain", "A", errors.New("boom"))
		s.recordWarm(ctx, "warm_chain", "B", nil)
	}
	got := map[string]int32{}
	for _, b := range s.BuildLog().Builds() {
		got[b.GetName()] = b.GetConsecutiveFailures()
	}
	if got["A"] != 2 || got["B"] != 0 {
		t.Errorf("consecutive failures = %v, want A 2, B 0", got)
	}
}
