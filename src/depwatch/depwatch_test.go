package depwatch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/query"
)

var now = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func days(n int) time.Time { return now.Add(-time.Duration(n) * 24 * time.Hour) }

func row(eco, name, v string, published time.Time) lake.PackageVersionRow {
	return lake.PackageVersionRow{Ecosystem: eco, Name: name, Version: v, PublishedTS: micros(published),
		Source: "test", SeenTS: days(30).UnixMicro()}
}

// TestPolicy reads the Dependabot shape: per-ecosystem cooldowns with kind overrides,
// include and exclude, ignores by version and kind, and .ahto/deps.yaml ahead of it.
func TestPolicy(t *testing.T) {
	dependabot := []byte(`version: 2
updates:
  - package-ecosystem: gomod
    directory: /
    cooldown: { default-days: 7, semver-major-days: 30, exclude: ["golang.org/x/*"] }
    ignore:
      - dependency-name: "github.com/old/*"
      - dependency-name: "github.com/pin/me"
        update-types: ["version-update:semver-major"]
      - dependency-name: "github.com/skip/bad"
        versions: [">= 1.4.0, < 1.5"]
  - package-ecosystem: gomod
    directory: /tools
    cooldown: { default-days: 99 }
  - package-ecosystem: docker
    directory: /ci
`)
	p, err := LoadPolicy(map[string][]byte{".github/dependabot.yml": dependabot})
	if err != nil {
		t.Fatal(err)
	}
	if p.Source != ".github/dependabot.yml" || len(p.Ecosystems) != 1 {
		t.Fatalf("policy %+v", p)
	}
	for _, c := range []struct {
		eco, name, kind string
		want            int
	}{
		{deps.Go, "github.com/a/b", Patch, 7}, {deps.Go, "github.com/a/b", Major, 30},
		{deps.Go, "golang.org/x/mod", Minor, 0}, {deps.NPM, "react", Minor, DefaultCooldown},
	} {
		if got := p.Days(c.eco, c.name, c.kind); got != c.want {
			t.Errorf("Days(%s, %s, %s) = %d, want %d", c.eco, c.name, c.kind, got, c.want)
		}
	}
	for _, c := range []struct {
		name, version, kind string
		want                bool
	}{
		{"github.com/old/x/y", "v2.0.0", Patch, true}, {"github.com/pin/me", "v3.0.0", Major, true},
		{"github.com/pin/me", "v2.1.0", Minor, false}, {"github.com/skip/bad", "v1.4.2", Patch, true},
		{"github.com/skip/bad", "v1.5.0", Minor, false}, {"github.com/a/b", "v1.0.0", Patch, false},
	} {
		if got := p.Ignored(deps.Go, c.name, c.version, c.kind); got != c.want {
			t.Errorf("Ignored(%s %s %s) = %v", c.name, c.version, c.kind, got)
		}
	}
	own, err := LoadPolicy(map[string][]byte{
		".github/dependabot.yml": dependabot,
		".ahto/deps.yaml":        []byte("cooldown: { default-days: 3 }\n"),
	})
	if err != nil || own.Source != ".ahto/deps.yaml" || own.Days(deps.NPM, "x", Patch) != 3 {
		t.Fatalf("own policy %+v, %v", own, err)
	}
	if d, _ := LoadPolicy(nil); d.Days(deps.Mise, "go", Major) != DefaultCooldown || d.Source != "" {
		t.Fatalf("default %+v", d)
	}
	if _, err := ParsePolicy("x.yml", []byte("updates: {")); err == nil {
		t.Error("bad yaml read")
	}
	for from, want := range map[[2]string]string{{"v1.2.3", "v1.2.4"}: Patch, {"1.2.3", "1.3.0"}: Minor, {"24", "25"}: Major, {"v0.1.0", "v0.2.0"}: Minor} {
		if got := Kind(from[0], from[1]); got != want {
			t.Errorf("Kind(%v) = %s", from, got)
		}
	}
}

