package lake

import (
	"context"
	"fmt"
	"slices"

	"github.com/inorbithr/ahto/src/git"
)

// LiveRepos is the ids of the repositories that are not removed, sorted.
func (m Manifest) LiveRepos() []string {
	var out []string
	for id, s := range m.Repos {
		if !s.Removed {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// EachBlob reads the blobs of want from the mirrors of repos, one repository after
// another; a blob is read from the first repository that has it. pick, when set, is called
// for each blob of want a repository has, in id order, and says whether to read it: a blob
// it turns down is done without its bytes. fn gets each blob read and its bytes, which are
// valid only during the call. A blob no mirror has (its repository was removed) is left
// out. The parse stage and the functions read the blobs they work on through it.
func (l *Lake) EachBlob(ctx context.Context, runner *git.Runner, repos []string, want []git.OID,
	pick func(git.OID) (bool, error), fn func(git.ObjectInfo, []byte) error) error {
	h, err := l.LocateBlobs(ctx, runner, repos, want)
	if err != nil {
		return err
	}
	return l.ReadBlobs(ctx, runner, h, want, pick, fn)
}

// BlobHomes says which mirror each blob of a list is read from: for each repository, the
// blobs of the list it has and no earlier repository has, sorted.
type BlobHomes struct {
	repos []string
	blobs [][]git.OID
}

// LocateBlobs lists the objects of every mirror of repos once and says where the blobs of
// want are. A run that reads want in several parts (the parse stage, slice by slice)
// locates it once and reads each part with ReadBlobs: listing the objects of a large
// mirror costs seconds, so doing it for each part cost the parse of the demo's backlog 10
// seconds a slice.
func (l *Lake) LocateBlobs(ctx context.Context, runner *git.Runner, repos []string, want []git.OID) (*BlobHomes, error) {
	left := make(map[git.OID]struct{}, len(want))
	for _, id := range want {
		left[id] = struct{}{}
	}
	h := &BlobHomes{}
	for _, repo := range repos {
		if len(left) == 0 {
			break
		}
		dir, err := l.MirrorDir(repo)
		if err != nil {
			return nil, err
		}
		var here []git.OID
		err = runner.AllObjects(ctx, dir, func(oi git.ObjectInfo) error {
			if oi.Type == "blob" {
				if _, ok := left[oi.OID]; ok {
					here = append(here, oi.OID)
					delete(left, oi.OID)
				}
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("lake: list the objects of %s: %w", repo, err)
		}
		slices.Sort(here)
		h.repos, h.blobs = append(h.repos, repo), append(h.blobs, here)
	}
	return h, nil
}

// ReadBlobs is EachBlob for the blobs of want that h locates: the blobs of each repository
// in id order, pick and fn as in EachBlob. A blob h does not locate is left out.
func (l *Lake) ReadBlobs(ctx context.Context, runner *git.Runner, h *BlobHomes, want []git.OID,
	pick func(git.OID) (bool, error), fn func(git.ObjectInfo, []byte) error) error {
	wanted := slices.Clone(want)
	slices.Sort(wanted)
	for i, repo := range h.repos {
		dir, err := l.MirrorDir(repo)
		if err != nil {
			return err
		}
		var read []git.OID
		for _, id := range wanted {
			if _, ok := slices.BinarySearch(h.blobs[i], id); !ok {
				continue
			}
			ok := true
			if pick != nil {
				if ok, err = pick(id); err != nil {
					return err
				}
			}
			if ok {
				read = append(read, id)
			}
		}
		if len(read) == 0 {
			continue
		}
		s, err := runner.OpenStream(ctx, dir)
		if err != nil {
			return err
		}
		err = s.Each(ctx, slices.Values(read), func(git.ObjectInfo) bool { return true }, fn)
		if cerr := s.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("lake: read the blobs of %s: %w", repo, err)
		}
	}
	return nil
}
