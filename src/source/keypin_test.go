package source

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
)

// TestETagPinned: the ETag of a REST answer is a stored cache key in browsers, so its
// bytes must not move.
func TestETagPinned(t *testing.T) {
	t.Parallel()
	s := &Server{version: "v1.2.3"}
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{Logger: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	r := httptest.NewRequestWithContext(context.Background(), "GET", "/v1/source/tree?repo=a&at=b", nil)
	cached := func(set func(http.Header)) string {
		h := http.Header{}
		set(h)
		return h.Get("Cache-Control")
	}
	// Without a lake that is read nothing is known of the repository: the answer has no name, and is not kept.
	for _, st := range []*state{nil, {err: errors.New("no lake")}} {
		s.cur = st
		if none, cache := s.etag(g, r, "a"); none != "" || cached(cache) != "no-cache" {
			t.Errorf("without a lake: etag %q, %s", none, cached(cache))
		}
	}
	s.cur = &state{engine: &query.Engine{}, catalog: crawl.NewCatalog(lake.RepositoryRow{RepoID: "a", DisplayName: "a"}), repos: map[string]*query.Repo{"a": {}}}
	if got, cache := s.etag(g, r, "a"); got != "\"d3fd8564816f7b75120352eb5fa3db72\"" || cached(cache) != protocol.ImmutableCache {
		t.Errorf("etag = %s, %s", got, cached(cache))
	}
	// A repository that the state does not name.
	unknown, cache := s.etag(g, r, "b")
	if known, _ := s.etag(g, r, "a"); unknown == known || cached(cache) != "no-cache" {
		t.Errorf("unknown repository: etag %s, %s", unknown, cached(cache))
	}
	// It is the state at the time of writing that says how long: the repository went, and is not known.
	_, late := s.etag(g, r, "a")
	s.cur = &state{engine: &query.Engine{}, catalog: crawl.NewCatalog()}
	if cached(late) != "no-cache" {
		t.Errorf("an answer of a newer state: %s", cached(late))
	}
}

// Before there is a lake, a request that a browser could keep says why it has no answer, as any other does.
func TestFixedCommitWithoutALake(t *testing.T) {
	t.Parallel()
	duckdbtest.NeedArrow(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	srv, err := New(s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.swap(&state{err: errors.New("the lake cannot be read"), gone: make(chan struct{})})
	local, err := srv.Local()
	if err != nil {
		t.Fatal(err)
	}
	f := &fixtureServer{s: s, srv: srv, url: gatewayURL(t, "test", []protocol.Local{local}, srv.Surfaces())}
	const q = "commit=7f05d217867b2af52b0a28c6d1c91df97e1b5b39"
	for _, route := range []string{"/v1/source/history?repo=a&" + q, "/arrow/v1/a/activity?" + q} {
		for _, etag := range []string{"", `"x"`, "*"} {
			resp, body := f.get(t, route, "If-None-Match", etag)
			if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), "the lake cannot be read") || resp.Header.Get("ETag") != "" {
				t.Errorf("%s with If-None-Match %q: %d %v %s", route, etag, resp.StatusCode, resp.Header, body)
			}
		}
	}
}
