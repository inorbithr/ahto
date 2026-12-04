package lakedir

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// One derivation from the data folder serves the lake, its write token and the bundles.
func TestDataFolderNames(t *testing.T) {
	d := t.TempDir()
	t.Setenv("XDG_DATA_HOME", d)
	base := filepath.Join(d, "ahto")
	for name, c := range map[string]struct{ got, want string }{
		"lake":    {Default(), filepath.Join(base, "lake")},
		"token":   {DefaultWriteToken(), filepath.Join(base, "write-token")},
		"bundles": {Bundles("crawls/ahto"), filepath.Join(base, "bundles", "crawls", "ahto")},
	} {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", name, c.got, c.want)
		}
	}
	if DefaultWriteToken() != WriteToken(Default()) {
		t.Error("the default write token is not the one beside the default lake")
	}
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "")
	if Bundles("x") != "" || DefaultWriteToken() != "" {
		t.Error("names without a data folder must be empty")
	}
}

// A token is minted once into a 0600 file in a 0700 folder; a second call reads the same
// token and says it minted nothing; a file with a token already in it is kept.
func TestReadOrMintToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "write-token")
	n := 0
	mint := func() string { n++; return fmt.Sprintf("tok%d", n) }
	tok, minted, err := ReadOrMintToken(path, mint)
	if err != nil || tok != "tok1" || !minted {
		t.Fatalf("first: %q, %v, %v", tok, minted, err)
	}
	tok, minted, err = ReadOrMintToken(path, mint)
	if err != nil || tok != "tok1" || minted || n != 1 {
		t.Fatalf("restart: %q, %v, %v (mints %d)", tok, minted, err, n)
	}
	if got := ReadToken(path); got != "tok1" {
		t.Errorf("ReadToken = %q", got)
	}
	if b, _ := os.ReadFile(path); string(b) != "tok1\n" {
		t.Errorf("file = %q", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Dir(path)); fi.Mode().Perm() != 0o700 {
		t.Errorf("folder mode = %v", fi.Mode().Perm())
	}
	if err := os.WriteFile(path, []byte("  "), 0o600); err != nil {
		t.Fatal(err)
	}
	if tok, minted, err = ReadOrMintToken(path, mint); err != nil || tok != "tok2" || !minted {
		t.Fatalf("blank file: %q, %v, %v", tok, minted, err)
	}
}

// A token file that is a symlink to a file outside its folder is followed, as ReadToken
// does: the existing token is returned and nothing is rewritten.
func TestReadOrMintTokenSymlink(t *testing.T) {
	target := filepath.Join(t.TempDir(), "secrets", "token")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "write-token")
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlinks: %v", err)
	}
	mint := func() string { t.Error("mint called"); return "fresh" }
	tok, minted, err := ReadOrMintToken(path, mint)
	if err != nil || tok != "kept" || minted {
		t.Fatalf("symlink: %q, %v, %v", tok, minted, err)
	}
	if b, _ := os.ReadFile(target); string(b) != "kept\n" {
		t.Errorf("target = %q", b)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("link replaced: %v, %v", fi, err)
	}
}
