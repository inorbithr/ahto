package paging

import (
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestPageTokens(t *testing.T) {
	for _, kind := range []byte{KindOffset, KindCommit} {
		tok := Encode(kind, "4f55df07")
		if v, err := Decode(kind, tok); err != nil || v != "4f55df07" {
			t.Fatalf("round trip %c: %q %v", kind, v, err)
		}
	}
	// A token of another kind, a bare value, an empty kind and bad base64 are all refused.
	for _, tok := range []string{Encode(KindOffset, "7"), "4f55df07", Encode(KindCommit, ""), "!!"} {
		if _, err := Decode(KindCommit, tok); !errors.Is(err, ErrToken) {
			t.Errorf("Decode(c, %q) = %v, want ErrToken", tok, err)
		}
	}
	if v, err := Decode(KindCommit, ""); v != "" || err != nil {
		t.Errorf("no token: %q %v", v, err)
	}
	for _, tok := range []string{"3", Encode(KindOffset, "-1"), Encode(KindOffset, "x")} {
		if _, err := Offset(tok); !errors.Is(err, ErrToken) {
			t.Errorf("Offset(%q) = %v, want ErrToken", tok, err)
		}
	}
	// Walking a list of 5 by 2 gives offsets 0, 2, 4 and then no token.
	var seen []int
	for tok := ""; ; {
		off, err := Offset(tok)
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, off)
		if tok = Next(off, 2, 5); tok == "" {
			break
		}
	}
	if len(seen) != 3 || seen[2] != 4 {
		t.Errorf("offsets %v, want [0 2 4]", seen)
	}
	if got := Slice([]int{1, 2, 3}, 2, 5); len(got) != 1 || Slice([]int{1}, 3, 1) != nil {
		t.Errorf("page clipped wrong: %v", got)
	}
}

func TestSizeArg(t *testing.T) {
	cases := []struct {
		n       int32
		want    int
		invalid bool
	}{{0, 50, false}, {1, 1, false}, {200, 200, false}, {201, 200, false}, {1 << 30, 200, false}, {-1, 0, true}}
	for _, c := range cases {
		got, err := Size("limit", c.n, 50, 200)
		if c.invalid {
			if status.Code(err) != codes.InvalidArgument || status.Convert(err).Message() != fmt.Sprintf("limit %d is not 0 or more", c.n) {
				t.Errorf("Size(%d) = %v", c.n, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("Size(%d) = %d, %v; want %d", c.n, got, err, c.want)
		}
	}
}
