// Package paging is the one paging rule for every list rpc
// (atlas/adr/0004-one-paging-rule-for-every-list-rpc.md): page_size and page_token in,
// next_page_token out. A token is base64url of a one-letter kind, a value and a short hash
// of the request fields that pick the rows (Of); clients pass it back as they got it, and
// a token from another request is refused.
package paging

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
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

// notRows are the request fields that only size a page: they are not part of what a
// token is bound to, so a client may change the page size while it pages.
var notRows = []protoreflect.Name{"page_size", "page_token", "limit"}

// Of is the binding of a request: a short hash of every field that picks the rows,
// which is every field but page_size, page_token and limit. Pass it as bind.
func Of(req proto.Message) string {
	c := proto.Clone(req)
	r := c.ProtoReflect()
	for _, name := range notRows {
		if fd := r.Descriptor().Fields().ByName(name); fd != nil {
			r.Clear(fd)
		}
	}
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(c)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:4])
}

// Args reads page_size (see Size) and an offset page token made for the request bind.
func Args(size int32, token string, def, max int, bind string) (int, int, error) {
	n, err := Size("page_size", size, def, max)
	if err != nil {
		return 0, 0, err
	}
	offset, err := Offset(token, bind)
	return n, offset, err
}

// Encode is a token of the kind that holds value, made for the request bind.
func Encode(kind byte, value, bind string) string {
	return base64.RawURLEncoding.EncodeToString(append([]byte{kind}, value+"."+bind...))
}

// Decode is the value of a token of the kind, "" for no token. A token made for another
// request bind is refused like one this server did not give.
func Decode(kind byte, token, bind string) (string, error) {
	if token == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) < 2 || b[0] != kind {
		return "", ErrToken
	}
	v, got, ok := strings.Cut(string(b[1:]), ".")
	if !ok || got != bind || v == "" {
		return "", ErrToken
	}
	return v, nil
}

// Offset reads an offset token made for the request bind: 0 for none.
func Offset(token, bind string) (int, error) {
	v, err := Decode(KindOffset, token, bind)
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
func Next(offset, size, total int, bind string) string {
	if next := offset + size; next < total {
		return Encode(KindOffset, strconv.Itoa(next), bind)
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
