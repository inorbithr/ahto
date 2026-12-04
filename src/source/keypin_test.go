package source

import (
	"context"
	"net/http/httptest"
	"testing"
)

// TestETagPinned: the ETag of a REST answer is a stored cache key in browsers, so its
// bytes must not move.
func TestETagPinned(t *testing.T) {
	t.Parallel()
	s := &Server{version: "v1.2.3"}
	r := httptest.NewRequestWithContext(context.Background(), "GET", "/v1/source/tree?repo=a&at=b", nil)
	if got, want := s.etag(r), "\"d3fd8564816f7b75120352eb5fa3db72\""; got != want {
		t.Errorf("etag = %s, want %s", got, want)
	}
}
