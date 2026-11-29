package git

import (
	"encoding/hex"
	"fmt"
	"strings"
)

// Format is a repository's object format.
type Format uint8

const (
	// FormatUnknown is a remote with no refs, where the format cannot be seen.
	FormatUnknown Format = iota
	SHA1
	SHA256
)

// ParseFormat reads "sha1" or "sha256".
func ParseFormat(s string) (Format, error) {
	switch strings.ToLower(s) {
	case "sha1":
		return SHA1, nil
	case "sha256":
		return SHA256, nil
	}
	return FormatUnknown, fmt.Errorf("git: object format %q is not sha1 or sha256", s)
}

func (f Format) String() string {
	switch f {
	case SHA1:
		return "sha1"
	case SHA256:
		return "sha256"
	}
	return "unknown"
}

// HexLen is the length of an id in hex digits: 40 or 64, 0 when unknown.
func (f Format) HexLen() int {
	switch f {
	case SHA1:
		return 40
	case SHA256:
		return 64
	}
	return 0
}

// OID is an object id in lower-case hex.
type OID string

// ParseOID checks a full object id and returns it in lower case with its format.
func ParseOID(s string) (OID, Format, error) {
	var f Format
	switch len(s) {
	case 40:
		f = SHA1
	case 64:
		f = SHA256
	default:
		return "", FormatUnknown, fmt.Errorf("git: %q is not a full object id (40 or 64 hex digits)", s)
	}
	s = strings.ToLower(s)
	if _, err := hex.DecodeString(s); err != nil {
		return "", FormatUnknown, fmt.Errorf("git: %q is not a hex object id", s)
	}
	return OID(s), f, nil
}

// Bytes returns the id as binary.
func (o OID) Bytes() []byte {
	b, _ := hex.DecodeString(string(o))
	return b
}

func (o OID) String() string { return string(o) }

// Format is the id's object format by its length: SHA256 for 64 digits, else SHA1.
func (o OID) Format() Format {
	if len(o) == SHA256.HexLen() {
		return SHA256
	}
	return SHA1
}
