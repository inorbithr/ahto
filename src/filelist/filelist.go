// Package filelist is the listing of one tree as `ahto files` prints it, and a cache of
// whole listings in the lake's cache folder. It imports only the standard library and
// packages that do too, so the small `ahto` front binary answers a listing the engine
// saved without starting DuckDB (atlas/studies/0008).
package filelist

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"github.com/0x19/ahto/src/lake/lakedir"
	"github.com/0x19/ahto/src/records"
)

// File is a file of a tree: its path (nil when the name is not UTF-8), mode, kind,
// object id and language (nil when unknown).
type File struct {
	Path     *string `json:"path"`
	Mode     string  `json:"mode"`
	Kind     string  `json:"kind"`
	OID      string  `json:"oid"`
	Language *string `json:"language"`
}

// Filter keeps the files at prefix or under it, as the engine's SQL filter does: one
// trailing "/" is dropped, and "", "/", "." and "./" mean every file. A file whose path
// is nil is kept only for the root. The result is never nil, so json prints [].
func Filter(files []File, prefix string) []File {
	prefix = strings.TrimSuffix(prefix, "/")
	if p := strings.Trim(prefix, "/"); p == "" || p == "." {
		if files == nil {
			return []File{}
		}
		return files
	}
	under := prefix + "/"
	out := make([]File, 0, 16)
	for _, f := range files {
		if f.Path != nil && (*f.Path == prefix || strings.HasPrefix(*f.Path, under)) {
			out = append(out, f)
		}
	}
	return out
}

// Write prints files in format (records.Formats): json and jsonl as File records, text
// and csv as the table PATH, MODE, KIND, OID, LANGUAGE with NULL for a path that is not
// UTF-8 and "-" for an unknown language.
func Write(w io.Writer, format string, files []File) error {
	if !records.Text(format) {
		return records.Write(w, format, files, nil, records.Table{})
	}
	t := records.NewTable(len(files), "PATH", "MODE", "KIND", "OID", "LANGUAGE")
	for _, f := range files {
		path := "NULL"
		if f.Path != nil {
			path = *f.Path
		}
		lang := "-"
		if f.Language != nil && *f.Language != "" {
			lang = *f.Language
		}
		t.Add(path, f.Mode, f.Kind, f.OID, lang)
	}
	return records.Write(w, format, nil, nil, t)
}

// Stamp says which lake and which published manifest a listing was read from, and which
// build of ahto read it. A cached listing is served only while all three still hold.
type Stamp struct {
	Version  string // ahto's version
	LakeID   string // the LAKE marker's lake_id
	Manifest string // the current manifest's file name, as lakedir.Current names it
}

func (s Stamp) line() string { return s.Version + "\t" + s.LakeID + "\t" + s.Manifest + "\n" }

func (s Stamp) ok() bool {
	return s.Version != "" && s.LakeID != "" && s.Manifest != "" &&
		!strings.ContainsAny(s.Version+s.LakeID+s.Manifest, "\t\n")
}

