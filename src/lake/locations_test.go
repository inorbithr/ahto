package lake

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A repository named by a location goes there even when another location holds its
// organization; else the longest organization wins; else lake.dir. URL, ssh and host-path
// forms of the same repository match.
func TestDirFor(t *testing.T) {
	s := Settings{Dir: "/lake", Locations: []Location{
		{Dir: "/big", Repos: []string{"https://github.com/torvalds/linux.git"}, Orgs: []string{"github.com/rust-lang"}},
		{Dir: "/gitlab", Orgs: []string{"gitlab.com/acme", "gitlab.com/acme/platform"}},
		{Dir: "/kernel-org", Orgs: []string{"GitHub.com/torvalds"}},
		{Dir: "/platform", Orgs: []string{"git@gitlab.com:acme/platform/core"}},
	}}
	for _, c := range []struct {
		key, dir, by, match string
	}{
		{"github.com/torvalds/linux", "/big", "repo", "github.com/torvalds/linux"},
		{"github.com/torvalds/subsurface", "/kernel-org", "org", "github.com/torvalds"},
		{"github.com/rust-lang/rust", "/big", "org", "github.com/rust-lang"},
		{"github.com/rust-lang-nursery/x", "/lake", "default", ""},
		{"gitlab.com/acme/web", "/gitlab", "org", "gitlab.com/acme"},
		{"gitlab.com/acme/platform/api", "/gitlab", "org", "gitlab.com/acme/platform"},
		{"gitlab.com/acme/platform/core/db", "/platform", "org", "gitlab.com/acme/platform/core"},
		{"github.com/golang/go", "/lake", "default", ""},
	} {
		if p := s.DirFor(c.key); p != (Placement{Dir: c.dir, By: c.by, Match: c.match}) {
			t.Errorf("DirFor(%s) = %+v, want %s by %s %s", c.key, p, c.dir, c.by, c.match)
		}
	}
}

func TestValidateLocations(t *testing.T) {
	s := Settings{Dir: "/lake", Locations: []Location{
		{Dir: "/a", Repos: []string{"github.com/torvalds/linux"}},
		{Repos: []string{"https://github.com/torvalds/linux"}},
		{Dir: "/c"},
		{Dir: "/d", Orgs: []string{"  "}},
	}}
	var msgs []string
	for _, err := range s.validateLocations() {
		msgs = append(msgs, err.Error())
	}
	got := strings.Join(msgs, "\n")
	for _, want := range []string{
		"lake.locations[1].dir: empty",
		"lake.locations[1].repos[0]: github.com/torvalds/linux is in lake.locations[0] too",
		"lake.locations[2]: names no repos and no orgs",
		`lake.locations[3].orgs[0]: "  ": empty`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if len(msgs) != 4 {
		t.Errorf("%d errors, want 4:\n%s", len(msgs), got)
	}
	ok := Settings{Locations: []Location{{Dir: "/a", Repos: []string{"github.com/a/b"}, Orgs: []string{"github.com/a"}}}}
	if errs := ok.validateLocations(); len(errs) != 0 {
		t.Errorf("a repo and its org in one location: %v", errs)
	}
}

// A repository is owned by the first lake where it is live; the same repository (identity
// key) under another id in a later lake is owned by none; one removed everywhere neither.
func TestOwnersOf(t *testing.T) {
	gone := "run"
	row := func(id, key string, removed bool) RepositoryRow {
		r := RepositoryRow{RepoID: id, IdentityKey: key}
		if removed {
			r.RemovedRun = &gone
		}
		return r
	}
	lakes := func(rows ...[]RepositoryRow) []map[string]RepositoryRow {
		out := make([]map[string]RepositoryRow, len(rows))
		for i, rs := range rows {
			out[i] = LatestRepos(rs)
		}
		return out
	}
	got := OwnersOf(lakes(
		[]RepositoryRow{row("a", "h/a", false), row("s1", "h/s", false), row("m", "h/m", true), row("x", "h/x", true), row("n1", "h/n", false), row("n2", "h/n", false)},
		[]RepositoryRow{row("b", "h/b", false), row("s2", "h/s", false), row("m", "h/m", false), row("x", "h/x", true), row("n3", "h/n", false)},
	))
	want := map[string]int{"a": 0, "s1": 0, "n1": 0, "n2": 0, "b": 1, "m": 1}
	if !maps.Equal(got, want) {
		t.Errorf("OwnersOf = %v, want %v", got, want)
	}
	// The latest row wins: removed, then crawled again.
	rs := LatestRepos([]RepositoryRow{{RepoID: "a", RowSeq: 2}, {RepoID: "a", RowSeq: 1, RemovedRun: &gone}})
	if rs["a"].RemovedRun != nil {
		t.Errorf("LatestRepos kept row_seq 1, want 2")
	}
}

// CurrentPosition is the Position OpenAll gives, read without opening a lake: before a
// first publish (sequence 0), after each publish, and across two lakes; with no lake it
// says it cannot tell.
func TestCurrentPosition(t *testing.T) {
	s := settings(t)
	if _, ok := CurrentPosition(s); ok {
		t.Error("CurrentPosition of a missing lake is ok")
	}
	l := OpenWrite(t, s)
	other := settings(t)
	s.Locations = []Location{{Dir: other.Dir, Orgs: []string{"example.com/o"}}}
	o := OpenWrite(t, other)
	_ = o.Close()
	check := func() {
		t.Helper()
		ls, err := OpenAll(context.Background(), s)
		if err != nil {
			t.Fatal(err)
		}
		want := Position(ls...)
		_, _ = closeAll(ls, nil)
		got, ok := CurrentPosition(s)
		if !ok || got != want {
			t.Errorf("CurrentPosition = %q, %v; want %q", got, ok, want)
		}
	}
	check()
	for range 2 {
		if err := publishRows(t, l, 3); err != nil {
			t.Fatal(err)
		}
		check()
	}
	_ = l.Close()
}

// ReadHead is the one reader of the marker and the pointer: a missing marker wraps
// fs.ErrNotExist, a lake with no manifest is sequence 0, a missing pointer next to
// manifests is an error, and a published lake gives its sequence and file name.
func TestReadHead(t *testing.T) {
	s := settings(t)
	if _, err := ReadHead(s.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadHead of a missing lake = %v, want not-exist", err)
	}
	l := OpenWrite(t, s)
	h, err := ReadHead(s.Dir)
	if err != nil || h.LakeID != l.ID() || h.Seq != 0 || h.Name != "" {
		t.Fatalf("ReadHead of a new lake = %+v, %v", h, err)
	}
	if err := publishRows(t, l, 3); err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	h, err = ReadHead(s.Dir)
	if err != nil || h.Seq != 1 || h.Name != manifestName(1) {
		t.Fatalf("ReadHead after a publish = %+v, %v", h, err)
	}
	if err := os.Remove(filepath.Join(s.Dir, currentFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadHead(s.Dir); err == nil {
		t.Error("ReadHead with manifests and no pointer is ok")
	}
}

func BenchmarkCurrentPosition(b *testing.B) {
	s := settings(b)
	l := OpenWrite(b, s)
	if err := publishRows(b, l, 3); err != nil {
		b.Fatal(err)
	}
	_ = l.Close()
	b.ResetTimer()
	for range b.N {
		if _, ok := CurrentPosition(s); !ok {
			b.Fatal("not ok")
		}
	}
}
