package advisory_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// A fails to get a feed it has no copy of; B gets and stores it; A takes the lock last.
func TestFailedDownloadThenAnotherSync(t *testing.T) {
	for _, order := range []string{"control: A stores first", "A stores last"} {
		t.Run(order, func(t *testing.T) {
			good := newFeedServer(t, map[string][]byte{
				"/Go/all.zip": osvZip(t, map[string]string{"GHSA-aaaa-bbbb-cccc.json": ghsa}),
				"/kev.json":   []byte(kevJSON),
			})
			feeds := []advisory.Feed{
				{Name: "osv:Go", URL: good.URL + "/Go/all.zip", Kind: advisory.OSV},
				{Name: "kev", URL: good.URL + "/kev.json", Kind: advisory.KEV},
			}
			saved := advisory.Feeds
			advisory.Feeds = feeds
			t.Cleanup(func() { advisory.Feeds = saved })
			l := laketest.TempLake(t)
			goBody := good.bodies["/Go/all.zip"]
			delete(good.bodies, "/Go/all.zip") // 404 for A only
			a, err := advisory.Download(t.Context(), l.FeedDir(), advisory.Options{Feeds: feeds, Client: good.Client()})
			if err != nil {
				t.Fatal(err)
			}
			good.bodies["/Go/all.zip"] = goBody
			b := advisory.Options{Feeds: feeds, Client: good.Client()}
			if order == "A stores last" {
				if _, err := advisory.Sync(t.Context(), l, b); err != nil {
					t.Fatal(err)
				}
				if n := fmt.Sprint(sqlRows(t, l, `select count(*) from advisories`)); n != "[[1]]" {
					t.Fatalf("B stored %s advisories", n)
				}
				_, err = advisory.Sync(t.Context(), l, a)
			} else {
				if _, err := advisory.Sync(t.Context(), l, a); err != nil {
					t.Fatal(err)
				}
				_, err = advisory.Sync(t.Context(), l, b)
			}
			if err != nil {
				t.Fatal(err)
			}
			if n := fmt.Sprint(sqlRows(t, l, `select count(*) from advisories`)); n != "[[1]]" {
				t.Errorf("the feed's advisories are gone from the lake although its copy is kept: %s", n)
			}
		})
	}
}

// A copy and its ETag are two files: two downloads at the same time could leave the old copy with the
// new ETag, and the next sync would get "not modified" for it. So they take turns.
func TestDownloadsTakeTurns(t *testing.T) {
	var open, most atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n := open.Add(1); n > 1 {
			most.Store(n)
		}
		time.Sleep(20 * time.Millisecond)
		open.Add(-1)
		_, _ = w.Write([]byte(kevJSON))
	}))
	t.Cleanup(srv.Close)
	o := advisory.Options{Feeds: []advisory.Feed{{Name: "kev", URL: srv.URL, Kind: advisory.KEV}}, Client: srv.Client()}
	dir := t.TempDir()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := advisory.Download(t.Context(), dir, o); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := most.Load(); n != 0 {
		t.Errorf("%d downloads at the same time", n)
	}
}
