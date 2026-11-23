package git

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"strconv"
)

// Ident is an author, committer or tagger line: "Name <email> seconds +hhmm".
type Ident struct {
	Name, Email string
	// TS is Unix seconds and TZ the offset in minutes.
	TS int64
	TZ int16
	// Raw is the whole line after the header name.
	Raw []byte
	// OK is false when the line does not have the shape above; then only Raw is set.
	OK bool
}

// Commit is a parsed commit object.
type Commit struct {
	Tree      OID
	Parents   []OID
	Author    Ident
	Committer Ident
	// Encoding is the encoding header, or "".
	Encoding string
	// Signature is none, gpg, ssh, x509 or unknown, from a gpgsig or gpgsig-sha256 header.
	Signature string
	// MergeTag is true when a mergetag header is present.
	MergeTag bool
	// Extra are the names of other headers, in order.
	Extra []string
	// Message is everything after the blank line.
	Message []byte
}

// TreeEntry is one entry of a tree object. Mode is as written in the object, which for a
// tree is "40000", not "040000".
type TreeEntry struct {
	Mode string
	Name []byte
	OID  OID
}

// Tag is a parsed annotated tag object.
type Tag struct {
	Object OID
	Type   string
	Name   []byte
	// Tagger is nil when the tag has no tagger line.
	Tagger *Ident
	// Message is the message without a trailing signature.
	Message []byte
	// Signature is as for Commit, from a signature block at the end of the message or a
	// gpgsig header.
	Signature string
}