// TestPlan picks the newest version past its cooldown per kind, a fix ahead of the
// cooldown, the next version to clear it as pending, and keeps yanked versions, prereleases
// and ignored updates out; actions keep their tag's precision and mise pins are truncated.
func TestPlan(t *testing.T) {
	ix := NewIndex([]lake.PackageVersionRow{
		row(deps.Go, "example.com/a", "v1.0.0", days(100)),
		row(deps.Go, "example.com/a", "v1.1.0", days(20)),
		row(deps.Go, "example.com/a", "v1.2.0", days(3)), // in its cooldown
		row(deps.Go, "example.com/a", "v1.2.1-rc.1", days(10)),
		row(deps.Go, "example.com/a", "v2.0.0", days(1)),
		{Ecosystem: deps.Go, Name: "example.com/a", Version: "v1.1.5", PublishedTS: micros(days(15)), Yanked: true, SeenTS: days(15).UnixMicro()},
		row(deps.NPM, "left", "1.0.0", days(50)),
		row(deps.NPM, "left", "1.0.1", days(2)),
		row(deps.NPM, "left", "1.0.2", days(1)),
		row(deps.NPM, "same", "2.0.0", days(50)),
		row(deps.Actions, "actions/checkout", "v4", time.Time{}),
		row(deps.Actions, "actions/checkout", "v4.2.1", time.Time{}),
		row(deps.Actions, "actions/checkout", "v5", time.Time{}),
		row(deps.Mise, "node", "24.1.0", days(60)),
		row(deps.Mise, "node", "25.0.0", days(40)),
		row(deps.Mise, "node", "25.2.0", days(9)),
	})
	tg := Target{Repo: "o/r", Wants: []Want{
		{Ecosystem: deps.Go, Name: "example.com/a", Current: "v1.0.0", Paths: []string{"go.mod"}},
		{Ecosystem: deps.NPM, Name: "left", Current: "1.0.0", Fixes: []Fix{{"GHSA-1", "1.0.1"}, {"GHSA-0", "0.9.0"}}},
		{Ecosystem: deps.NPM, Name: "same", Current: "2.0.0"},
		{Ecosystem: deps.NPM, Name: "never-synced", Current: "1.0.0"},
		{Ecosystem: deps.Actions, Name: "actions/checkout", Current: "v4"},
		{Ecosystem: deps.Mise, Name: "node", Current: "24"},
	}}
	res := Plan(tg, ix, now)
	if res.UpToDate != 1 || len(res.Unknown) != 1 || res.Unknown[0].Name != "never-synced" {
		t.Fatalf("up to date %d, unknown %+v", res.UpToDate, res.Unknown)
	}
	var got []string
	for _, u := range res.Updates {
		s := fmt.Sprintf("%s %s %s->%s %s", u.Ecosystem, u.Name, u.From, u.To, u.Kind)
		if u.Pending {
			s += " pending:" + u.Eligible.Format("01-02")
		}
		if u.Security {
			s += " security:" + strings.Join(u.Advisories, ",")
		}
		got = append(got, s)
	}
	want := []string{
		"GitHub Actions actions/checkout v4->v5 major", // undated: seen 30 days ago
		"Go example.com/a v1.0.0->v1.1.0 minor",
		"mise node 24->25 major",
		"npm left 1.0.0->1.0.1 patch security:GHSA-1",
		"Go example.com/a v1.0.0->v2.0.0 major pending:12-06",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("updates\n got %q\nwant %q", got, want)
	}
	if u := res.Updates[1]; u.Latest != "v1.2.0" || u.CooldownDays != DefaultCooldown || u.Paths[0] != "go.mod" || u.Published != days(20) {
		t.Errorf("go update %+v", u)
	}
	if u := res.Updates[2]; u.Published != days(9) || u.Latest != "25" { // 25.2.0 cleared its cooldown; the pin keeps its precision
		t.Errorf("mise update %+v", u)
	}

	// An ignored major and a prerelease in use.
	tg.Policy = Policy{Ecosystems: map[string]Entry{deps.Go: {Ignore: []Ignore{{Name: "example.com/*", UpdateTypes: []string{"major"}}}}}}
	tg.Wants = []Want{{Ecosystem: deps.Go, Name: "example.com/a", Current: "v1.2.1-rc.0"}}
	res = Plan(tg, ix, now)
	if len(res.Updates) != 1 || res.Updates[0].To != "v1.2.1-rc.1" {
		t.Fatalf("prerelease %+v", res.Updates)
	}
}

