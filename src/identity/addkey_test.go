package identity

import (
	"strings"
	"testing"
)

func TestAddKeyCode(t *testing.T) {
	key := append([]byte{1}, make([]byte, 32)...)
	nonce := make([]byte, 32)
	c := AddKeyCode(nonce, key)
	if len(c) != 11 || c[5] != '-' || strings.ToLower(c) != c {
		t.Fatalf("code %q is not xxxxx-xxxxx", c)
	}
	nonce[0] = 1
	if AddKeyCode(nonce, key) == c {
		t.Error("the code does not change with the nonce")
	}
	key[1] = 1
	if AddKeyCode(make([]byte, 32), key) == c {
		t.Error("the code does not change with the key")
	}
	if f := KeyFingerprint(key); len(f) != 19 || f[4] != '-' {
		t.Errorf("fingerprint %q is not four groups of four", f)
	}
}
