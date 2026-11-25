package source

import (
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestPageTokens(t *testing.T) {
	for _, kind := range []byte{tokenOffset, tokenCommit} {
		tok := encodeToken(kind, "4f55df07")
		if v, err := decodeToken(kind, tok); err != nil || v != "4f55df07" {
			t.Fatalf("round trip %c: %q %v", kind, v, err)
		}
	}
	// A token of another kind, a bare value, an empty kind and bad base64 are all refused.
	for _, tok := range []string{encodeToken(tokenOffset, "7"), "4f55df07", encodeToken(tokenCommit, ""), "!!"} {
		if _, err := decodeToken(tokenCommit, tok); !errors.Is(err, errToken) {
			t.Errorf("decodeToken(c, %q) = %v, want errToken", tok, err)
		}
	}
	if v, err := decodeToken(tokenCommit, ""); v != "" || err != nil {
		t.Errorf("no token: %q %v", v, err)
	}
	for _, tok := range []string{"3", encodeToken(tokenOffset, "-1"), encodeToken(tokenOffset, "x")} {
		if _, err := pageOffset(tok); !errors.Is(err, errToken) {
			t.Errorf("pageOffset(%q) = %v, want errToken", tok, err)
		}
	}
	// Walking a list of 5 by 2 gives offsets 0, 2, 4 and then no token.
	var seen []int
	for tok := ""; ; {
		off, err := pageOffset(tok)
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, off)
		if tok = nextToken(off, 2, 5); tok == "" {
			break
		}
	}
	if len(seen) != 3 || seen[2] != 4 {
		t.Errorf("offsets %v, want [0 2 4]", seen)
	}
	if got := page([]int{1, 2, 3}, 2, 5); len(got) != 1 || page([]int{1}, 3, 1) != nil {
		t.Errorf("page clipped wrong: %v", got)
	}
}

func TestSizeArg(t *testing.T) {
	cases := []struct {
		n       int32
		want    int
		invalid bool
	}{{0, 50, false}, {1, 1, false}, {200, 200, false}, {201, 0, true}, {-1, 0, true}}
	for _, c := range cases {
		got, err := sizeArg("limit", c.n, 50, 200)
		if c.invalid {
			if status.Code(err) != codes.InvalidArgument || status.Convert(err).Message() != fmt.Sprintf("limit %d is not 0 to 200", c.n) {
				t.Errorf("sizeArg(%d) = %v", c.n, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("sizeArg(%d) = %d, %v; want %d", c.n, got, err, c.want)
		}
	}
}
