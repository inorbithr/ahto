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
	left := make(map[git.OID]struct{}, len(want))
	for _, id := range want {
		left[id] = struct{}{}
	}
	for _, repo := range repos {
		if len(left) == 0 {
			break
		}
		dir, err := l.MirrorDir(repo)
		if err != nil {
			return err
		}
		var here []git.OID
		err = runner.AllObjects(ctx, dir, func(oi git.ObjectInfo) error {
			if oi.Type == "blob" {
				if _, ok := left[oi.OID]; ok {
					here = append(here, oi.OID)
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("lake: list the objects of %s: %w", repo, err)
		}
		slices.Sort(here)
		read := here[:0]
		for _, id := range here {
			delete(left, id)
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
