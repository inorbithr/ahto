// Package paging is the one paging rule for every list rpc
// (atlas/adr/0004-one-paging-rule-for-every-list-rpc.md): page_size and page_token in,
// next_page_token out. A token is base64url of a one-letter kind and a value; clients
// pass it back as they got it.
package paging

import (
	"encoding/base64"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The kinds of token.
const (
	KindOffset = 'o' // the offset of the next row
	KindCommit = 'c' // the commit the next page starts after
)

// ErrToken is the one answer to a page token this server did not give.
var ErrToken = status.Error(codes.InvalidArgument, "page_token is not one this server gave")

// Size reads a page size or a cap: 0 is def, 1 to max is taken, more than max is max
// (AIP-158: a size over the maximum is coerced, not refused, so a caller asking for
// everything gets a page and a next_page_token instead of a turn spent on an error), and
// a negative size is an error that names the field.
func Size(field string, n int32, def, max int) (int, error) {
	switch {
	case n == 0:
		return def, nil
	case n < 0:
		return 0, status.Errorf(codes.InvalidArgument, "%s %d is not 0 or more", field, n)
	case int(n) > max:
		return max, nil
	}
	return int(n), nil
}

// Args reads page_size (see Size) and an offset page token.
func Args(size int32, token string, def, max int) (int, int, error) {
	n, err := Size("page_size", size, def, max)
	if err != nil {
		return 0, 0, err
	}
	offset, err := Offset(token)
	return n, offset, err
}

// Encode is a token of the kind that holds value.
func Encode(kind byte, value string) string {
	return base64.RawURLEncoding.EncodeToString(append([]byte{kind}, value...))
}

// Decode is the value of a token of the kind, "" for no token.
func Decode(kind byte, token string) (string, error) {
	if token == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) < 2 || b[0] != kind {
		return "", ErrToken
	}
	return string(b[1:]), nil
}

// Offset reads an offset token: 0 for none.
func Offset(token string) (int, error) {
	v, err := Decode(KindOffset, token)
	if err != nil || v == "" {
		return 0, err
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, ErrToken
	}
	return n, nil
}

// Next is the token of the page after offset+size, empty on the last.
func Next(offset, size, total int) string {
	if next := offset + size; next < total {
		return Encode(KindOffset, strconv.Itoa(next))
	}
	return ""
}

// Slice is s[offset:offset+size], clipped.
func Slice[T any](s []T, offset, size int) []T {
	if offset >= len(s) {
		return nil
	}
	return s[offset:min(offset+size, len(s))]
}
