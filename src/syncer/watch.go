package syncer

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/lake"
)

// catalogEvery is how often the watcher reads the lake again for the folders it watches
// when no job ran: another process may have added or removed one. A job of this syncer
// makes it read the lake again at its next look.
const catalogEvery = 30 * time.Second

// watchFolders syncs a folder of this machine soon after a commit, branch or tag lands
// in it, without waiting for its schedule. Every opt.Watch it fingerprints the refs of
// each folder in the lake (refsPrint) and queues a sync when the fingerprint changed and
// then held still for one more look, so a rebase or a fetch that moves many refs gives
// one sync. A repository whose sync interval is 0 is left alone: off means off. A remote
// repository is not watched; its server tells the gateway (the webhook in src/source).
func (y *Syncer) watchFolders() {
	t := time.NewTicker(y.opt.Watch)
	defer t.Stop()
	w := folderWatch{seen: map[string]string{}, synced: map[string]string{}}
	var folders []lake.RepositoryRow
	var loaded time.Time
	changed := y.Changed()
	for {
		select {
		case <-y.ctx.Done():
			return
		case <-changed:
			changed, loaded = y.Changed(), time.Time{}
		case now := <-t.C:
			if now.Sub(loaded) >= catalogEvery {
				folders, loaded = y.folders(), now
			}
			for _, repo := range folders {
				y.look(&w, repo)
			}
		}
	}
}

// folderWatch is what the watcher saw of each repository: the last fingerprint, and the
// one its last queued sync was for.
type folderWatch struct {
	seen, synced map[string]string
}

// folders is the folders of this machine in the lake, without the removed ones; none
// when the lake cannot be read now (the next load tries again).
func (y *Syncer) folders() []lake.RepositoryRow {
	l, err := lake.Open(y.ctx, y.settings, lake.Read)
	if err != nil {
		return nil
	}
	defer func() { _ = l.Close() }()
	c, err := crawl.LoadCatalog(l)
	if err != nil {
		return nil
	}
	var out []lake.RepositoryRow
	for _, repo := range c.Repos() {
		if repo.RemovedRun == nil && strings.HasPrefix(repo.IdentityKey, "file:") {
			out = append(out, repo)
		}
	}
	return out
}

// look compares one folder with what was seen of it and queues its sync when it settled
// on refs no sync was queued for. The first look only records: a change made while the
// gateway was down is the schedule's to catch.
func (y *Syncer) look(w *folderWatch, repo lake.RepositoryRow) {
	if y.sched.interval(repo.RepoID) == 0 {
		return
	}
	fp, err := refsPrint(filepath.FromSlash(strings.TrimPrefix(repo.IdentityKey, "file:")))
	if err != nil {
		return // gone or unreadable: the next sync says why
	}
	prev, ok := w.seen[repo.RepoID]
	w.seen[repo.RepoID] = fp
	switch {
	case !ok:
		w.synced[repo.RepoID] = fp
		return
	case fp != prev, w.synced[repo.RepoID] == fp:
		return // still moving, or already queued
	}
	j, err := y.follow(repo, TriggerChange)
	if err != nil {
		y.opt.Logger.Warn().Err(err).Str("repository", repo.DisplayName).Msg("sync: the sync for a change was not queued")
		return // the next look tries again
	}
	w.synced[repo.RepoID] = fp
	y.opt.Logger.Info().Str("job", j.ID).Str("repository", repo.DisplayName).Msg("sync: refs changed, sync queued")
}

// refsPrint fingerprints the branches and tags of the repository at dir: the name, size
// and modification time of each loose ref, packed-refs and the reftable files. A commit,
// a new branch or tag, a fetch into a branch or a gc changes it; editing the work tree
// does not. dir is a work tree, a linked worktree or a bare repository.
func refsPrint(dir string) (string, error) {
	common, err := commonDir(dir)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	add := func(p string, fi fs.FileInfo) {
		rel, _ := filepath.Rel(common, p)
		_, _ = fmt.Fprintf(h, "%s %d %d\n", filepath.ToSlash(rel), fi.Size(), fi.ModTime().UnixNano())
	}
	if fi, err := os.Stat(filepath.Join(common, "packed-refs")); err == nil {
		add(filepath.Join(common, "packed-refs"), fi)
	}
	for _, sub := range []string{"refs/heads", "refs/tags", "reftable"} {
		root := filepath.Join(common, filepath.FromSlash(sub))
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil //nolint:nilerr // a ref that vanished mid-walk is the next look's
			}
			if fi, err := d.Info(); err == nil {
				add(p, fi)
			}
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// commonDir is the git directory that holds the refs of the repository at dir: dir/.git,
// the directory a .git file points to (and its commondir, for a linked worktree), or dir
// itself when it is bare.
func commonDir(dir string) (string, error) {
	gitDir := filepath.Join(dir, ".git")
	fi, err := os.Stat(gitDir)
	switch {
	case err == nil && !fi.IsDir():
		b, err := os.ReadFile(gitDir)
		if err != nil {
			return "", err
		}
		p, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
		if !ok {
			return "", fmt.Errorf("%s: not a gitdir file", gitDir)
		}
		gitDir = filepath.Clean(rel(dir, strings.TrimSpace(p)))
	case errors.Is(err, fs.ErrNotExist):
		if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
			return "", err
		}
		gitDir = dir
	case err != nil:
		return "", err
	}
	if b, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil { //nolint:gosec // G703: a folder the lake holds, read only
		return filepath.Clean(rel(gitDir, strings.TrimSpace(string(b)))), nil
	}
	return gitDir, nil
}

// rel is p, taken from base when it is relative.
func rel(base, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(base, p)
}
