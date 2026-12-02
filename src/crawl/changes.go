package crawl

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/go-enry/go-enry/v2/data"

	"github.com/inorbithr/ahto/src/filerole"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/third_party/enry"
)

// Modes of a diff-tree side that are not a file version.
const (
	modeGitlink = "160000"
	modeSymlink = "120000"
)

// pendingVersion is a file version found in changes whose blob is not read yet.
type pendingVersion struct {
	path []byte
	mode string
}

// writeChanges diffs each pair with one diff-tree (atlas/rfc/0004, Changes) and writes its
// changes rows. It returns the new file versions of the new sides, by blob: the lake has
// none of them yet. Every diffed commit goes into the diffed seen index, also one with no
// changes.
func (c *crawler) writeChanges(ctx context.Context, pairs []git.DiffPair, seen *seenSet, n *counts) (map[git.OID][]pendingVersion, error) {
	roots := map[git.OID]bool{}
	for _, p := range pairs {
		if p.Parent == "" {
			roots[p.Commit] = true
		}
	}
	pending := map[git.OID][]pendingVersion{}
	inRun := map[string]bool{}
	var zero int16
	total := int64(len(pairs))
	c.rep.start(StageDiff, total, fmt.Sprintf("%d commits against their first parent", total))
	var done int64
	var last git.OID
	err := c.git.DiffTree(ctx, c.mirror, pairs, func(ch git.Change) error {
		if ch.Commit != last {
			last, done = ch.Commit, done+1
			if c.rep.due() {
				c.rep.tick(done, total, fmt.Sprintf("%d changes", n.changes), false)
			}
		}
		row := lake.ChangeRow{CommitOID: string(ch.Commit), Status: string(ch.Status)}
		if !roots[ch.Commit] {
			row.ParentIdx = &zero
		}
		row.Path, row.PathRaw = lake.Text(ch.Path)
		if ch.OldMode != git.AbsentMode {
			row.OldMode, row.OldOID = lake.Ptr(ch.OldMode), lake.Ptr(string(ch.OldOID))
		}
		if ch.NewMode != git.AbsentMode {
			row.NewMode, row.NewOID = lake.Ptr(ch.NewMode), lake.Ptr(string(ch.NewOID))
		}
		if _, err := c.w.changes.Write(row); err != nil {
			return err
		}
		n.changes++
		if ch.NewMode == git.AbsentMode || ch.NewMode == modeGitlink {
			return nil
		}
		id := seen.fileVersionID(ch.Path, ch.NewOID, ch.NewMode)
		if inRun[string(id)] || seen.in("fileversion", id) {
			return nil
		}
		inRun[string(id)] = true
		seen.addID("fileversion", id)
		pending[ch.NewOID] = append(pending[ch.NewOID], pendingVersion{path: bytes.Clone(ch.Path), mode: ch.NewMode})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("crawl: changes: %w", err)
	}
	c.rep.tick(total, total, fmt.Sprintf("%d changes", n.changes), true)
	for _, p := range pairs {
		seen.add("diffed", p.Commit)
	}
	return pending, nil
}

// readBlobs is pass 2: one cat-file pass over the new blobs and the blobs of the pending
// file versions. It writes a blob row for each new blob and the file_versions and
// submodules rows, reading each content once.
func (c *crawler) readBlobs(ctx context.Context, blobs []git.ObjectInfo, pending map[git.OID][]pendingVersion, seen *seenSet, n *counts) error {
	isNew := make(map[git.OID]bool, len(blobs))
	for _, b := range blobs {
		isNew[b.OID] = true
	}
	ids := slices.Collect(maps.Keys(isNew))
	for o := range pending {
		if !isNew[o] {
			ids = append(ids, o)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	s, err := c.git.OpenStream(ctx, c.mirror)
	if err != nil {
		return err
	}
	limit := c.lake.Settings().Limits.BlobScanBytes
	want := func(i git.ObjectInfo) bool { return i.Size <= limit }
	text, err := c.textBlobs(ctx, len(blobs))
	if err != nil {
		return err
	}
	modules := map[git.OID]bool{}
	got, total := 0, int64(len(ids))
	detail := func() string { return fmt.Sprintf("%d blobs, %d file versions", n.blobs, n.fileVersions) }
	c.rep.start(StageBlobs, total, fmt.Sprintf("%d new blobs, %d with new file versions", len(blobs), len(pending)))
	err = s.Each(ctx, slices.Values(ids), want, func(i git.ObjectInfo, b []byte) error {
		got++
		if c.rep.due() {
			c.rep.tick(int64(got), total, detail(), false)
		}
		if i.Type != "blob" {
			return fmt.Errorf("crawl: object %s has type %q, not blob", i.OID, i.Type)
		}
		if isNew[i.OID] {
			seen.add("blob", i.OID)
			n.blobs++
			if err := c.writeBlob(i, b, text(i.OID)); err != nil {
				return err
			}
		}
		for _, v := range pending[i.OID] {
			if err := c.writeFileVersion(i.OID, v, b); err != nil {
				return err
			}
			n.fileVersions++
			if string(v.path) == ".gitmodules" && v.mode != modeSymlink && !modules[i.OID] {
				modules[i.OID] = true
				if err := c.writeSubmodules(ctx, i.OID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if cerr := s.Close(); err == nil {
		err = cerr
	}
	if err == nil && got != len(ids) {
		err = fmt.Errorf("asked for %d blobs but read %d", len(ids), got)
	}
	if err != nil {
		return fmt.Errorf("crawl: reading blobs: %w", err)
	}
	c.rep.tick(int64(got), total, detail(), true)
	return nil
}

// textBlobs says which new blobs blob_contents may keep, by lake.content.scope: every
// one, none, or those in the tree of the baseline commit. newBlobs is how many new blobs
// the run read; with none, the baseline tree is not listed.
func (c *crawler) textBlobs(ctx context.Context, newBlobs int) (func(git.OID) bool, error) {
	no := func(git.OID) bool { return false }
	switch c.lake.Settings().Content.Scope {
	case lake.ContentAll:
		return func(git.OID) bool { return true }, nil
	case lake.ContentBaseline:
		if c.baseline == "" || newBlobs == 0 {
			return no, nil
		}
		l, err := c.listBaseline(ctx)
		if err != nil {
			return nil, err
		}
		in := map[git.OID]bool{}
		for _, f := range l.files {
			if f.Type == "blob" {
				in[f.OID] = true
			}
		}
		return func(o git.OID) bool { return in[o] }, nil
	}
	return no, nil
}

// writeFileVersion writes a file_versions row with go-enry's language and flags. b is nil
// for a blob above the scan limit; its language then comes from the path alone. A symlink
// has no language; its target is its content when that is valid UTF-8.
func (c *crawler) writeFileVersion(blob git.OID, v pendingVersion, b []byte) error {
	path := string(v.path)
	row := lake.FileVersionRow{
		BlobOID: string(blob), Mode: v.mode,
		IsVendor: enry.IsVendor(path), IsGenerated: enry.IsGenerated(path, b),
		IsTest: enry.IsTest(path), IsDocumentation: enry.IsDocumentation(path),
	}
	row.Path, row.PathRaw = lake.Text(v.path)
	lang := ""
	if v.mode == modeSymlink {
		if b != nil && utf8.Valid(b) {
			row.SymlinkTarget = lake.Ptr(string(b))
		}
	} else {
		lang = enry.GetLanguage(path, b)
		row.Language = lake.OptString(lang)
	}
	row.Role = lake.Ptr(filerole.Of(path, lang, row.IsGenerated))
	_, err := c.w.fileVersions.Write(row)
	return err
}

// writeSubmodules writes the submodules of a .gitmodules blob. A blob git config cannot
// read gives no rows; it does not fail the crawl.
func (c *crawler) writeSubmodules(ctx context.Context, blob git.OID) error {
	subs, err := c.git.Gitmodules(ctx, c.mirror, blob)
	if err != nil {
		return nil //nolint:nilerr // a .gitmodules git cannot parse is data the remote wrote, not a crawl failure
	}
	rows := make([]lake.SubmoduleRow, 0, len(subs))
	for _, m := range subs {
		rows = append(rows, lake.SubmoduleRow{
			GitmodulesBlobOID: string(blob), Name: strings.ToValidUTF8(m.Name, "�"),
			Path: optValid(m.Path), URL: optValid(m.URL), Branch: optValid(m.Branch),
		})
	}
	_, err = c.w.submodules.Write(rows...)
	return err
}

// optValid is s as an optional column, NULL when empty, with invalid UTF-8 replaced.
func optValid(s string) *string { return lake.OptString(strings.ToValidUTF8(s, "�")) }

// writeLanguages writes go-enry's language data when the lake has none from the linguist
// commit this build has.
func (c *crawler) writeLanguages() error {
	type row struct {
		LinguistVersion string `parquet:"linguist_version"`
	}
	old, err := lake.ReadTable[row](c.lake, lake.TableLanguages)
	if err != nil {
		return err
	}
	for _, r := range old {
		if r.LinguistVersion == data.LinguistCommit {
			return nil
		}
	}
	_, err = c.w.languages.Write(languageRows()...)
	return err
}

// languageRows are go-enry's languages, sorted by name.
func languageRows() []lake.LanguageRow {
	rows := make([]lake.LanguageRow, 0, len(data.LanguageInfoByID))
	for _, l := range data.LanguageInfoByID {
		rows = append(rows, lake.LanguageRow{
			Language: l.Name, Type: l.Type.String(), Grp: lake.OptString(l.Group), LinguistVersion: data.LinguistCommit,
		})
	}
	slices.SortFunc(rows, func(a, b lake.LanguageRow) int { return strings.Compare(a.Language, b.Language) })
	return rows
}
