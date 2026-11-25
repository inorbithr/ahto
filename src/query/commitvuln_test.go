package query

import "testing"

// The repo URLs of GIT ranges as the feeds write them, and the crawls they should match.
func TestRangeRepoKey(t *testing.T) {
	for _, c := range []struct{ url, want string }{
		{"https://git.kernel.org/pub/scm/linux/kernel/git/stable/linux.git", "linux"},
		{"https://git.kernel.org/pub/scm/linux/kernel/git/stable/linux.git/", "linux"},
		{"https://git.kernel.org/pub/scm/linux/kernel/git/torvalds/linux.git", "linux"},
		{"https://github.com/torvalds/linux", "linux"},
		{"git@github.com:torvalds/linux.git", "linux"},
		{"https://go.googlesource.com/go", "github.com/golang/go"},
		{"https://go.googlesource.com/net", "github.com/golang/net"},
		{"https://github.com/golang/go", "github.com/golang/go"},
		{"https://github.com/Rust-Lang/Rust.git", "github.com/rust-lang/rust"},
		{"", ""},
	} {
		if got := rangeRepoKey(c.url); got != c.want {
			t.Errorf("rangeRepoKey(%q) = %q, want %q", c.url, got, c.want)
		}
	}
}