// TestPlanIncompatible: a module whose current version is not +incompatible never moves to a
// +incompatible one, which Go refuses for a module with a go.mod; a normal newer version
// (same major or a /vN path) is still planned. A v1 module (which may have no go.mod) is not
// moved to v2.0.0+incompatible either. A module already on +incompatible keeps moving.
func TestPlanIncompatible(t *testing.T) {
	ix := NewIndex([]lake.PackageVersionRow{
		row(deps.Go, "example.com/m", "v0.30.0", days(100)),
		row(deps.Go, "example.com/m", "v0.31.0", days(40)),
		row(deps.Go, "example.com/m", "v6.0.23+incompatible", days(60)),
		row(deps.Go, "example.com/old", "v2.0.0+incompatible", days(100)),
		row(deps.Go, "example.com/old", "v3.0.0+incompatible", days(60)),
		row(deps.Go, "example.com/v1", "v1.4.0", days(100)),
		row(deps.Go, "example.com/v1", "v2.0.0+incompatible", days(60)),
	})
	tg := Target{Repo: "o/r", Wants: []Want{
		{Ecosystem: deps.Go, Name: "example.com/m", Current: "v0.30.0"},
		{Ecosystem: deps.Go, Name: "example.com/old", Current: "v2.0.0+incompatible"},
		{Ecosystem: deps.Go, Name: "example.com/v1", Current: "v1.4.0"},
	}}
	var got []string
	for _, u := range Plan(tg, ix, now).Updates {
		got = append(got, fmt.Sprintf("%s %s->%s", u.Name, u.From, u.To))
	}
	want := []string{"example.com/m v0.30.0->v0.31.0", "example.com/old v2.0.0+incompatible->v3.0.0+incompatible"}
	if !slices.Equal(got, want) {
		t.Fatalf("updates\n got %q\nwant %q", got, want)
	}
}

// A list of wrong updates is one short error.
func TestPolicyWrongUpdates(t *testing.T) {
	_, err := ParsePolicy("p.yml", []byte("updates: ["+strings.Repeat("1, ", 100)+"]\n"))
	if err == nil || len(err.Error()) > 420 || !strings.Contains(err.Error(), "into depwatch.update") {
		t.Errorf("%v", err)
	}
}

