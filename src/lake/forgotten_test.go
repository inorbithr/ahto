package lake

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/parquet"
)

// The forgotten repositories read back as written, and a file that does not parse is an error that
// Remember leaves as it is: an empty answer would open what the names keep closed.
func TestForgotten(t *testing.T) {
	var s Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := Open(t.Context(), s, Write)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	if got, err := l.Forgotten(); err != nil || got != nil {
		t.Fatalf("a new lake forgot %v, %v", got, err)
	}
	file := filepath.Join(s.Dir, forgottenFile)
	if err := l.Remember([]string{"unknown"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("nothing to remember, and yet the file: %v", err)
	}
	if err := os.WriteFile(file, []byte(`[{"repo_id":"a","identity_key":"file:/a","display_name":"a"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	want := []Forgotten{{RepoID: "a", IdentityKey: "file:/a", DisplayName: "a"}}
	if got, err := l.Forgotten(); err != nil || !slices.Equal(got, want) {
		t.Errorf("forgotten = %v, %v, want %v", got, err, want)
	}
	// A later gc adds to what the earlier ones forgot.
	addRepo(t, l, "b")
	if err := l.Remember([]string{"b"}); err != nil {
		t.Fatal(err)
	}
	want = append(want, Forgotten{RepoID: "b", IdentityKey: "file:/b", DisplayName: DisplayName("", "file:/b")})
	if got, err := l.Forgotten(); err != nil || !slices.Equal(got, want) {
		t.Errorf("after a second gc forgotten = %v, %v, want %v", got, err, want)
	}
	if err := os.WriteFile(file, []byte(`[{"repo_id":"a"`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := l.Forgotten(); err == nil {
		t.Errorf("a cut file reads as %v", got)
	}
	if err := l.Remember([]string{"b"}); err == nil {
		t.Error("Remember wrote over a file it cannot read")
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != `[{"repo_id":"a"` { //nolint:gosec // the test's own temp dir
		t.Errorf("the cut file is now %q, %v", b, err)
	}
}

// addRepo publishes one repository, file:/<id>, in the lake.
func addRepo(t *testing.T, l *Lake, id string) {
	t.Helper()
	r, err := l.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	name, err := r.Table(TableRepositories)
	if err != nil {
		t.Fatal(err)
	}
	w, err := parquet.Create[RepositoryRow](l.Store(), name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(RepositoryRow{RepoID: id, IdentityKey: "file:/" + id}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Publish(t.Context(), ManifestChange{Repos: map[string]RepoState{id: {LastSnapshot: r.ID()}}}); err != nil {
		t.Fatal(err)
	}
}

// The list is this node's own: the new lake gets the names the old one had forgotten and those
// of the repositories that go with it, and keeps none it brought. An old lake that cannot be
// read stops the change.
func TestCarryForgotten(t *testing.T) {
	made := func(ids ...string) string {
		t.Helper()
		var s Settings
		s.SetDefaults()
		s.Dir = filepath.Join(t.TempDir(), "lake")
		l, err := Open(t.Context(), s, Write)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		for _, id := range ids {
			addRepo(t, l, id)
		}
		return s.Dir
	}
	list := func(dir, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, forgottenFile), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const early = `[{"repo_id":"early","identity_key":"file:/early","display_name":"early"}]`
	const brought = `[{"repo_id":"x","identity_key":"file:/x","display_name":"x"}]`
	withList := made("a", "both")
	list(withList, early)
	bare := t.TempDir()
	list(bare, early)
	cut := made("a")
	list(cut, `[{"repo_id":`)
	broken := made("a")
	if err := os.WriteFile(filepath.Join(broken, markerFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, from string
		want       []string
		refused    bool
	}{
		{name: "no folder", from: filepath.Join(t.TempDir(), "none")},
		{name: "a lake with nothing", from: made()},
		{name: "repositories only", from: made("a", "both"), want: []string{"a"}},
		{name: "a list and repositories", from: withList, want: []string{"a", "early"}},
		{name: "a list and no lake", from: bare, want: []string{"early"}},
		{name: "a cut list", from: cut, refused: true},
		{name: "a broken lake", from: broken, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := made("both", "new")
			list(to, brought)
			err := CarryForgotten(t.Context(), tc.from, to)
			if (err != nil) != tc.refused {
				t.Fatalf("err = %v, refused %v", err, tc.refused)
			}
			root, err := os.OpenRoot(to)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			got, err := readForgotten(root)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, f := range got {
				ids = append(ids, f.RepoID)
				if f.IdentityKey != "file:/"+f.RepoID {
					t.Errorf("carried %+v", f)
				}
			}
			if !slices.Equal(ids, tc.want) {
				t.Fatalf("carried %v, want %v", ids, tc.want)
			}
		})
	}
}
