package sandbox

import (
	"slices"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	ok := ExecRequest{Argv: []string{"git", "--version"}, Env: []string{"PATH=/usr/bin"}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid request refused: %v", err)
	}
	empty := ExecRequest{Argv: []string{"true"}, Env: []string{}}
	if err := empty.Validate(); err != nil {
		t.Fatalf("an empty, non-nil env is valid: %v", err)
	}
	for name, r := range map[string]ExecRequest{
		"no argv":      {Env: []string{}},
		"empty prog":   {Argv: []string{""}, Env: []string{}},
		"nil env":      {Argv: []string{"true"}},
		"bad env":      {Argv: []string{"true"}, Env: []string{"NOEQUALS"}},
		"empty name":   {Argv: []string{"true"}, Env: []string{"=x"}},
		"twice":        {Argv: []string{"true"}, Env: []string{"A=1", "A=2"}},
		"nul in env":   {Argv: []string{"true"}, Env: []string{"A=1\x00B=2"}},
		"nul in argv":  {Argv: []string{"true", "a\x00b"}, Env: []string{}},
		"relative dir": {Argv: []string{"true"}, Env: []string{}, Dir: "work"},
		"neg timeout":  {Argv: []string{"true"}, Env: []string{}, Timeout: -1},
	} {
		if err := r.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestEnvInheritsNothingByDefault(t *testing.T) {
	parent := []string{"PATH=/bin", "AWS_SECRET_ACCESS_KEY=s", "LC_ALL=C"}
	if got := Env(parent, nil); got == nil || len(got) != 0 {
		t.Errorf("Env with no allow list = %#v, want an empty non-nil list", got)
	}
	got := Env(parent, []string{"PATH", "LC_*"}, "HOME=/work")
	want := []string{"PATH=/bin", "LC_ALL=C", "HOME=/work"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	for _, kv := range got {
		if strings.HasPrefix(kv, "AWS_") {
			t.Errorf("secret leaked: %s", kv)
		}
	}
}

func TestWithEnvReplaces(t *testing.T) {
	env := []string{"PATH=/bin", "HTTPS_PROXY=http://evil", "A=1"}
	got := WithEnv(env, "HTTPS_PROXY=http://127.0.0.1:3128")
	want := []string{"PATH=/bin", "A=1", "HTTPS_PROXY=http://127.0.0.1:3128"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if err := (ExecRequest{Argv: []string{"x"}, Env: got}).Validate(); err != nil {
		t.Errorf("WithEnv made an invalid env: %v", err)
	}
}

func TestCleanPath(t *testing.T) {
	for in, want := range map[string]string{"/work/a": "/work/a", "/work/../etc/x": "/etc/x", "/a//b/": "/a/b"} {
		if got, err := CleanPath(in); err != nil || got != want {
			t.Errorf("CleanPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "work/a", "/", "/..", "/a\x00b"} {
		if _, err := CleanPath(in); err == nil {
			t.Errorf("CleanPath(%q) accepted", in)
		}
	}
}

func TestValidID(t *testing.T) {
	for _, id := range []string{"a", "sbx-01", strings.Repeat("a", 60)} {
		if !ValidID(id) {
			t.Errorf("ValidID(%q) = false", id)
		}
	}
	for _, id := range []string{"", "-a", "a/b", "..", "a b", "a_b", strings.Repeat("a", 61)} {
		if ValidID(id) {
			t.Errorf("ValidID(%q) = true", id)
		}
	}
}