// fakeGo serves a module proxy and its index.
func fakeGo(t *testing.T, infos *atomic.Int32) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/proxy/example.com/!mixed/@v/list", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != Agent {
			t.Errorf("agent %q", r.Header.Get("User-Agent"))
		}
		_, _ = fmt.Fprint(w, "v1.0.0\nv1.1.0\nv1.2.0\nnot-a-version\n")
	})
	mux.HandleFunc("/proxy/example.com/!mixed/@v/", func(w http.ResponseWriter, r *http.Request) {
		v := strings.TrimPrefix(r.URL.Path, "/proxy/example.com/!mixed/@v/")
		switch {
		case strings.HasSuffix(v, ".info"):
			infos.Add(1)
			v = strings.TrimSuffix(v, ".info")
			ts := map[string]string{"v1.0.0": "2026-01-01T00:00:00Z", "v1.1.0": "2026-06-01T00:00:00Z", "v1.2.0": "2026-11-01T00:00:00Z"}[v]
			_, _ = fmt.Fprintf(w, `{"Version":%q,"Time":%q}`, v, ts)
		case v == "v1.2.0.mod":
			_, _ = fmt.Fprint(w, "module example.com/Mixed\n\nretract v1.1.0 // broken\n")
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("/proxy/example.com/untagged/@v/list", func(w http.ResponseWriter, r *http.Request) {})
	mux.HandleFunc("/proxy/example.com/untagged/@latest", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"Version":"v0.0.0-20261101000000-abcdefabcdef","Time":"2026-11-01T00:00:00Z"}`)
	})
	mux.HandleFunc("/index", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") != "2000" || r.URL.Query().Get("since") == "" {
			t.Errorf("index query %s", r.URL.RawQuery)
		}
		_, _ = fmt.Fprint(w, `{"Path":"example.com/other","Version":"v1.0.0","Timestamp":"2026-11-30T11:00:00Z"}`+"\n")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestGoProxy(t *testing.T) {
	var infos atomic.Int32
	srv := fakeGo(t, &infos)
	g := &GoProxy{Client: srv.Client(), Proxy: srv.URL + "/proxy/", Index: srv.URL + "/index", Dates: 2}
	rels, err := g.Releases(t.Context(), Query{Name: "example.com/Mixed", Dated: map[string]bool{"v1.2.0": true}})
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprint(rels)
	if len(rels) != 3 || infos.Load() != 2 || !rels[1].Yanked || rels[2].Published.IsZero() == false || rels[0].Published.Month() != 1 {
		t.Fatalf("releases %s, %d infos", got, infos.Load())
	}
	rels, err = g.Releases(t.Context(), Query{Name: "example.com/untagged"})
	if err != nil || len(rels) != 1 || !strings.HasPrefix(rels[0].Version, "v0.0.0-2026") {
		t.Fatalf("untagged %v, %v", rels, err)
	}
	if _, err := g.Releases(t.Context(), Query{Name: "fmt"}); err == nil {
		t.Error("stdlib read")
	}
	if _, err := g.Releases(t.Context(), Query{Name: "example.com/missing"}); err == nil {
		t.Error("missing module read")
	}
	moved, last, complete, err := g.Changed(t.Context(), now.Add(-time.Hour))
	if err != nil || !complete || !moved["example.com/other"] || last.Hour() != 11 {
		t.Fatalf("changed %v %v %v %v", moved, last, complete, err)
	}
	if g.Source() != strings.TrimPrefix(srv.URL, "http://") {
		t.Errorf("source %s", g.Source())
	}
}

func TestNPM(t *testing.T) {
	var hits, notModified atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.EscapedPath() != "/@scope%2Fpkg" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("If-None-Match") == `"e1"` {
			notModified.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"e1"`)
		_, _ = fmt.Fprint(w, `{"name":"@scope/pkg","time":{"created":"2020-01-01T00:00:00.000Z","modified":"2026-11-01T00:00:00.000Z",
			"1.0.0":"2026-01-01T00:00:00.000Z","1.1.0":"2026-11-01T00:00:00.000Z"},
			"versions":{"1.0.0":{"deprecated":"use 1.1"},"1.1.0":{"deprecated":false}}}`)
	}))
	defer srv.Close()
	// No Client, as DefaultReaders builds it when a sync names none: http.DefaultClient.
	n := &NPM{Registry: srv.URL, Dir: filepath.Join(t.TempDir(), "npm"), Now: func() time.Time { return now }}
	for range 2 {
		rels, err := n.Releases(t.Context(), Query{Name: "@scope/pkg"})
		if err != nil {
			t.Fatal(err)
		}
		slices.SortFunc(rels, func(a, b Release) int { return strings.Compare(a.Version, b.Version) })
		if len(rels) != 2 || !rels[0].Yanked || rels[1].Yanked || rels[1].Published.Month() != 11 {
			t.Fatalf("releases %+v", rels)
		}
	}
	if hits.Load() != 2 || notModified.Load() != 1 {
		t.Errorf("%d hits, %d not modified", hits.Load(), notModified.Load())
	}
	if _, err := n.Releases(t.Context(), Query{Name: "missing"}); err == nil {
		t.Error("missing package read")
	}
}

func TestTools(t *testing.T) {
	var calls []string
	fake := func(out string) Run {
		return func(_ context.Context, env []string, name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " ")+" "+strings.Join(env, " "))
			return []byte(out), nil
		}
	}
	forge := httptest.NewServer(http.NotFoundHandler()) // the redirect probe asks it, never the network
	defer forge.Close()
	a := &Actions{Base: forge.URL, Run: fake("abc\trefs/tags/v4\nabd\trefs/tags/v4.2.1\nabe\trefs/tags/latest\n\n")}
	rels, err := a.Releases(t.Context(), Query{Name: "actions/checkout"})
	if err != nil || len(rels) != 2 || rels[1].Version != "v4.2.1" {
		t.Fatalf("actions %+v, %v", rels, err)
	}
	if !strings.Contains(calls[0], "git -c http.followRedirects=false ls-remote --tags --refs "+forge.URL+"/actions/checkout GIT_TERMINAL_PROMPT=0") {
		t.Errorf("call %s", calls[0])
	}
	for _, bad := range []string{"actions", "-x/y", "a/b/c"} {
		if _, err := a.Releases(t.Context(), Query{Name: bad}); err == nil {
			t.Errorf("%s read", bad)
		}
	}
	m := &Mise{Bin: "mise", Run: fake(`[{"version":"25.0.0","created_at":"2026-10-01T00:00:00Z"},{"version":"lts"},{"version":"25.1.0"}]`)}
	rels, err = m.Releases(t.Context(), Query{Name: "node"})
	if err != nil || len(rels) != 2 || rels[0].Published.Month() != 10 || !rels[1].Published.IsZero() {
		t.Fatalf("mise %+v, %v", rels, err)
	}
	if !strings.Contains(calls[len(calls)-1], "mise ls-remote --json -- node MISE_GLOBAL_CONFIG_FILE=") {
		t.Errorf("call %s", calls[len(calls)-1])
	}
	n := len(calls)
	if _, err := m.Releases(t.Context(), Query{Name: "-x"}); err == nil || len(calls) != n {
		t.Errorf("flag-like tool read: %v, %d calls", err, len(calls)-n)
	}
	if _, err := (&Mise{Bin: "", Run: fake("")}).bin(); err != nil && !errors.Is(err, ErrNoMise) {
		t.Errorf("lookup %v", err)
	}
}

