// Package paging is the one paging rule for every list rpc
// (atlas/adr/0004-one-paging-rule-for-every-list-rpc.md): page_size and page_token in,
// next_page_token out. A token is base64url of a one-letter kind (an offset, or a cursor: the
// id of the commit or run the page starts after), a short hash of the request that made it
// (Scope) and a value; clients pass it back as they got it, and a token sent with a different
// request (another repository, filter or sort) is refused.
package paging

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// scopeLen is the length of the hash in a token, in hex digits.
const scopeLen = 8

// Request is a list request that pages: any message with page_size and page_token.
type Request interface {
	proto.Message
	GetPageSize() int32
	GetPageToken() string
}

// Scope is a short hash of what picks the rows of a list request: every field except
// page_size and page_token. A token carries it, so it only pages the request that made it.
// A caller whose request has another size field (limit) clears it on a clone first.
func Scope(req proto.Message) string {
	c := proto.Clone(req)
	m := c.ProtoReflect()
	fields := m.Descriptor().Fields()
	for _, name := range []protoreflect.Name{"page_size", "page_token"} {
		if f := fields.ByName(name); f != nil {
			m.Clear(f)
		}
	}
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(c)
	sum := sha256.Sum256(append([]byte(c.ProtoReflect().Descriptor().FullName()), b...))
	return hex.EncodeToString(sum[:])[:scopeLen]
}

// The kinds of token.
const (
	KindOffset = 'o' // the offset of the next row
	KindCursor = 'c' // the id of the commit or run the next page starts after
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

// Args reads page_size (see Size) and the offset page token of req, which must be the
// request the token was made for.
func Args(req Request, def, max int) (int, int, error) {
	n, err := Size("page_size", req.GetPageSize(), def, max)
	if err != nil {
		return 0, 0, err
	}
	offset, err := Offset(Scope(req), req.GetPageToken())
	return n, offset, err
}

// Encode is a token of the kind that holds value, made for the request with the scope.
func Encode(kind byte, scope, value string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(string(kind) + scope + value))
}

// Decode is the value of a token of the kind made for the scope, "" for no token. A token
// of another kind or another scope is ErrToken.
func Decode(kind byte, scope, token string) (string, error) {
	if token == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) < 1+scopeLen+1 || b[0] != kind || string(b[1:1+scopeLen]) != scope {
		return "", ErrToken
	}
	return string(b[1+scopeLen:]), nil
}

// Offset reads an offset token made for the scope: 0 for none.
func Offset(scope, token string) (int, error) {
	v, err := Decode(KindOffset, scope, token)
	if err != nil || v == "" {
		return 0, err
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, ErrToken
	}
	return n, nil
}

// Next is the token of the page after offset+size of req, empty on the last.
func Next(req proto.Message, offset, size, total int) string {
	if next := offset + size; next < total {
		return Encode(KindOffset, Scope(req), strconv.Itoa(next))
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
