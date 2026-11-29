package lake

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Check is what Lake.Verify found.
type Check struct {
	// Files and Rows are the data files the manifest names and their rows.
	Files int   `json:"files"`
	Rows  int64 `json:"rows"`
	// Seen is the number of seen indexes and SeenIDs the ids they hold.
	Seen    int   `json:"seen"`
	SeenIDs int64 `json:"seen_ids"`
	// Problems are the ways the files disagree with the manifest; none means it passed.
	Problems []string `json:"problems"`
}

// Verify checks the current manifest against the files on disk: each data file exists and
// its Parquet footer has the rows and its size the bytes the manifest says, and each seen
// index opens with the kind and hash length its key names. Whether a seen index holds
// exactly the ids of its table is a query (query.VerifySeen).
func (l *Lake) Verify() Check {
	m := l.current
	var c Check
	bad := func(format string, a ...any) { c.Problems = append(c.Problems, fmt.Sprintf(format, a...)) }
	for _, t := range slices.Sorted(maps.Keys(m.Tables)) {
		for _, f := range m.Tables[t] {
			c.Files++
			c.Rows += f.Rows
			rows, size, err := l.store.Stat(f.Path)
			switch {
			case err != nil:
				bad("%s: %v", f.Path, err)
			case rows != f.Rows:
				bad("%s: %d rows, the manifest says %d", f.Path, rows, f.Rows)
			case size != f.Bytes:
				bad("%s: %d bytes, the manifest says %d", f.Path, size, f.Bytes)
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(m.Seen)) {
		name := m.Seen[key]
		c.Seen++
		kind, hashLen, ok := ParseSeenKey(key)
		if !ok {
			bad("seen key %q is not a kind and a hash format", key)
			continue
		}
		s, err := OpenSeen(l.root, name)
		if err != nil {
			bad("%s: %v", name, err)
			continue
		}
		c.SeenIDs += int64(s.Count())
		if s.Kind() != kind || s.HashLen() != hashLen {
			bad("%s: kind %d with %d-byte ids, the key %s says kind %d with %d-byte ids", name, s.Kind(), s.HashLen(), key, kind, hashLen)
		}
		_ = s.Close()
	}
	return c
}

// ParseSeenKey splits a SeenKey such as "commit-sha1" into its kind and hash length in
// bytes.
func ParseSeenKey(key string) (SeenKind, int, bool) {
	name, format, ok := strings.Cut(key, "-")
	if !ok {
		return 0, 0, false
	}
	hashLen := map[string]int{"sha1": 20, "sha256": 32}[format]
	if strings.HasPrefix(name, DerivedPrefix) && hashLen > 0 {
		return SeenFunction, hashLen, true
	}
	for _, k := range SeenKinds {
		if k.Name == name && hashLen > 0 {
			return k.Kind, hashLen, true
		}
	}
	return 0, 0, false
}
