package paging

import (
	"encoding/base64"
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

func TestPageTokens(t *testing.T) {
	for _, kind := range []byte{KindOffset, KindCommit} {
		tok := Encode(kind, "4f55df07", "b1")
		if v, err := Decode(kind, tok, "b1"); err != nil || v != "4f55df07" {
			t.Fatalf("round trip %c: %q %v", kind, v, err)
		}
	}
	// A token of another kind, a bare value, an empty kind and bad base64 are all refused.
	for _, tok := range []string{Encode(KindOffset, "7", "b1"), "4f55df07", Encode(KindCommit, "", "b1"), Encode(KindCommit, "4f55df07", "b2"), "!!", base64.RawURLEncoding.EncodeToString([]byte("c4f55df07"))} {
		if _, err := Decode(KindCommit, tok, "b1"); !errors.Is(err, ErrToken) {
			t.Errorf("Decode(c, %q) = %v, want ErrToken", tok, err)
		}
	}
	if v, err := Decode(KindCommit, "", "b1"); v != "" || err != nil {
		t.Errorf("no token: %q %v", v, err)
	}
	for _, tok := range []string{"3", Encode(KindOffset, "-1", "b1"), Encode(KindOffset, "x", "b1")} {
		if _, err := Offset(tok, "b1"); !errors.Is(err, ErrToken) {
			t.Errorf("Offset(%q) = %v, want ErrToken", tok, err)
		}
	}
	// Walking a list of 5 by 2 gives offsets 0, 2, 4 and then no token.
	var seen []int
	for tok := ""; ; {
		off, err := Offset(tok, "b1")
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, off)
		if tok = Next(off, 2, 5, "b1"); tok == "" {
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

func TestTokenBoundToRequest(t *testing.T) {
	a := &taskv1.ListNextRequest{ParentId: "x"}
	b := &taskv1.ListNextRequest{ParentId: "y"}
	// Of ignores page_size and page_token and sees every other field.
	sized := &taskv1.ListNextRequest{ParentId: "x", PageSize: 9, PageToken: "t"}
	if Of(a) != Of(sized) || Of(a) == Of(b) {
		t.Fatalf("Of: %q %q %q", Of(a), Of(sized), Of(b))
	}
	if a.GetPageSize() != 0 || sized.GetPageToken() != "t" {
		t.Fatal("Of changed its request")
	}
	tok := Next(0, 2, 5, Of(a))
	if _, off, err := Args(0, tok, 50, 200, Of(a)); err != nil || off != 2 {
		t.Fatalf("same request: offset %d, %v", off, err)
	}
	// A page size change keeps the same bind, so the token still works.
	if _, off, err := Args(7, tok, 50, 200, Of(sized)); err != nil || off != 2 {
		t.Fatalf("new page size: offset %d, %v", off, err)
	}
	// Another filter refuses it with the one paging error, invalid_argument.
	_, _, err := Args(0, tok, 50, 200, Of(b))
	if !errors.Is(err, ErrToken) || status.Code(err) != codes.InvalidArgument {
		t.Fatalf("other request: %v, want ErrToken", err)
	}
	// A commit token is bound the same way.
	ct := Encode(KindCommit, "4f55df07", Of(a))
	if v, err := Decode(KindCommit, ct, Of(a)); err != nil || v != "4f55df07" {
		t.Fatalf("commit token: %q %v", v, err)
	}
	if _, err := Decode(KindCommit, ct, Of(b)); !errors.Is(err, ErrToken) {
		t.Fatalf("commit token for another request: %v", err)
	}
}
