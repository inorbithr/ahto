package childenv

import (
	"slices"
	"testing"
)

func TestBuild(t *testing.T) {
	parent := []string{
		"PATH=/bin", "HOME=/h", "AWS_SECRET_ACCESS_KEY=s", "GITHUB_TOKEN=t",
		"LC_ALL=C", "LC_CTYPE=UTF-8", "LANG=en", "TERM=xterm", "noequals", "KEY=old",
	}
	got := Build(parent, []string{"PATH", "HOME", "LC_*", "KEY", "MISSING"}, "KEY=new", "ADDED=1")
	want := []string{"PATH=/bin", "HOME=/h", "LC_ALL=C", "LC_CTYPE=UTF-8", "KEY=new", "ADDED=1"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if got := Build(parent, nil); len(got) != 0 {
		t.Errorf("an empty allow list kept %v", got)
	}
}

func TestBuildFoldsCaseOnWindows(t *testing.T) {
	defer func(f bool) { fold = f }(fold)
	fold = true
	parent := []string{"Path=C:\\bin", "SystemRoot=C:\\Windows", "Secret=s", "Key=old"}
	got := Build(parent, []string{"PATH", "SYSTEMROOT", "KEY"}, "KEY=new")
	want := []string{"Path=C:\\bin", "SystemRoot=C:\\Windows", "KEY=new"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestTools(t *testing.T) {
	got := Tools([]string{"PATH=/bin", "HOME=/h", "GITHUB_TOKEN=x", "MISE_GITHUB_TOKEN=x", "GOAUTH=x",
		"GOFLAGS=-mod=readonly", "MISE_DATA_DIR=/m", "AWS_SECRET_ACCESS_KEY=x", "LC_ALL=C", "NPM_CONFIG__AUTH=x",
		"HTTPS_PROXY=http://p", "SSH_AUTH_SOCK=/s", "noequals"})
	want := []string{"PATH=/bin", "HOME=/h", "GOFLAGS=-mod=readonly", "MISE_DATA_DIR=/m", "LC_ALL=C", "HTTPS_PROXY=http://p"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestLoginInValueIsDropped(t *testing.T) {
	parent := []string{
		"HTTPS_PROXY=http://u:p@proxy:3128", "HTTP_PROXY=http://proxy:3128", "NO_PROXY=localhost",
		"GOPROXY=https://goproxy.io,https://user:pass@corp.example/go|direct", "GOFLAGS=-mod=readonly",
		"HOME=/h", "ALL_PROXY=http://tok@proxy", "http_proxy=user:pass@host:3128", "https_proxy=//u:p@h", "no_proxy=a.example,.b.example",
	}
	want := []string{"HTTP_PROXY=http://proxy:3128", "NO_PROXY=localhost", "GOFLAGS=-mod=readonly", "HOME=/h", "no_proxy=a.example,.b.example"}
	if got := Tools(parent); !slices.Equal(got, want) {
		t.Errorf("Tools got %q\nwant %q", got, want)
	}
	if got := Build(parent, Base); slices.Contains(got, "HTTPS_PROXY=http://u:p@proxy:3128") || slices.Contains(got, "ALL_PROXY=http://tok@proxy") {
		t.Errorf("Build kept a proxy login: %q", got)
	}
}

func TestToolsPass(t *testing.T) {
	parent := []string{"PATH=/bin", "DEPLOY_TOKEN=t", "OTHER_TOKEN=o", "MISE_GITHUB_TOKEN=g"}
	got := Tools(parent, "DEPLOY_TOKEN", "MISE_GITHUB_TOKEN", "ABSENT")
	want := []string{"PATH=/bin", "DEPLOY_TOKEN=t", "MISE_GITHUB_TOKEN=g"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
