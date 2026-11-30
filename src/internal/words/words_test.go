package words

import "testing"

func TestCount(t *testing.T) {
	for n, want := range map[int]string{0: "0 graded findings", 1: "1 graded finding", 21: "21 graded findings"} {
		if got := Count(n, "graded finding"); got != want {
			t.Errorf("Count(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestClip(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"exactly10!", 10, "exactly10!"},
		{"longer than ten", 10, "longer tha..."},
		{"aé", 2, "a..."}, // é is two bytes; the cut does not split it
		{"", 0, ""},
	} {
		if got := Clip(c.s, c.n); got != c.want {
			t.Errorf("Clip(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}
