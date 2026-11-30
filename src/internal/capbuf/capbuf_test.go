package capbuf

import (
	"errors"
	"io"
	"strings"
	"testing"
)

// A Buffer keeps the first Max bytes: it cuts the write that crosses Max, or, with Fail,
// refuses it whole, which ends a copy.
func TestBuffer(t *testing.T) {
	b := &Buffer{Max: 5}
	for _, s := range []string{"ab", "cde", "fg"} {
		if n, err := b.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("write %q: %d %v", s, n, err)
		}
	}
	if b.String() != "abcde" || !b.Over() {
		t.Errorf("cut: %q over %t", b.String(), b.Over())
	}

	f := &Buffer{Max: 5, Fail: true}
	if _, err := io.Copy(f, strings.NewReader("abc")); err != nil || f.Over() || string(f.Bytes()) != "abc" {
		t.Errorf("under: %q %t %v", f.Bytes(), f.Over(), err)
	}
	if n, err := f.Write([]byte("def")); n != 0 || !errors.Is(err, ErrFull) || !f.Over() || f.String() != "abc" {
		t.Errorf("fail: %d %v %q", n, err, f.String())
	}

	var zero Buffer
	if n, _ := zero.Write([]byte("x")); n != 1 || zero.String() != "" || !zero.Over() {
		t.Errorf("zero value: %d %q", n, zero.String())
	}
}
