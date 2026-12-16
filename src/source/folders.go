package source

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/protocol"
)

// maxFolders is the most folders ListFolders answers.
const maxFolders = 2000

// ListFolders lists the folders in a folder on this machine, for picking one to add.
func (s *Server) ListFolders(_ context.Context, req *sourcev1.ListFoldersRequest) (*sourcev1.ListFoldersResponse, error) {
	if !s.sync.LocalAllowed() {
		return nil, protocol.ReasonStatus(codes.PermissionDenied, protocol.ReasonFolderOnRemote, "listing folders on the server is off while the gateway accepts remote clients (protocol.allow_remote)", nil)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "no home folder: %v", err)
	}
	roots := s.sync.LocalRoots()
	dir := home
	// With roots set, the picker opens inside the first allowed root instead of home, so a
	// browse cannot start outside the boundary; an explicit path is still checked below.
	if len(roots) > 0 {
		if r, rerr := config.LocalFolder(roots[0], nil); rerr == nil {
			dir = r
		}
	}
	if p := strings.TrimSpace(req.GetPath()); p != "" && p != "~" {
		if dir, err = config.LocalFolder(p, roots); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
	}
	dir = filepath.Clean(dir)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return nil, status.Errorf(codes.InvalidArgument, "%s is not a folder", dir)
	}
	entries, err := os.ReadDir(dir) // sorted by name
	if err != nil {
		return nil, status.Errorf(codes.PermissionDenied, "%s cannot be read: %v", dir, errors.Unwrap(err))
	}
	out := &sourcev1.ListFoldersResponse{Path: dir, Home: home, Repository: gitFolder(dir), Folders: []*sourcev1.Folder{}}
	if parent := filepath.Dir(dir); parent != dir {
		out.Parent = parent
	}
	for _, e := range entries {
		if !req.GetHidden() && strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if !e.IsDir() {
			// A link to a folder counts as a folder.
			if e.Type()&fs.ModeSymlink == 0 {
				continue
			}
			if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
				continue
			}
		}
		if !readable(p) {
			continue
		}
		if len(out.Folders) == maxFolders {
			out.Truncated = true
			break
		}
		out.Folders = append(out.Folders, &sourcev1.Folder{Name: e.Name(), Path: p, Repository: gitFolder(p)})
	}
	return out, nil
}

// readable says whether a folder can be opened for listing.
func readable(dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// gitFolder says whether dir is a git repository: it has .git (a folder, or a file of a
// worktree or submodule), or it is a bare repository with HEAD, objects and refs.
func gitFolder(dir string) bool {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		return true
	}
	if fi, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil || fi.IsDir() {
		return false
	}
	for _, sub := range []string{"objects", "refs"} {
		if fi, err := os.Stat(filepath.Join(dir, sub)); err != nil || !fi.IsDir() {
			return false
		}
	}
	return true
}
