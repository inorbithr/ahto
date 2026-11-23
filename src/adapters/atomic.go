package adapters

import (
	"errors"
	"os"
	"path"
)

// AtomicFile is a file written as name+".tmp" that appears under name only at Commit,
// so a reader never sees it half written. The lake's manifests and seen indexes and the
// parquet adapter's files are all written through it.
type AtomicFile struct {
	*os.File
	root      *os.Root
	name, tmp string
	done      bool
}

// CreateAtomic starts the file name in root.
func CreateAtomic(root *os.Root, name string) (*AtomicFile, error) {
	tmp := name + ".tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return nil, err
	}
	return &AtomicFile{File: f, root: root, name: name, tmp: tmp}, nil
}

// Commit syncs the file, closes it, renames it to its name and syncs the directory, so
// the rename survives a power loss. On an error the temporary file is removed.
func (f *AtomicFile) Commit() (err error) {
	if f.done {
		return errors.New("atomic file already finished")
	}
	f.done = true
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = f.root.Remove(f.tmp)
		}
	}()
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = f.root.Rename(f.tmp, f.name); err != nil {
		return err
	}
	return SyncDir(f.root, path.Dir(f.name))
}

// Abort closes and removes the temporary file; nothing appears under the name. Abort
// after Commit does nothing.
func (f *AtomicFile) Abort() error {
	if f.done {
		return nil
	}
	f.done = true
	cerr := f.Close()
	if err := f.root.Remove(f.tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return cerr
}

// SyncDir fsyncs a directory of root so a rename in it survives a power loss.
func SyncDir(root *os.Root, dir string) error {
	d, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}
