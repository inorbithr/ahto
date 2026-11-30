package function

import (
	"testing"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
)

// TestDigestsPinned: run inputs are cached by these digests, so their bytes must not move.
func TestDigestsPinned(t *testing.T) {
	if got := argsDigest(nil); got != "" {
		t.Errorf("argsDigest(nil) = %q, want empty", got)
	}
	if got, want := argsDigest(map[string]string{"b": "2", "a": "1"}), "sha256:78ab0f890bfb82c366ae95a898bf2f8acb226f0da44a67cd8e99c9741463f638"; got != want {
		t.Errorf("argsDigest = %s, want %s", got, want)
	}
	tmpl := &functionv1.RunRequest{Args: map[string]string{"a": "1"}}
	if got, want := requestDigest(tmpl, []byte("input")), "sha256:88daf67727d56b8896a6408c46688b83ea62dcdd61f072a94da98462ef147c6d"; got != want {
		t.Errorf("requestDigest = %s, want %s", got, want)
	}
}
