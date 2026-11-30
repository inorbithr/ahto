package adapters

import (
	"crypto/rand"
	"errors"
	"os"
	"path"
)

// AtomicFile is a file written under a temporary name that appears under name only at
// Commit, so a reader never sees it half written. The temporary name is unique, so two
// writers of one name never share it; the last Commit wins. It ends in ".tmp", which
// recovery removes. The lake, the parquet adapter and the membership log write through it.
type AtomicFile struct {
	*os.File
	root      *os.Root
	name, tmp string
	done      bool
}

// CreateAtomic starts the file name in root.
func CreateAtomic(root *os.Root, name string) (*AtomicFile, error) {
	tmp := name + "." + rand.Text() + ".tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	return &AtomicFile{File: f, root: root, name: name, tmp: tmp}, nil
}

// WriteAtomic writes b to name in root through an AtomicFile.
func WriteAtomic(root *os.Root, name string, b []byte) error {
	return write(root, name, b, (*AtomicFile).Commit)
}

// WriteOnce is WriteAtomic that refuses a name already there, with fs.ErrExist.
func WriteOnce(root *os.Root, name string, b []byte) error {
	return write(root, name, b, (*AtomicFile).CommitOnce)
}

func write(root *os.Root, name string, b []byte, commit func(*AtomicFile) error) error {
	f, err := CreateAtomic(root, name)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Abort()
		return err
	}
	return commit(f)
}

// Commit syncs the file, closes it, renames it to its name and syncs the directory, so
// the rename survives a power loss. On an error the temporary file is removed.
func (f *AtomicFile) Commit() error { return f.commit(f.root.Rename) }

// CommitOnce is Commit through a hard link, which refuses a name already there with
// fs.ErrExist where a rename replaces it: of two writers of one name, exactly one commits.
func (f *AtomicFile) CommitOnce() error {
	err := f.commit(f.root.Link)
	if err == nil {
		_ = f.root.Remove(f.tmp) // the name holds the file now; a leftover ".tmp" is recovery's
	}
	return err
}

func (f *AtomicFile) commit(place func(oldname, newname string) error) (err error) {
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
	if err = place(f.tmp, f.name); err != nil {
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
