// Package atomicfile writes a file under a temporary name and gives it its name in one
// rename, so a reader or a crash sees the old file or the new one, never half of it. The
// file and its folder are synced first, so the new name survives a power loss.
//
// Every durable file write in ahto goes through this package: by path (Write, WriteFunc)
// or inside an *os.Root (File, WriteIn, WriteOnce), which keeps a name from leaving the
// folder it was opened on.
package atomicfile

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// File is a file written under a temporary name that appears under its name only at
// Commit. The temporary name is unique, so two writers of one name never share it; the
// last Commit wins. It is hidden, next to the name, and ends in ".tmp", which recovery
// removes.
type File struct {
	*os.File
	root      *os.Root
	name, tmp string
	done      bool
}

// Create starts the file name in root. It is readable by its owner only.
func Create(root *os.Root, name string) (*File, error) { return create(root, name, 0o600) }

// CreateShared is Create for a file its group may read (0640, less the process's umask): the
// lake's files, which a second user reads through a group (the bundle timer, RFC 0044).
func CreateShared(root *os.Root, name string) (*File, error) { return create(root, name, 0o640) }

func create(root *os.Root, name string, mode os.FileMode) (*File, error) {
	dir, base := filepath.Split(name)
	tmp := dir + "." + base + "." + rand.Text() + ".tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return nil, err
	}
	return &File{File: f, root: root, name: name, tmp: tmp}, nil
}

// Write replaces path with b. The folder must exist.
func Write(path string, b []byte) error { return WriteFunc(path, bytesOf(b)) }

// WriteFunc replaces path with what write writes. When write fails, path is left as it was.
func WriteFunc(path string, write func(io.Writer) error) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return writeFunc(root, filepath.Base(path), write, (*File).Commit)
}

// WriteIn replaces name in root with b.
func WriteIn(root *os.Root, name string, b []byte) error {
	return writeFunc(root, name, bytesOf(b), (*File).Commit)
}

// WriteInShared is WriteIn for a file its group may read (see CreateShared).
func WriteInShared(root *os.Root, name string, b []byte) error {
	f, err := CreateShared(root, name)
	if err != nil {
		return err
	}
	if err := bytesOf(b)(f); err != nil {
		_ = f.Abort()
		return err
	}
	return f.Commit()
}

// WriteOnce is WriteIn that refuses a name already there, with fs.ErrExist.
func WriteOnce(root *os.Root, name string, b []byte) error {
	return writeFunc(root, name, bytesOf(b), (*File).CommitOnce)
}

func bytesOf(b []byte) func(io.Writer) error {
	return func(w io.Writer) error {
		_, err := w.Write(b)
		return err
	}
}

func writeFunc(root *os.Root, name string, write func(io.Writer) error, commit func(*File) error) error {
	f, err := Create(root, name)
	if err != nil {
		return err
	}
	if err := write(f); err != nil {
		_ = f.Abort()
		return err
	}
	return commit(f)
}

// Commit syncs the file, closes it, renames it to its name and syncs the folder. On an
// error the temporary file is removed.
func (f *File) Commit() error { return f.commit(f.root.Rename) }

// CommitOnce is Commit through a hard link, which refuses a name already there with
// fs.ErrExist where a rename replaces it: of two writers of one name, exactly one commits.
func (f *File) CommitOnce() error {
	err := f.commit(f.root.Link)
	if err == nil {
		_ = f.root.Remove(f.tmp) // the name holds the file now; a leftover ".tmp" is recovery's
	}
	return err
}

func (f *File) commit(place func(oldname, newname string) error) (err error) {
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
	return SyncDir(f.root, filepath.Dir(f.name))
}

// Abort closes and removes the temporary file; nothing appears under the name. Abort
// after Commit does nothing.
func (f *File) Abort() error {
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

// SyncDir syncs the folder dir of root, so a rename in it survives a power loss. Windows
// cannot flush a folder (opening it for Sync fails with "Access is denied"), and NTFS
// journals the rename itself, so there it does nothing.
func SyncDir(root *os.Root, dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

// ErrSecretSize means a secret file holds a different number of bytes than asked for.
var ErrSecretSize = errors.New("secret file has the wrong size")

// Secret reads the size random bytes kept in name, or makes them there once. Two
// callers that race on a new file end up with the same bytes: the loser reads the
// winner's copy. A file of another size is not touched: the error wraps ErrSecretSize,
// and a caller that may replace it removes the file and asks again.
func Secret(root *os.Root, name string, size int) ([]byte, error) {
	b, _, err := readOrMake(root, name, func() ([]byte, error) {
		b := make([]byte, size)
		_, err := rand.Read(b)
		return b, err
	})
	if err != nil {
		return nil, err
	}
	if len(b) != size {
		return nil, fmt.Errorf("%s is %d bytes, want %d: %w", name, len(b), size, ErrSecretSize)
	}
	return b, nil
}

// SecretText is the text secret kept in name (blank space around it ignored), or the
// one mint returns, written there once as the text and a newline (0600). made says this
// call wrote it. A file that is empty counts as missing and is replaced. Two callers that
// race on a new file end up with the same text.
func SecretText(root *os.Root, name string, mint func() string) (text string, made bool, err error) {
	b, made, err := readOrMake(root, name, func() ([]byte, error) { return []byte(mint() + "\n"), nil })
	if err != nil {
		return "", false, err
	}
	if t := strings.TrimSpace(string(b)); t != "" {
		return t, made, nil
	}
	t := mint()
	if err := WriteIn(root, name, []byte(t+"\n")); err != nil {
		return "", false, err
	}
	return t, true, nil
}

// readOrMake reads name, or writes what make returns there once; made is true when this
// call's bytes are the file. The loser of a race on a new file reads the winner's copy.
func readOrMake(root *os.Root, name string, make func() ([]byte, error)) (b []byte, made bool, err error) {
	b, err = root.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		if b, err = make(); err != nil {
			return nil, false, err
		}
		made = true
		if err = WriteOnce(root, name, b); errors.Is(err, fs.ErrExist) {
			made = false
			b, err = root.ReadFile(name)
		}
	}
	if err != nil {
		return nil, false, err
	}
	return b, made, nil
}
