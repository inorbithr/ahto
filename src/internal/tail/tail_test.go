package tail

import "testing"

func TestBufferKeepsTheEnd(t *testing.T) {
	b := &Buffer{Max: 5}
	if b.Suffix() != "" {
		t.Fatalf("empty suffix %q", b.Suffix())
	}
	for _, s := range []string{"abc", "defg", "h\n"} {
		if n, err := b.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("write %q: %d %v", s, n, err)
		}
	}
	if b.String() != "efgh" || b.Suffix() != ": efgh" {
		t.Fatalf("kept %q", b.String())
	}
	var zero Buffer
	_, _ = zero.Write([]byte("x"))
	if zero.String() != "" {
		t.Fatalf("zero value kept %q", zero.String())
	}
}
