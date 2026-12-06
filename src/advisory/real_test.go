package advisory_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// TestSyncRealFeeds reads real downloads when AHTO_ADVISORY_FIXTURES names a directory
// holding Go.zip, Linux.zip, crates.io.zip, kev.json and epss.csv.gz (the files the feeds
// serve), and checks the counts and timings are sane. It is skipped otherwise.
func TestSyncRealFeeds(t *testing.T) {
	dir := os.Getenv("AHTO_ADVISORY_FIXTURES")
	if dir == "" {
		t.Skip("AHTO_ADVISORY_FIXTURES is not set")
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(srv.Close)
	feeds := []advisory.Feed{
		{Name: "osv:Go", URL: srv.URL + "/Go.zip", Kind: advisory.OSV},
		{Name: "osv:crates.io", URL: srv.URL + "/crates.io.zip", Kind: advisory.OSV},
		{Name: "osv:Linux", URL: srv.URL + "/Linux.zip", Kind: advisory.OSV},
		{Name: "kev", URL: srv.URL + "/kev.json", Kind: advisory.KEV},
		{Name: "epss", URL: srv.URL + "/epss.csv.gz", Kind: advisory.EPSS},
	}
	saved := advisory.Feeds
	advisory.Feeds = feeds
	t.Cleanup(func() { advisory.Feeds = saved })
	l := laketest.TempLake(t)
	start := time.Now()
	rep, err := advisory.Sync(t.Context(), l, advisory.Options{Feeds: feeds, Client: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("sync %s: %d advisories, %d duplicates, %d skipped", time.Since(start).Round(time.Millisecond), rep.Advisories, rep.Duplicates, rep.Skipped)
	for _, s := range rep.Sources {
		t.Logf("  %-14s %-9s %8d records %6.1f MB %v", s.Name, s.Status, s.Records, float64(s.Bytes)/1e6, time.Duration(s.Duration)*time.Microsecond)
		if s.Status != "ok" || s.Records == 0 {
			t.Errorf("%s: %s, %d records", s.Name, s.Status, s.Records)
		}
	}
	for _, q := range []string{
		`select feed, severity, count(*) from advisories group by all order by 1, 2`,
		`select count(*) filter (score is not null), count(*) filter (vector like 'CVSS:4%' and score is null), count(*) filter (cve is not null) from advisories`,
		`select range_type, event, count(*) from advisory_events group by all order by 1, 2`,
		`select count(*), count(commit) from advisory_refs`,
		`select count(*) from advisories a join kev k using (cve)`,
	} {
		start := time.Now()
		got := sqlRows(t, l, q)
		t.Logf("%s (%s)\n  %v", q, time.Since(start).Round(time.Millisecond), got)
	}
}