// fixed is a reader of fixed releases.
type fixed struct {
	eco  string
	rels map[string][]Release
	err  error
}

func (f *fixed) Ecosystem() string { return f.eco }
func (f *fixed) Source() string    { return "fixed" }
func (f *fixed) Releases(_ context.Context, q Query) ([]Release, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rels[q.Name], nil
}

// TestSync runs two syncs over one lake: the first fills package_versions and logs the
// updates ahto would propose; the second keeps first-seen times, reads only the Go modules
// the index says moved, keeps a failed package's versions and logs nothing twice.
func TestSync(t *testing.T) {
	var infos atomic.Int32
	srv := fakeGo(t, &infos)
	l := laketest.TempLake(t)
	gp := &GoProxy{Client: srv.Client(), Proxy: srv.URL + "/proxy", Index: srv.URL + "/index"}
	npm := &fixed{eco: deps.NPM, rels: map[string][]Release{"left": {{Version: "1.0.0", Published: days(50)}, {Version: "1.1.0", Published: days(10)}}}}
	tool := &fixed{eco: deps.Mise, err: ErrNoMise}
	targets := []Target{{Repo: "o/r", Wants: []Want{
		{Ecosystem: deps.Go, Name: "example.com/Mixed", Current: "v1.0.0"},
		{Ecosystem: deps.NPM, Name: "left", Current: "1.0.0"},
		{Ecosystem: deps.Mise, Name: "go", Current: "1.27"},
	}}}
	clock := now
	opts := Options{Targets: targets, Readers: []Reader{gp, npm, tool}, Now: func() time.Time { return clock }}
	rep, err := Sync(t.Context(), l, opts)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Versions != 5 || rep.Proposed != 2 || rep.Ecosystems[0].Packages != 1 || rep.Ecosystems[2].Skipped != 1 {
		t.Fatalf("report %+v", rep)
	}
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	pv, err := e.PackageVersions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	shadow, err := e.DepsShadow(t.Context())
	_ = e.Close()
	if err != nil || len(pv) != 5 || len(shadow) != 2 {
		t.Fatalf("lake: %d versions, %+v, %v", len(pv), shadow, err)
	}
	if shadow[0].To != "v1.2.0" || shadow[1].To != "1.1.0" || shadow[0].SeenTS != now.UnixMicro() {
		t.Fatalf("shadow %+v", shadow)
	}

	// Second sync, a day later: the index lists another module only, npm fails.
	clock = now.Add(24 * time.Hour)
	infos.Store(0)
	npm.err = fmt.Errorf("registry down")
	opts.Previous, opts.Shadow = pv, shadow
	rep, err = Sync(t.Context(), l, opts)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Ecosystems[0].Unchanged != 1 || infos.Load() != 0 || rep.Ecosystems[1].Failed != 1 ||
		!strings.Contains(rep.Ecosystems[1].Errors[0], "registry down") || rep.Proposed != 0 || rep.Versions != 5 {
		t.Fatalf("second report %+v, %d infos", rep, infos.Load())
	}
	e, err = query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	pv2, _ := e.PackageVersions(t.Context())
	shadow2, _ := e.DepsShadow(t.Context())
	if len(pv2) != 5 || len(shadow2) != 2 {
		t.Fatalf("after second: %d versions, %d shadow", len(pv2), len(shadow2))
	}
	for i := range pv2 {
		if pv2[i].SeenTS != now.UnixMicro() {
			t.Errorf("seen moved: %+v", pv2[i])
		}
	}
}

