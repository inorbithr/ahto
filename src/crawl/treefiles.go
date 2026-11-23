package crawl

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/0x19/ahto/src/git"
	"github.com/0x19/ahto/src/lake"
)

// listedFile is an entry of `git ls-tree -r` that is not a tree.
type listedFile struct {
	mode, typ string
	oid       git.OID
	path      []byte
}

// baselineListing is the root tree of the baseline commit and every path under it, listed
// once per crawl: textBlobs and tree_files both read it.
type baselineListing struct {
	root  git.OID
	files []listedFile
}

// listBaseline lists the baseline commit's tree with one `git ls-tree -r`, once per
// crawl. It is nil without a baseline.
func (c *crawler) listBaseline(ctx context.Context) (*baselineListing, error) {
	if c.baseline == "" || c.listed != nil {
		return c.listed, nil
	}
	tree := string(c.baseline) + "^{tree}"
	out, err := c.git.Run(ctx, c.mirror, nil, "rev-parse", "--verify", "--end-of-options", tree)
	if err != nil {
		return nil, fmt.Errorf("crawl: finding the baseline tree: %w", err)
	}
	root, _, err := git.ParseOID(strings.TrimSpace(string(out)))
	if err != nil {
		return nil, fmt.Errorf("crawl: finding the baseline tree: %w", err)
	}
	if out, err = c.git.Run(ctx, c.mirror, nil, "ls-tree", "-r", "-z", "--full-tree", string(root)); err != nil {
		return nil, fmt.Errorf("crawl: listing the baseline tree: %w", err)
	}
	l := &baselineListing{root: root}
	// Each entry is "<mode> <type> <id>\t<path>", NUL-terminated.
	for e := range bytes.SplitSeq(out, []byte{0}) {
		meta, path, ok := bytes.Cut(e, []byte{'\t'})
		if f := strings.Fields(string(meta)); ok && len(f) == 3 {
			l.files = append(l.files, listedFile{mode: f[0], typ: f[1], oid: git.OID(f[2]), path: path})
		}
	}
	slices.SortFunc(l.files, func(a, b listedFile) int { return bytes.Compare(a.path, b.path) })
	c.listed = l
	return l, nil
}

// writeTreeFiles writes the tree_files rows of the baseline commit's root tree when this
// run brought that tree. A root tree the lake had before is left to ahto storage derive,
// which flattens the head trees tree_files does not have.
func (c *crawler) writeTreeFiles(ctx context.Context, seen *seenSet) error {
	if c.baseline == "" {
		return nil
	}
	l, err := c.listBaseline(ctx)
	if err != nil || l == nil || seen.in("tree", l.root.Bytes()) {
		return err
	}
	rows := make([]lake.TreeFileRow, 0, len(l.files))
	for _, f := range l.files {
		kind, ok := entryKinds[f.mode]
		if !ok {
			kind = "other"
		}
		row := lake.TreeFileRow{TreeOID: string(l.root), Mode: f.mode, Kind: kind, OID: string(f.oid)}
		row.Path, row.PathRaw = lake.Text(f.path)
		rows = append(rows, row)
	}
	_, err = c.w.treeFiles.Write(rows...)
	return err
}
