package lake

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
)

// orphanAge is how old an unreferenced file must be before recovery deletes it. A reader
// that opened an older manifest a moment ago may still be reading its files.
const orphanAge = time.Hour

// manifestSeqs returns the sequence numbers of the manifest files, in order.
func manifestSeqs(fsys fs.FS) ([]int64, error) {
	entries, err := fs.ReadDir(fsys, manifestDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var seqs []int64
	for _, e := range entries {
		if seq, ok := parseManifestName(e.Name()); ok && e.Type().IsRegular() {
			seqs = append(seqs, seq)
		}
	}
	slices.Sort(seqs)
	return seqs, nil
}

// recoverLake puts a lake back in order after a crash; the caller holds the write lock
// (atlas/rfc/0004, Crash safety):
//
//  1. When manifest/current is missing or names a bad manifest, the highest valid
//     manifest becomes current. A manifest above current was never committed and goes.
//  2. runs/ and tmp/ are emptied: a run that did not publish is dropped whole.
//  3. Data and seen files that neither current nor its parent names, and that are older
//     than an hour, are deleted; so are manifests older than the parent.
func recoverLake(root *os.Root, lakeID string, now time.Time) error {
	cur, err := recoverCurrent(root, lakeID)
	if err != nil {
		return err
	}
	for _, d := range []string{runsDir, tmpDir} {
		if err := emptyDir(root, d); err != nil {
			return fmt.Errorf("lake: recovery: %w", err)
		}
	}
	keep := map[string]bool{}
	for _, n := range cur.names() {
		keep[n] = true
	}
	if cur.ParentSeq > 0 {
		if parent, err := readManifest(root, manifestName(cur.ParentSeq), lakeID); err == nil {
			for _, n := range parent.names() {
				keep[n] = true
			}
		}
	}
	old := now.Add(-orphanAge)
	for _, d := range []string{dataDir, indexDir} {
		err := fs.WalkDir(root.FS(), d, func(name string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || keep[name] {
				return err
			}
			return removeIfOlder(root, name, old)
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("lake: recovery: %w", err)
		}
	}
	entries, err := fs.ReadDir(root.FS(), manifestDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("lake: recovery: %w", err)
	}
	for _, e := range entries {
		name := path.Join(manifestDir, e.Name())
		seq, ok := parseManifestName(e.Name())
		switch {
		case strings.HasSuffix(e.Name(), ".tmp"):
			err = root.Remove(name)
		case ok && seq > cur.Seq:
			err = root.Remove(name)
		case ok && seq < cur.ParentSeq:
			err = removeIfOlder(root, name, old)
		default:
			err = nil
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("lake: recovery: %w", err)
		}
	}
	return nil
}

// recoverCurrent returns the current manifest, choosing and recording the highest valid
// one when manifest/current is missing or bad.
func recoverCurrent(root *os.Root, lakeID string) (Manifest, error) {
	cur, err := loadCurrent(root, lakeID)
	if err == nil {
		return cur, nil
	}
	seqs, serr := manifestSeqs(root.FS())
	if serr != nil {
		return Manifest{}, fmt.Errorf("lake: recovery: %w", serr)
	}
	for i := len(seqs) - 1; i >= 0; i-- {
		m, merr := readManifest(root, manifestName(seqs[i]), lakeID)
		if merr != nil {
			continue
		}
		if werr := atomicfile.WriteInShared(root, currentFile, []byte(manifestName(m.Seq)+"\n")); werr != nil {
			return Manifest{}, fmt.Errorf("lake: recovery: %w", werr)
		}
		return m, nil
	}
	if len(seqs) == 0 {
		return emptyManifest(lakeID), nil
	}
	return Manifest{}, fmt.Errorf("lake: recovery: no valid manifest; %w", err)
}

// emptyDir deletes everything inside dir, except in tmp/ the spill folders of a process that
// runs (SpillOwner): a gateway's engine spills there while a crawl opens the lake to write.
func emptyDir(root *os.Root, dir string) error {
	entries, err := fs.ReadDir(root.FS(), dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if pid, ok := SpillOwner(e.Name()); ok && dir == tmpDir && PidAlive(pid) {
			continue
		}
		if err := root.RemoveAll(path.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// removeIfOlder deletes name when it was last changed before t.
func removeIfOlder(root *os.Root, name string, t time.Time) error {
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if info.ModTime().Before(t) {
		return root.Remove(name)
	}
	return nil
}
