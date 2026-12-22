package base

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
)

const (
	headSHA = "b937550015a1b31573b755bc18aa400ea8c9e0b9"
	oldSHA  = "813f7dd0123456789abcdef0123456789abcdef0"
)

// fakeGitHub answers the two routes CheckUpdate asks and counts the requests.
func fakeGitHub(t *testing.T, status int) (string, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch {
		case status != http.StatusOK:
			w.WriteHeader(status)
		case r.URL.Path == "/commits/HEAD":
			_, _ = w.Write([]byte(`{"sha":"` + headSHA + `","commit":{"committer":{"date":"2026-11-24T09:30:36Z"}}}`))
		case strings.HasPrefix(r.URL.Path, "/compare/813f7dd") && strings.HasSuffix(r.URL.Path, "..."+headSHA):
			_, _ = w.Write([]byte(`{"status":"ahead"}`))
		case r.URL.Path == "/compare/v0.1.0..."+headSHA, strings.HasPrefix(r.URL.Path, "/compare/abcdef1"):
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &hits
}

func TestCheckUpdate(t *testing.T) {
	api, _ := fakeGitHub(t, http.StatusOK)
	for _, c := range []struct {
		version          string
		known, available bool
	}{
		{"b937550", true, false},
		{"b937550-dirty", true, false},
		{"v0.1.0-4-gb937550", true, false},
		{"813f7dd", true, true},
		{"v0.0.0-20261123120000-813f7dd01234", true, true},
		{"abcdef1", false, false},
	} {
		s := &Service{Version: c.version, UpdateAPI: api}
		out, err := s.CheckUpdate(t.Context(), &basev1.CheckUpdateRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if out.GetLatest() != headSHA[:12] || out.GetLatestTime() != "2026-11-24T09:30:36Z" || out.GetInstall() == "" {
			t.Errorf("%s: latest = %v", c.version, out)
		}
		if out.GetKnown() != c.known || out.GetUpdateAvailable() != c.available {
			t.Errorf("%s: known %v, update %v, error %q; want %v, %v", c.version, out.GetKnown(), out.GetUpdateAvailable(), out.GetError(), c.known, c.available)
		}
	}
}

// A public gateway never asks GitHub on a visitor's behalf.
func TestCheckUpdatePublic(t *testing.T) {
	api, hits := fakeGitHub(t, http.StatusOK)
	s := &Service{Version: "b937550", UpdateAPI: api, Public: true}
	_, err := s.CheckUpdate(t.Context(), &basev1.CheckUpdateRequest{Refresh: true})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("public CheckUpdate: %v, want PermissionDenied", err)
	}
	if hits.Load() != 0 {
		t.Errorf("public CheckUpdate asked GitHub %d times", hits.Load())
	}
}

func TestCheckUpdateCache(t *testing.T) {
	api, hits := fakeGitHub(t, http.StatusOK)
	now := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	s := &Service{Version: "b937550", UpdateAPI: api, Now: func() time.Time { return now }}
	check := func(refresh bool) {
		t.Helper()
		if _, err := s.CheckUpdate(t.Context(), &basev1.CheckUpdateRequest{Refresh: refresh}); err != nil {
			t.Fatal(err)
		}
	}
	check(false)
	check(false)
	if hits.Load() != 1 {
		t.Fatalf("two checks within the hour asked GitHub %d times, want 1", hits.Load())
	}
	check(true)
	now = now.Add(61 * time.Minute)
	check(false)
	if hits.Load() != 3 {
		t.Fatalf("a refresh and a check after the hour asked GitHub %d times in all, want 3", hits.Load())
	}

	down, downHits := fakeGitHub(t, http.StatusNotFound)
	s = &Service{Version: "b937550", UpdateAPI: down, Now: func() time.Time { return now }}
	out, err := s.CheckUpdate(t.Context(), &basev1.CheckUpdateRequest{})
	if err != nil || !strings.Contains(out.GetError(), "private") || out.GetKnown() {
		t.Fatalf("GitHub answering 404: %v, %v", out, err)
	}
	now = now.Add(6 * time.Minute)
	check(false)
	if _, err := s.CheckUpdate(t.Context(), &basev1.CheckUpdateRequest{}); err != nil || downHits.Load() != 2 {
		t.Fatalf("an error is kept 5 minutes: GitHub asked %d times, want 2", downHits.Load())
	}
}

// A release build is compared with the newest release and is told to run ahto upgrade.
func TestCheckUpdateRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/releases/latest" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"tag_name":"v0.1.2","published_at":"2026-11-30T12:00:00Z","assets":[]}`))
	}))
	defer srv.Close()
	for version, available := range map[string]bool{"v0.1.1": true, "v0.1.2": false, "v0.2.0": false, "v0.1.2-rc.1": true, "v0.2.0-rc.1": false} {
		s := &Service{Version: version, UpdateAPI: srv.URL}
		out, err := s.CheckUpdate(t.Context(), &basev1.CheckUpdateRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if out.GetLatest() != "v0.1.2" || out.GetLatestTime() != "2026-11-30T12:00:00Z" || out.GetInstall() != "ahto upgrade" ||
			!out.GetKnown() || out.GetUpdateAvailable() != available || out.GetError() != "" {
			t.Errorf("%s: %v", version, out)
		}
	}
}

// A stable build is offered nothing when the listing names an edge tag as the newest.
func TestCheckUpdateEdgeNotOffered(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v0.2.0-edge.1","published_at":"2026-11-30T12:00:00Z","assets":[]}`))
	}))
	defer srv.Close()
	s := &Service{Version: "v0.1.1", UpdateAPI: srv.URL}
	out, err := s.CheckUpdate(t.Context(), &basev1.CheckUpdateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if out.GetUpdateAvailable() || out.GetLatest() != "" {
		t.Errorf("an edge tag was offered: %v", out)
	}
}
