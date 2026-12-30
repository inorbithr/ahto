package query

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

type feedBody []byte

func (f feedBody) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(f)), Request: r, Header: http.Header{}}, nil
}

// BenchmarkMatchDependencies times the version match and the grade of 2000 pinned npm
// packages against 500 advisories, a third of the packages pinned by a second lock file.
func BenchmarkMatchDependencies(b *testing.B) {
	duckdbtest.NeedArrow(b)
	var zb bytes.Buffer
	z := zip.NewWriter(&zb)
	for i := range 500 {
		n := strconv.Itoa(i)
		w, _ := z.Create(n + ".json")
		_, _ = w.Write([]byte(`{"id":"GHSA-bench-` + n + `","summary":"flaw","modified":"2026-11-01T10:00:00Z",
"published":"2026-10-30T09:00:00Z","database_specific":{"severity":"HIGH"},
"affected":[{"package":{"ecosystem":"npm","name":"p` + n + `"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"9.0.0"}]}]}]}`))
	}
	_ = z.Close()
	saved := advisory.Feeds
	advisory.Feeds = []advisory.Feed{{Name: "osv:npm", URL: "http://feed.invalid/npm", Kind: advisory.OSV, Default: true}}
	b.Cleanup(func() { advisory.Feeds = saved })
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(b.TempDir(), "lake")
	l := laketest.OpenWrite(b, s)
	defer func() { _ = l.Close() }()
	if _, err := advisory.Sync(b.Context(), l, advisory.Options{Client: &http.Client{Transport: feedBody(zb.Bytes())}}); err != nil {
		b.Fatal(err)
	}
	e, err := Open(b.Context(), l)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	var ds []deps.Dependency
	for i := range 2000 {
		d := deps.Dependency{Ecosystem: deps.NPM, Name: "p" + strconv.Itoa(i), Version: "1.0.0", Path: "package-lock.json"}
		ds = append(ds, d)
		if i%3 == 0 {
			d.Path = "tools/package-lock.json"
			ds = append(ds, d)
		}
	}
	b.ReportAllocs()
	var found []Finding
	for b.Loop() {
		if found, _, err = e.MatchDependencies(b.Context(), ds); err != nil {
			b.Fatal(err)
		}
	}
	if len(found) != 500 {
		b.Fatalf("findings = %d", len(found))
	}
}

// BenchmarkGrade times the grade over 50k findings.
func BenchmarkGrade(b *testing.B) {
	a := &Analysis{Findings: riskFixture(50000)}
	b.ReportAllocs()
	for b.Loop() {
		if g, _ := a.Grade(); g != "E" {
			b.Fatal(g)
		}
	}
}
