package git

import (
	"bytes"
	"context"
	"slices"
	"strings"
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
	// Each entry is "<mode> <type> <id>\t<path>".
	err := r.records(ctx, gitDir, nil, 0, func(e []byte) error {
		meta, path, ok := bytes.Cut(e, []byte{'\t'})
		if f := strings.Fields(string(meta)); ok && len(f) == 3 {
			out = append(out, ListedFile{Mode: f[0], Type: f[1], OID: OID(f[2]), Path: bytes.Clone(path)})
		}
		return nil
	}, "ls-tree", "-r", "-z", "--full-tree", "--end-of-options", string(tree))
	slices.SortFunc(out, func(a, b ListedFile) int { return bytes.Compare(a.Path, b.Path) })
	return out, err
}
