package paging

import (
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
)

func TestPageTokens(t *testing.T) {
	for _, kind := range []byte{KindOffset, KindCommit, KindAfter} {
		tok := Encode(kind, "abcd1234", "4f55df07")
		if v, err := Decode(kind, "abcd1234", tok); err != nil || v != "4f55df07" {
			t.Fatalf("round trip %c: %q %v", kind, v, err)
		}
	}
	// A token of another kind, a bare value, an empty kind and bad base64 are all refused.
	for _, tok := range []string{Encode(KindOffset, "abcd1234", "7"), "4f55df07", Encode(KindCommit, "abcd1234", ""), "!!", Encode(KindCommit, "ffffffff", "x")} {
		if _, err := Decode(KindCommit, "abcd1234", tok); !errors.Is(err, ErrToken) {
			t.Errorf("Decode(c, %q) = %v, want ErrToken", tok, err)
		}
	}
	if v, err := Decode(KindCommit, "abcd1234", ""); v != "" || err != nil {
		t.Errorf("no token: %q %v", v, err)
	}
	for _, tok := range []string{"3", Encode(KindOffset, "abcd1234", "-1"), Encode(KindOffset, "abcd1234", "x")} {
		if _, err := Offset("abcd1234", tok); !errors.Is(err, ErrToken) {
			t.Errorf("Offset(%q) = %v, want ErrToken", tok, err)
		}
	}
	// Walking a list of 5 by 2 gives offsets 0, 2, 4 and then no token.
	var seen []int
	req := &sourcev1.ListRepositoriesRequest{PageSize: 2}
	for {
		_, off, err := Args(req, 50, 200)
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, off)
		if req.PageToken = Next(req, off, 2, 5); req.PageToken == "" {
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

// A token pages the request that made it: the same filter keeps paging, a bigger or smaller
// page_size is allowed, and another filter, sort or repository is refused (issue 994).
func TestTokenBoundToRequest(t *testing.T) {
	first := &sourcev1.ListRepositoriesRequest{State: "ok", OrderBy: "name", PageSize: 2}
	tok := Next(first, 0, 2, 5)
	if tok == "" {
		t.Fatal("no token")
	}
	same := &sourcev1.ListRepositoriesRequest{State: "ok", OrderBy: "name", PageSize: 2, PageToken: tok}
	if _, off, err := Args(same, 50, 200); err != nil || off != 2 {
		t.Fatalf("same request: offset %d, %v; want 2", off, err)
	}
	resized := &sourcev1.ListRepositoriesRequest{State: "ok", OrderBy: "name", PageSize: 7, PageToken: tok}
	if _, off, err := Args(resized, 50, 200); err != nil || off != 2 {
		t.Fatalf("other page_size: offset %d, %v; want 2", off, err)
	}
	// limit sizes a page like page_size, so it is not part of the scope either.
	h := &sourcev1.ListHistoryRequest{Path: "a", Limit: 3}
	htok := Encode(KindCommit, Scope(h), "abc")
	if v, err := Decode(KindCommit, Scope(&sourcev1.ListHistoryRequest{Path: "a", Limit: 9, PageSize: 2}), htok); err != nil || v != "abc" {
		t.Errorf("other limit: %q %v, want the token accepted", v, err)
	}
	if _, err := Decode(KindCommit, Scope(&sourcev1.ListHistoryRequest{Path: "b", Limit: 3}), htok); !errors.Is(err, ErrToken) {
		t.Errorf("other path: err = %v, want ErrToken", err)
	}
	for name, req := range map[string]*sourcev1.ListRepositoriesRequest{
		"another filter": {State: "needs_attention", OrderBy: "name", PageSize: 2, PageToken: tok},
		"another sort":   {State: "ok", OrderBy: "size", PageSize: 2, PageToken: tok},
		"no filter":      {PageSize: 2, PageToken: tok},
	} {
		if _, _, err := Args(req, 50, 200); !errors.Is(err, ErrToken) {
			t.Errorf("%s: err = %v, want ErrToken", name, err)
		}
	}
	// A token of one rpc is not one of another, even with the same fields set.
	if _, _, err := Args(&sourcev1.ListRefsRequest{PageToken: tok}, 50, 200); !errors.Is(err, ErrToken) {
		t.Errorf("another rpc: err = %v, want ErrToken", err)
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
