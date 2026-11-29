package crawl

import (
	"context"
	"fmt"
	"strings"

	"github.com/inorbithr/ahto/src/git"
)

// baselineListing is every path under the baseline commit's root tree, listed once per
// crawl for textBlobs.
type baselineListing struct{ files []git.ListedFile }

// listBaseline lists the baseline commit's tree with git.ListTree, once per crawl. It is
// nil without a baseline. tree_files is written by query.Derive, which runs after the
// crawl publishes.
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
	files, err := c.git.ListTree(ctx, c.mirror, root)
	if err != nil {
		return nil, fmt.Errorf("crawl: listing the baseline tree: %w", err)
	}
	c.listed = &baselineListing{files: files}
	return c.listed, nil
}
