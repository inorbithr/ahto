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
	if _, err := w.Write(RepositoryRow{RepoID: "b", IdentityKey: "file:/b"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Publish(t.Context(), ManifestChange{Repos: map[string]RepoState{"b": {LastSnapshot: r.ID()}}}); err != nil {
		t.Fatal(err)
	}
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

// The list is this node's own: the new directory gets the old one's, and keeps none of
// its own.
func TestCarryForgotten(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	read := func() string {
		b, _ := os.ReadFile(filepath.Join(to, "forgotten.json"))
		return string(b)
	}
	write := func(dir, s string) {
		if err := os.WriteFile(filepath.Join(dir, "forgotten.json"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(to, "brought")
	if err := CarryForgotten(from, to); err != nil || read() != "" {
		t.Fatalf("no list here: %v %q", err, read())
	}
	write(from, "ours")
	write(to, "brought")
	if err := CarryForgotten(from, to); err != nil || read() != "ours" {
		t.Fatalf("with a list: %v %q", err, read())
	}
}
