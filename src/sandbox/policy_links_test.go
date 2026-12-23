package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A folder on the way to a protected path can be a link, as /home is on some systems and /var is on
// macOS. A project beside the protected path is no part of it.
func TestPolicyLinkedHome(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, link := filepath.Join(base, "var", "home", "u"), filepath.Join(base, "home")
	work, data, certs := filepath.Join(target, "project"), filepath.Join(target, "data"), filepath.Join(target, "certs")
	if err := errors.Join(os.MkdirAll(work, 0o700), os.MkdirAll(data, 0o700), os.MkdirAll(certs, 0o700),
		os.WriteFile(filepath.Join(certs, "a.pem"), nil, 0o600),
		os.Symlink(filepath.Join(base, "var", "home"), link)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(base, "elsewhere"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "elsewhere", "data"))
	t.Setenv("TMPDIR", filepath.Join(base, "tmp"))
	viaLink := func(p string) string { return filepath.Join(link, "u", p) }
	for name, c := range map[string]struct {
		write, protected string
		refused          bool
	}{
		"control: project, data by its real name": {work, data, false},
		"control: data itself, by its real name":  {data, data, true},
		"data itself, named by the link":          {data, viaLink("data"), true},
		"project beside data named by the link":   {work, viaLink("data"), false},
	} {
		t.Run("Validate/"+name, func(t *testing.T) {
			err := Policy{Version: PolicyVersion, Write: []string{c.write}}.Validate(c.protected)
			if (err != nil) != c.refused {
				t.Errorf("refused %v, want %v: %v", err != nil, c.refused, err)
			}
		})
	}
	for name, c := range map[string]struct {
		write   string
		refused bool
	}{
		"project beside a certificate named by the link": {work, false},
		"the certificate's folder":                       {certs, true},
	} {
		t.Run("WritesNone/"+name, func(t *testing.T) {
			err := Policy{Version: PolicyVersion, Write: []string{c.write}}.WritesNone(viaLink("certs/a.pem"))
			if (err != nil) != c.refused {
				t.Errorf("refused %v, want %v: %v", err != nil, c.refused, err)
			}
		})
	}
	t.Run("a home folder that is a link", func(t *testing.T) {
		t.Setenv("HOME", filepath.Join(link, "u"))
		t.Setenv("XDG_DATA_HOME", "")
		if err := (Policy{Version: PolicyVersion, Write: []string{work}}).Validate(); err != nil {
			t.Errorf("a project in the home folder is refused: %v", err)
		}
	})
}
