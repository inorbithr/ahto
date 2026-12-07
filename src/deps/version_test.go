package deps

import "testing"

// Kernel releases order by number, a -rc release before its release, a 7.3 head past 7.2.10.
func TestCompareKernel(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"7.3.0-rc2", "7.2.10", 1},
		{"7.3.0-rc2", "7.3.0", -1},
		{"7.3.0-rc2", "7.3.0-rc10", -1},
		{"7.2.5", "7.2.10", -1},
		{"6.19.0", "6.19", 0},
		{"5.4.0", "6.1.1", -1},
		{"0", "5.4.0", -1},
	} {
		if got := Compare(Linux, c.a, c.b); got != c.want {
			t.Errorf("Compare(Linux, %q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
	if _, ok := ParseKernel("7.3-rc2-dirty"); ok {
		t.Error("a dirty tree release is not read")
	}
}