// CurrentStamp reads the stamp of the lake in dir as it is now, for version.
func CurrentStamp(dir, version string) (Stamp, error) {
	data, err := os.ReadFile(filepath.Join(dir, lakedir.Marker))
	if err != nil {
		return Stamp{}, err
	}
	var m struct {
		LakeID string `json:"lake_id"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return Stamp{}, err
	}
	cur, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(lakedir.Current)))
	if err != nil {
		return Stamp{}, err
	}
	s := Stamp{Version: version, LakeID: m.LakeID, Manifest: strings.TrimSpace(string(cur))}
	if !s.ok() {
		return Stamp{}, errors.New("filelist: the lake has no lake id or no published manifest")
	}
	return s, nil
}

const (
	magic = "ahto-files 1\n"
	// Keep is how many listings the cache keeps, the newest by modification time.
	Keep = 8
)

// ErrMiss is Load's error when no listing for the key holds for the stamp.
var ErrMiss = errors.New("filelist: not cached")

// Key names the listing of `files --repo repo --at at`, the flags as given.
func Key(repo, at string) string {
	sum := sha256.Sum256([]byte("ahto-files\x00" + repo + "\x00" + at))
	return hex.EncodeToString(sum[:16])
}

// Path is the cache file of key in the lake in dir.
func Path(dir, key string) string {
	return filepath.Join(dir, lakedir.Cache, "files", key)
}

// Save writes files as the listing of key at stamp, best effort: a lake that cannot be
// written (read-only, full) only means the next call lists the tree again. Then it
// keeps the newest Keep listings.
func Save(dir string, stamp Stamp, key string, files []File) error {
	if !stamp.ok() {
		return nil
	}
	size := len(magic) + len(stamp.line())
	for _, f := range files {
		size += 6 + len(f.Mode) + len(f.Kind) + len(f.OID)
		if f.Path != nil {
			size += len(*f.Path)
		}
		if f.Language != nil {
			size += len(*f.Language)
		}
	}
	buf := make([]byte, 0, size)
	buf = append(buf, magic...)
	buf = append(buf, stamp.line()...)
	for _, f := range files {
		flags := byte(0x40) // never NUL, so a listing has five NULs per file
		if f.Path == nil {
			flags |= 1
		}
		if f.Language == nil {
			flags |= 2
		}
		buf = append(buf, flags)
		for _, s := range [...]*string{f.Path, &f.Mode, &f.Kind, &f.OID, f.Language} {
			if s != nil {
				if strings.IndexByte(*s, 0) >= 0 {
					return errors.New("filelist: a field holds a NUL byte")
				}
				buf = append(buf, *s...)
			}
			buf = append(buf, 0)
		}
	}
	folder := filepath.Join(dir, lakedir.Cache, "files")
	if err := os.MkdirAll(folder, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(folder, ".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(buf)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(folder, key))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	prune(folder)
	return nil
}

// prune removes all but the newest Keep listings in folder, and temporary files a
// crashed Save left.
func prune(folder string) {
	entries, err := os.ReadDir(folder)
	if err != nil || len(entries) <= Keep {
		return
	}
	type aged struct {
		name string
		mod  int64
	}
	var all []aged
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		all = append(all, aged{e.Name(), info.ModTime().UnixNano()})
	}
	slices.SortFunc(all, func(a, b aged) int { return cmp.Compare(b.mod, a.mod) })
	for _, a := range all[min(Keep, len(all)):] {
		_ = os.Remove(filepath.Join(folder, a.name))
	}
}

// Load reads the listing of key from the lake in dir when it was saved at stamp, and
// ErrMiss otherwise. The files' strings share one copy of the file.
func Load(dir string, stamp Stamp, key string) ([]File, error) {
	data, err := os.ReadFile(Path(dir, key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrMiss
		}
		return nil, err
	}
	head := magic + stamp.line()
	if !stamp.ok() || !bytes.HasPrefix(data, []byte(head)) {
		return nil, ErrMiss
	}
	// Every field slices data, which nothing else holds and nothing writes again, so the
	// strings share it instead of a copy (1.6 MB for golang/go).
	rest := unsafe.String(unsafe.SliceData(data[len(head):]), len(data)-len(head)) //nolint:gosec // G103: see above
	n := strings.Count(rest, "\x00") / 5
	files := make([]File, 0, n)
	ptrs := make([]string, 0, 2*n) // what Path and Language point at, one array
	for len(rest) > 0 {
		flags := rest[0]
		if flags&^3 != 0x40 {
			return nil, ErrMiss
		}
		rest = rest[1:]
		var fields [5]string
		for i := range fields {
			end := strings.IndexByte(rest, 0)
			if end < 0 {
				return nil, ErrMiss
			}
			fields[i], rest = rest[:end], rest[end+1:]
		}
		f := File{Mode: fields[1], Kind: fields[2], OID: fields[3]}
		if need := 2 - int(flags&1) - int(flags>>1&1); len(ptrs)+need > cap(ptrs) {
			return nil, ErrMiss
		}
		if flags&1 == 0 {
			ptrs = append(ptrs, fields[0])
			f.Path = &ptrs[len(ptrs)-1]
		}
		if flags&2 == 0 {
			ptrs = append(ptrs, fields[4])
			f.Language = &ptrs[len(ptrs)-1]
		}
		files = append(files, f)
	}
	return files, nil
}
