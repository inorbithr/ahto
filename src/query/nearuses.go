package query

import (
	"context"
	"strings"

	"github.com/inorbithr/ahto/src/git"
	lrucache "github.com/inorbithr/ahto/src/internal/lru"
)

// maxNear is the most commits beside the heads whose indexes an engine keeps, over all its
// repositories: the commits agents work on, one a branch.
const maxNear = 8

// nearUses keeps the head indexes (headFiles, headUses) of commits that are not a head.
type nearUses struct {
	turn chan struct{} // held while one is built: the next caller finds it
	kept *lrucache.Cache[nearIndex]
}

// nearIndex is the index of a commit; its zero value says there is none to have, the commit is too
// far from the head.
type nearIndex struct {
	hf *headFiles
	hu *headUses
}

func newNearUses() *nearUses {
	return &nearUses{turn: make(chan struct{}, 1), kept: lrucache.New[nearIndex](maxNear)}
}

func (r *Repo) nearKey(commit git.OID) string { return r.Row.RepoID + "\x00" + string(commit) }

// IndexNear builds the index that HeadFiles, HeadUses and HeadTables read for commit when it is not
// the head: from the head's, by reading only the files that differ (diffUses). A question about a
// branch, or about the commit an agent has checked out, then reads as little as one about the head.
// Before the head's own index is there it starts from the index of the state before, whose head is
// mostly the very commit asked for: answers stay at it until the newest head is parsed (HoldHead).
// It does nothing for the head, without either index, and for a commit that differs from the index in
// more than quickUsesBlobs files: those questions read the tables whole.
func (r *Repo) IndexNear(ctx context.Context, commit git.OID) error {
	was := r.hu.Load()
	final := was != nil
	if !final {
		was = r.was.Load()
	}
	if head, ok := r.heads.Get("commit"); !ok || head == commit || was == nil {
		return nil
	}
	n, key := r.e.near, r.nearKey(commit)
	if _, ok := n.kept.Get(key); ok {
		return nil
	}
	select {
	case n.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-n.turn }()
	if _, ok := n.kept.Get(key); ok {
		return nil
	}
	at, err := r.nearRepo(ctx, commit, was)
	if err != nil {
		return err
	}
	if _, err := r.e.indexUses(ctx, []*Repo{at}, true); err != nil {
		return err
	}
	var i nearIndex
	if hf, hu := at.hf.Load(), at.hu.Load(); hf != nil && hu != nil {
		i = nearIndex{hf, hu}
	}
	if i.hu != nil || final { // far from the state before says nothing about the newest head
		n.kept.Add(key, i)
	}
	return nil
}

// nearRepo is r with commit as its head, the files of commit's tree and the index to start from, so that
// the build of a head's index is the build of commit's.
func (r *Repo) nearRepo(ctx context.Context, commit git.OID, was *headUses) (*Repo, error) {
	at, err := r.e.Repo(r.Row)
	if err != nil {
		return nil, err
	}
	at.heads.Add("commit", commit)
	tree, err := r.commitTree(ctx, commit)
	if err != nil {
		return nil, err
	}
	at.was.Store(was)
	if was != nil && was.tree == tree && was.lake.id == r.e.m.LakeID {
		at.hf.Store(was.of)
		return at, nil
	}
	from, args, err := r.filesIn(ctx, tree)
	if err != nil {
		return nil, err
	}
	hf := &headFiles{tree: tree, files: map[string]Entry{}, dirs: map[string]struct{}{}}
	err = r.e.Each(ctx, "SELECT path, kind, mode, oid FROM "+from, args, func(row []any) error {
		if path, ok := row[0].(string); ok {
			hf.add(path, row[1].(string), row[2].(string), row[3].(string))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	at.hf.Store(hf)
	return at, nil
}

// keepNear takes the indexes old's engine kept for the repository's commits: nothing the lake holds
// of it changed.
func (r *Repo) keepNear(old *Repo) {
	if r.e.near == old.e.near {
		return
	}
	pre := old.nearKey("")
	old.e.near.kept.Oldest(func(key string, i nearIndex) bool {
		if strings.HasPrefix(key, pre) {
			r.e.near.kept.Add(key, i)
		}
		return true
	})
}

// usesAt is the index of the tree at commit: the head's, or one IndexNear built. Both are nil when
// there is none.
func (r *Repo) usesAt(commit git.OID) (*headUses, *headFiles) {
	if head, ok := r.heads.Get("commit"); !ok {
		return nil, nil
	} else if head != commit {
		i, _ := r.e.near.kept.Get(r.nearKey(commit))
		return i.hu, i.hf
	}
	hu, hf := r.hu.Load(), r.hf.Load()
	if hu == nil || hf == nil || hu.tree != hf.tree {
		return nil, nil
	}
	return hu, hf
}
