package git

import (
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

func TestParseVersion(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Version
	}{
		{"git version 2.55.0\n", Version{2, 55, 0}},
		{"git version 2.39.5 (Apple Git-154)", Version{2, 39, 5}},
		{"git version 2.56.1.windows.1", Version{2, 56, 1}},
		{"git version 2.42", Version{2, 42, 0}},
		{"git version 2.50.2.vfs.0.1", Version{2, 50, 2}},
	} {
		got, err := ParseVersion(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseVersion(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "hub version 2.14.2", "git version x.y"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Errorf("ParseVersion(%q) gave no error", bad)
		}
	}
}

func TestCheckVersion(t *testing.T) {
	for _, tc := range []struct {
		v     Version
		level CheckLevel
		known bool
	}{
		{Version{2, 41, 9}, CheckError, false},
		{Version{2, 42, 0}, CheckWarn, false},
		{Version{2, 50, 1}, CheckWarn, true},
		{Version{2, 50, 2}, CheckOK, true},
		{Version{2, 51, 2}, CheckWarn, true},
		{Version{2, 51, 3}, CheckOK, true},
		{Version{2, 52, 1}, CheckOK, true},
		{Version{2, 53, 0}, CheckWarn, true},
		{Version{2, 53, 1}, CheckOK, true},
		{Version{2, 54, 0}, CheckWarn, true},
		{Version{2, 54, 1}, CheckOK, true},
		{Version{2, 55, 0}, CheckWarn, true},
		{Version{2, 55, 1}, CheckOK, true},
		{Version{2, 56, 0}, CheckWarn, true},
		{Version{2, 56, 1}, CheckOK, true},
		{Version{3, 0, 0}, CheckOK, true},
	} {
		level, msg := CheckVersion(tc.v)
		if level != tc.level || msg == "" {
			t.Errorf("CheckVersion(%v) = %s %q; want %s", tc.v, level, msg, tc.level)
		}
		if _, known := CVEFixed(tc.v); known != tc.known {
			t.Errorf("CVEFixed(%v) known = %v; want %v", tc.v, known, tc.known)
		}
	}
}

func TestRequireVersion(t *testing.T) {
	ctx := t.Context()
	for v, wantErr := range map[string]bool{"2.41.0": true, "2.55.0": false, "2.56.1": false} {
		r, err := NewRunner(Settings{Binary: gittest.FakeVersion(t, v)}, Target{})
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.RequireVersion(ctx)
		if (err != nil) != wantErr || got.String() != v {
			t.Errorf("RequireVersion with %s = %v, %v", v, got, err)
		}
		if wantErr && !strings.Contains(err.Error(), "2.42.0") {
			t.Errorf("error %q does not name the minimum version", err)
		}
	}
}
