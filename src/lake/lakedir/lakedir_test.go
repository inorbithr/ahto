package lakedir

import (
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
