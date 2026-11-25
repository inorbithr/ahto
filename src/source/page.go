package source

import (
	"encoding/base64"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Paging, one rule for every list rpc (atlas/adr/0004-one-paging-rule-for-every-list-rpc.md):
// page_size and page_token in, next_page_token out. A token is base64url of a one-letter
// kind and a value; clients pass it back as they got it.

const (
	tokenOffset = 'o' // the offset of the next row
	tokenCommit = 'c' // the commit the next page starts after
)

// errToken is the one answer to a page token this server did not give.
var errToken = status.Error(codes.InvalidArgument, "page_token is not one this server gave")

// sizeArg reads a page size or a cap: 0 is def, 1 to max is taken, anything else is an error
// that names the field.
func sizeArg(field string, n int32, def, max int) (int, error) {
	switch {
	case n == 0:
		return def, nil
	case n < 0 || int(n) > max:
		return 0, status.Errorf(codes.InvalidArgument, "%s %d is not 0 to %d", field, n, max)
	}
	return int(n), nil
}

// pageArgs reads page_size (see sizeArg) and an offset page token.
func pageArgs(size int32, token string, def, max int) (int, int, error) {
	n, err := sizeArg("page_size", size, def, max)
	if err != nil {
		return 0, 0, err
	}
	offset, err := pageOffset(token)
	return n, offset, err
}

func encodeToken(kind byte, value string) string {
	return base64.RawURLEncoding.EncodeToString(append([]byte{kind}, value...))
}

// decodeToken is the value of a token of the kind, "" for no token.
func decodeToken(kind byte, token string) (string, error) {
	if token == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) < 2 || b[0] != kind {
		return "", errToken
	}
	return string(b[1:]), nil
}

// pageOffset reads an offset token: 0 for none.
func pageOffset(token string) (int, error) {
	v, err := decodeToken(tokenOffset, token)
	if err != nil || v == "" {
		return 0, err
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, errToken
	}
	return n, nil
}

// nextToken is the token of the page after offset+size, empty on the last.
func nextToken(offset, size, total int) string {
	if next := offset + size; next < total {
		return encodeToken(tokenOffset, strconv.Itoa(next))
	}
	return ""
}

// page is s[offset:offset+size], clipped.
func page[T any](s []T, offset, size int) []T {
	if offset >= len(s) {
		return nil
	}
	return s[offset:min(offset+size, len(s))]
}
