package source

import (
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/wrapperspb"
)

// sizeOf weighs each kind of cached answer, and a byte-bound lru never passes its bound.
func TestSizeOfAndByteBound(t *testing.T) {
	t.Parallel()
	msg := wrapperspb.String(strings.Repeat("x", 1000))
	for _, c := range []struct {
		v    any
		want int64
	}{
		{[]byte("abcd"), 4}, {"abc", 3}, {true, unknownSize}, {&statsEntry{}, 2048},
		{[]any{[]byte("ab"), msg}, 2 + sizeOf(msg)}, {&analysis{}, unknownSize},
	} {
		if got := sizeOf(c.v); got != c.want {
			t.Errorf("sizeOf(%T) = %d, want %d", c.v, got, c.want)
		}
	}
	if sizeOf(msg) < 1000 {
		t.Errorf("a message of 1000 bytes weighs %d", sizeOf(msg))
	}
	const bound = 16 << 10
	c := newLRU(1000, bound)
	for i := range 200 {
		c.add(fmt.Sprint(i), msg)
		if b := c.c.Stats().Bytes; b > bound {
			t.Fatalf("holds %d bytes, bound %d", b, bound)
		}
	}
	if n := c.c.Stats().Entries; n == 0 || n >= 200 {
		t.Fatalf("entries = %d", n)
	}
}
