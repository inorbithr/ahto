package digest

import "testing"

func TestHex(t *testing.T) {
	const abc = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	for _, tc := range []struct {
		name  string
		size  int
		parts [][]byte
		want  string
	}{
		{"full", 0, [][]byte{[]byte("abc")}, abc},
		{"parts are one run", 0, [][]byte{[]byte("a"), []byte("bc")}, abc},
		{"cut", 16, [][]byte{[]byte("abc")}, abc[:32]},
		{"over 32 keeps all", 99, [][]byte{[]byte("abc")}, abc},
		{"empty", 0, nil, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
	} {
		if got := Hex(tc.size, tc.parts...); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}
