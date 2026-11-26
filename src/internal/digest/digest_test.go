package digest

import (
	"strings"
	"testing"
)

func TestHex(t *testing.T) {
	const abc = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	for _, tc := range []struct {
		name  string
		size  int
		parts [][]byte
		want  string
	}{
		{"full", Full, [][]byte{[]byte("abc")}, abc},
		{"parts are one run", Full, [][]byte{[]byte("a"), []byte("bc")}, abc},
		{"cut", 16, [][]byte{[]byte("abc")}, abc[:32]},
		{"over 32 keeps all", 99, [][]byte{[]byte("abc")}, abc},
		{"0 keeps all", 0, [][]byte{[]byte("abc")}, abc},
		{"empty", Full, nil, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
	} {
		if got := Hex(tc.size, tc.parts...); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestTagged(t *testing.T) {
	if got, want := Tagged(Full, []byte("abc")), "sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"; got != want {
		t.Errorf("full: %s, want %s", got, want)
	}
	if got, want := Tagged(6, []byte("abc")), "sha256:ba7816bf8f01"; got != want {
		t.Errorf("cut: %s, want %s", got, want)
	}
}

func TestReader(t *testing.T) {
	got, n, err := Reader(strings.NewReader("abc"))
	if err != nil || n != 3 || got != Hex(Full, []byte("abc")) {
		t.Errorf("Reader: %s %d %v", got, n, err)
	}
}
