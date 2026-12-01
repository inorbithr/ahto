package query

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// The salt file is made once, read back the same at each start, and refused when it
// is not 64 hex characters.
func TestLoadSalt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "email-salt")
	a, err := loadSalt(path)
	if err != nil || len(a) != 64 {
		t.Fatalf("first load: %d characters, %v", len(a), err)
	}
	b, err := loadSalt(path)
	if err != nil || b != a {
		t.Fatalf("second load is another salt: %v", err)
	}
	if fi, err := os.Stat(filepath.Dir(path)); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Errorf("the salt folder is not private: %v %v", fi.Mode(), err)
	}
	if err := os.WriteFile(path, []byte("short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSalt(path); err == nil {
		t.Error("a bad salt was read")
	}
}

// The CLI's engine is not locked, so its user still reads their own files; the server's
// is, so client SQL reads only the lake's tables through the shadow (ADR 0028). No error
// carries the salt.
func TestShadowLocked(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	w, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	csv := filepath.Join(t.TempDir(), "x.csv")
	if err := os.WriteFile(csv, []byte("a\n1\n2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := "SELECT count(*) FROM read_csv('" + csv + "')"
	if res, _, err := e.Select(t.Context(), read, 1); err != nil || res.Rows[0][0] != int64(2) {
		t.Fatalf("the unlocked engine reads a file: %v %v", res, err)
	}
	if sh, err := e.shadow(t.Context(), []string{lake.TableCommits}); err != nil || !strings.Contains(sh, "author_email") {
		t.Fatalf("no shadow of commits: %q %v", sh, err)
	}
	if err := e.LockDown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Select(t.Context(), read, 1); !errors.Is(err, ErrInvalid) {
		t.Errorf("the locked engine reads a file: %v", err)
	}
	for _, sql := range []string{
		read, "SELECT nope FROM commits", "SELECT author_email + 1 FROM commits",
		"SELECT left(author_email) FROM commits",
		"SELECT * FROM commits WHERE", "SELECT author_email FROM tags",
	} {
		if _, _, err := e.Select(t.Context(), sql, 1); err == nil {
			t.Errorf("%q ran", sql)
		} else if strings.Contains(err.Error(), emailSalt()) || strings.Contains(err.Error(), "sha256") {
			t.Errorf("%q: the error shows the shadow: %v", sql, err)
		}
	}
}
