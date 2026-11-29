package words

import "testing"

func TestCount(t *testing.T) {
	for n, want := range map[int]string{0: "0 graded findings", 1: "1 graded finding", 21: "21 graded findings"} {
		if got := Count(n, "graded finding"); got != want {
			t.Errorf("Count(%d) = %q, want %q", n, got, want)
		}
	}
}