// TestTargetOf takes the direct Go and npm dependencies with their fixes from the
// analysis (not one replaced by a local folder), the actions and tools from the pin files,
// and the policy beside them.
func TestTargetOf(t *testing.T) {
	a := &query.Analysis{
		Packages: []*query.Package{
			{Ecosystem: deps.Go, Name: "example.com/a", Version: "1.2.0", Direct: true, Paths: []string{"go.mod"}},
			{Ecosystem: deps.Go, Name: "example.com/indirect", Version: "1.0.0", Paths: []string{"go.mod"}},
			{Ecosystem: deps.Go, Name: "example.com/folder", Version: "0.0.0", Direct: true, Local: true, Paths: []string{"go.mod"}},
			{Ecosystem: deps.Go, Name: "stdlib", Version: "1.27.0", Direct: true},
			{Ecosystem: deps.NPM, Name: "left", Version: "1.0.0", Direct: true, Paths: []string{"ui/package.json"}},
			{Ecosystem: "PyPI", Name: "requests", Version: "2.0.0", Direct: true},
		},
		Findings: []query.Finding{
			{Kind: query.KindDependency, Advisory: query.Advisory{ID: "GO-2"}, Ecosystem: deps.Go, Package: "example.com/a", Version: "1.2.0", Fixed: "1.2.1"},
			{Kind: query.KindDependency, Advisory: query.Advisory{ID: "GO-1"}, Ecosystem: deps.Go, Package: "example.com/a", Version: "1.2.0", Fixed: "1.3.0"},
		},
	}
	files := map[string][]byte{
		".github/workflows/ci.yml":  []byte("jobs:\n  a:\n    steps:\n      - uses: actions/checkout@v4\n      - uses: actions/setup-go@main\n"),
		".github/workflows/rel.yml": []byte("jobs:\n  a:\n    steps:\n      - uses: actions/checkout@v4\n"),
		"mise.toml":                 []byte("[tools]\nnode = \"24\"\ngo = \"latest\"\n"),
		"bad/mise.toml":             []byte("[tools\n"),
		".ahto/deps.yaml":           []byte("cooldown: { default-days: 2 }\n"),
	}
	tg, skipped, err := TargetOf("o/r", "abc", a, files)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range tg.Wants {
		got = append(got, fmt.Sprintf("%s %s %s %v %v", w.Ecosystem, w.Name, w.Current, w.Paths, w.Fixes))
	}
	want := []string{
		"GitHub Actions actions/checkout v4 [.github/workflows/ci.yml .github/workflows/rel.yml] []",
		"Go example.com/a v1.2.0 [go.mod] [{GO-1 v1.3.0} {GO-2 v1.2.1}]",
		"mise node 24 [mise.toml] []",
		"npm left 1.0.0 [ui/package.json] []",
	}
	if !slices.Equal(got, want) || len(skipped) != 1 || tg.Policy.Source != ".ahto/deps.yaml" {
		t.Fatalf("wants\n got %q\nwant %q\nskipped %q, policy %q", got, want, skipped, tg.Policy.Source)
	}
}

// A policy file with more keys than its reader can compare is refused, and so is one with the same key again.
func TestParsePolicyManyKeys(t *testing.T) {
	var many strings.Builder
	many.WriteString("cooldown:\n  default-days: 3\n")
	for i := range 60000 {
		fmt.Fprintf(&many, "k%d: 1\n", i)
	}
	for want, src := range map[string]string{"too many keys": many.String(), "line 1 has already": strings.Repeat("k: 1\n", 1000),
		"cannot": "updates:\n  - ignore: [" + strings.Repeat("1, ", 5000) + "]\n"} {
		if _, err := ParsePolicy(".ahto/deps.yaml", []byte(src)); err == nil || !strings.Contains(err.Error(), want) || len(err.Error()) > 450 {
			t.Errorf("want %q: %.300v", want, err)
		}
	}
}

// The files of pins and of policy of one commit are held together, so they have one limit together.
func TestFilesTogether(t *testing.T) {
	mb, calls := make([]byte, 1<<20), 0
	read := query.ReadBlob(func(git.OID, int64) ([]byte, error) { calls++; return mb, nil }).Together()
	for i := range 70 {
		if b, err := read("", 1<<20); (err == nil) != (i < 64) || (b == nil) != (i >= 64) {
			t.Fatalf("file %d of 1 MB: %d bytes, %v", i+1, len(b), err)
		}
	}
	if calls != 64 {
		t.Errorf("%d files read, want 64: none after the limit", calls)
	}
}