// header walks the headers of a commit or tag: "name value" lines, where a line that
// starts with a space continues the value before it. It returns the message after the
// blank line.
func headers(b []byte, fn func(name string, value []byte) error) ([]byte, error) {
	for len(b) > 0 {
		if b[0] == '\n' {
			return b[1:], nil
		}
		end := bytes.IndexByte(b, '\n')
		if end < 0 {
			return nil, errors.New("a header line has no newline")
		}
		line := b[:end]
		b = b[end+1:]
		// Continuation lines join the value with newlines.
		for len(b) > 0 && b[0] == ' ' {
			next := bytes.IndexByte(b, '\n')
			if next < 0 {
				return nil, errors.New("a header line has no newline")
			}
			line = append(append(line[:len(line):len(line)], '\n'), b[1:next]...)
			b = b[next+1:]
		}
		name, value, ok := bytes.Cut(line, []byte{' '})
		if !ok || len(name) == 0 {
			return nil, fmt.Errorf("header line %q has no name", truncate(line))
		}
		if err := fn(string(name), value); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func truncate(b []byte) []byte {
	if len(b) > 64 {
		return b[:64]
	}
	return b
}

// parseHexOID checks an id of format f written in hex.
func parseHexOID(b []byte, f Format) (OID, error) {
	if len(b) != f.HexLen() {
		return "", fmt.Errorf("%q is not a %s object id", truncate(b), f)
	}
	for _, c := range b {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", fmt.Errorf("%q is not a lower-case hex object id", truncate(b))
		}
	}
	return OID(b), nil
}

// ParseCommit parses a commit object of format f. Headers it does not know go to Extra by
// name; a commit without a valid tree is an error.
func ParseCommit(b []byte, f Format) (Commit, error) {
	var c Commit
	var haveTree, haveAuthor, haveCommitter bool
	msg, err := headers(b, func(name string, v []byte) error {
		var err error
		switch name {
		case "tree":
			if haveTree {
				return errors.New("two tree headers")
			}
			haveTree = true
			c.Tree, err = parseHexOID(v, f)
		case "parent":
			var p OID
			if p, err = parseHexOID(v, f); err == nil {
				c.Parents = append(c.Parents, p)
			}
		case "author":
			if !haveAuthor {
				c.Author, haveAuthor = ParseIdent(v), true
			}
		case "committer":
			if !haveCommitter {
				c.Committer, haveCommitter = ParseIdent(v), true
			}
		case "encoding":
			c.Encoding = string(v)
		case "gpgsig", "gpgsig-sha256":
			c.Signature = signatureKind(v)
		case "mergetag":
			c.MergeTag = true
		default:
			c.Extra = append(c.Extra, name)
		}
		return err
	})
	if err != nil {
		return Commit{}, fmt.Errorf("git: commit: %w", err)
	}
	if !haveTree {
		return Commit{}, errors.New("git: commit: no tree header")
	}
	if c.Signature == "" {
		c.Signature = "none"
	}
	c.Message = msg
	return c, nil
}

// signatureKind names a signature by its armor.
func signatureKind(sig []byte) string {
	switch {
	case bytes.HasPrefix(sig, []byte("-----BEGIN PGP SIGNATURE-----")):
		return "gpg"
	case bytes.HasPrefix(sig, []byte("-----BEGIN SSH SIGNATURE-----")):
		return "ssh"
	case bytes.HasPrefix(sig, []byte("-----BEGIN SIGNED MESSAGE-----")):
		return "x509"
	}
	return "unknown"
}

// ParseIdent parses "Name <email> seconds +hhmm". Like Git it takes the name before the
// first '<', the email up to the last '>' and the date after it.
func ParseIdent(v []byte) Ident {
	id := Ident{Raw: bytes.Clone(v)}
	lt := bytes.IndexByte(v, '<')
	gt := bytes.LastIndexByte(v, '>')
	if lt < 0 || gt < lt {
		return id
	}
	date := bytes.Fields(v[gt+1:])
	if len(date) != 2 {
		return id
	}
	ts, err := strconv.ParseInt(string(date[0]), 10, 64)
	if err != nil {
		return id
	}
	tz, ok := parseTZ(date[1])
	if !ok {
		return id
	}
	id.Name = string(bytes.TrimSpace(v[:lt]))
	id.Email = string(v[lt+1 : gt])
	id.TS, id.TZ, id.OK = ts, tz, true
	return id
}

// parseTZ reads "+hhmm" or "-hhmm" as minutes.
func parseTZ(b []byte) (int16, bool) {
	if len(b) != 5 || (b[0] != '+' && b[0] != '-') {
		return 0, false
	}
	n, err := strconv.Atoi(string(b[1:]))
	if err != nil || n < 0 {
		return 0, false
	}
	m := int16(n/100*60 + n%100) //nolint:gosec // at most 99*60+99, far inside int16
	if b[0] == '-' {
		m = -m
	}
	return m, true
}

// ParseTree yields the entries of a tree object of format f in the order they are
// written. A malformed entry yields an error and ends the sequence.
func ParseTree(b []byte, f Format) iter.Seq2[TreeEntry, error] {
	hashLen := f.HexLen() / 2
	return func(yield func(TreeEntry, error) bool) {
		for len(b) > 0 {
			sp := bytes.IndexByte(b, ' ')
			if sp <= 0 {
				yield(TreeEntry{}, errors.New("git: tree: an entry has no mode"))
				return
			}
			mode := b[:sp]
			for _, c := range mode {
				if c < '0' || c > '7' {
					yield(TreeEntry{}, fmt.Errorf("git: tree: mode %q is not octal", truncate(mode)))
					return
				}
			}
			rest := b[sp+1:]
			nul := bytes.IndexByte(rest, 0)
			if nul < 0 || len(rest) < nul+1+hashLen || hashLen == 0 {
				yield(TreeEntry{}, errors.New("git: tree: an entry is cut short"))
				return
			}
			e := TreeEntry{Mode: string(mode), Name: rest[:nul], OID: OID(hex.EncodeToString(rest[nul+1 : nul+1+hashLen]))}
			b = rest[nul+1+hashLen:]
			if !yield(e, nil) {
				return
			}
		}
	}
}

// ParseTag parses an annotated tag object of format f.
func ParseTag(b []byte, f Format) (Tag, error) {
	var t Tag
	var haveObject bool
	msg, err := headers(b, func(name string, v []byte) error {
		var err error
		switch name {
		case "object":
			haveObject = true
			t.Object, err = parseHexOID(v, f)
		case "type":
			t.Type = string(v)
		case "tag":
			t.Name = bytes.Clone(v)
		case "tagger":
			id := ParseIdent(v)
			t.Tagger = &id
		case "gpgsig", "gpgsig-sha256":
			t.Signature = signatureKind(v)
		}
		return err
	})
	if err != nil {
		return Tag{}, fmt.Errorf("git: tag: %w", err)
	}
	if !haveObject || t.Type == "" {
		return Tag{}, errors.New("git: tag: no object or type header")
	}
	t.Message = msg
	for _, armor := range []string{"-----BEGIN PGP SIGNATURE-----", "-----BEGIN SSH SIGNATURE-----", "-----BEGIN SIGNED MESSAGE-----"} {
		var i int
		if bytes.HasPrefix(msg, []byte(armor)) {
			i = 0
		} else if i = bytes.LastIndex(msg, []byte("\n"+armor)); i >= 0 {
			i++
		} else {
			continue
		}
		t.Signature, t.Message = signatureKind(msg[i:]), msg[:i]
		break
	}
	if t.Signature == "" {
		t.Signature = "none"
	}
	return t, nil
}
