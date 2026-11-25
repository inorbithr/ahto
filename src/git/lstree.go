package git

import (
	"bytes"
	"context"
	"slices"
)

// EntryKinds is the kind of a tree entry by its mode, as the lake's tree_entries and
// tree_files have it. Any other mode is "other".
var EntryKinds = map[string]string{
	"100644": "file", "100755": "exec", "120000": "symlink", "040000": "tree", "160000": "gitlink",
}

// ListedFile is an entry of `git ls-tree -r` that is not a tree: mode, type (blob or
// commit), id and the path from the root, as bytes.
type ListedFile struct {
	Mode, Type string
	OID        OID
	Path       []byte
}

// Kind is the entry's kind in EntryKinds, "other" for a mode it does not have.
func (f ListedFile) Kind() string {
	if k, ok := EntryKinds[f.Mode]; ok {
		return k
	}
	return "other"
}

// ListTree lists every path under the tree tree that is not a tree, with one
// `git ls-tree -r -z --full-tree`, sorted by path bytes.
func (r *Runner) ListTree(ctx context.Context, gitDir string, tree OID) ([]ListedFile, error) {
	var out []ListedFile
	err := r.EachListed(ctx, gitDir, tree, func(e Listed) error {
		out = append(out, ListedFile{Mode: e.ModeString(), Type: e.TypeString(), OID: OID(e.OID), Path: bytes.Clone(e.Path)})
		return nil
	})
	slices.SortFunc(out, func(a, b ListedFile) int { return bytes.Compare(a.Path, b.Path) })
	return out, err
}

// Listed is one entry of `git ls-tree -r` as EachListed hands it: slices of git's
// output, valid only during the call.
type Listed struct {
	Mode, Type, OID, Path []byte
}

// ModeString is the mode as a string, without an allocation for the modes in
// EntryKinds.
func (e Listed) ModeString() string {
	switch string(e.Mode) {
	case "100644":
		return "100644"
	case "100755":
		return "100755"
	case "120000":
		return "120000"
	case "040000":
		return "040000"
	case "160000":
		return "160000"
	}
	return string(e.Mode)
}

// TypeString is the type, blob or commit, as a string, without an allocation for those
// two.
func (e Listed) TypeString() string {
	switch string(e.Type) {
	case "blob":
		return "blob"
	case "commit":
		return "commit"
	}
	return string(e.Type)
}

// Kind is the entry's kind in EntryKinds, "other" for a mode it does not have.
func (e Listed) Kind() string {
	if k, ok := EntryKinds[string(e.Mode)]; ok {
		return k
	}
	return "other"
}

// EachListed hands fn every path under the tree tree that is not a tree, in git's
// order (by path bytes), as `git ls-tree -r -z --full-tree` lists them. It allocates
// nothing per entry: what fn keeps, it copies. An error from fn stops the listing.
func (r *Runner) EachListed(ctx context.Context, gitDir string, tree OID, fn func(Listed) error) error {
	// Each entry is "<mode> SP <type> SP <id> TAB <path>".
	return r.records(ctx, gitDir, nil, 0, func(e []byte) error {
		meta, path, ok := bytes.Cut(e, []byte{'\t'})
		if !ok {
			return nil
		}
		mode, rest, ok1 := bytes.Cut(meta, []byte{' '})
		typ, oid, ok2 := bytes.Cut(rest, []byte{' '})
		if !ok1 || !ok2 || len(mode) == 0 || len(typ) == 0 || len(oid) == 0 {
			return nil
		}
		return fn(Listed{Mode: mode, Type: typ, OID: oid, Path: path})
	}, "ls-tree", "-r", "-z", "--full-tree", "--end-of-options", string(tree))
}
