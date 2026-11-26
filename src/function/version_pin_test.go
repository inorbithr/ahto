package function

import "testing"

// Version is a stored module identity: the value must not move when its code does.
func TestVersionPinned(t *testing.T) {
	if got, want := Version([]byte("\x00asm\x01\x00\x00\x00")), "sha256:93a44bbb96c751218e4c00d479e4c14358122a389acca16205b1e4d0dc5f9476"; got != want {
		t.Errorf("Version = %s, want %s", got, want)
	}
}
