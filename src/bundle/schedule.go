package bundle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/inorbithr/ahto/src/lake"
)

// State is what a timer remembers between runs of one bundle name, in a small file the
// publisher's own user owns. It is the only thing the schedule reads, so the bucket needs
// no list or read permission for it.
type State struct {
	// Tips is TipsOf the lake at the last publish.
	Tips        string    `json:"tips"`
	PublishedAt time.Time `json:"published_at"`
	// IDs are the published bundle ids, oldest first.
	IDs []string `json:"ids"`
}

// TipsOf names the tips the lake holds complete history for: a digest of every live
// repository's complete tips, or "" when there are none. It changes when a crawl moved a tip, and not otherwise.
func TipsOf(lm lake.Manifest) string {
	var all []string
	for id, r := range lm.Repos {
		if r.Removed {
			continue
		}
		for _, t := range r.CompleteTips {
			all = append(all, id+"@"+t)
		}
	}
	if len(all) == 0 {
		return ""
	}
	slices.Sort(all)
	return digest.Hex(digest.Full, []byte(fmt.Sprint(all)))
}

// Due says whether a bundle should be published now, and why not when it should not. A
// lake with no tips yet is never due; a first publish (no state) is due at once.
func (s State) Due(tips string, now time.Time, minInterval time.Duration) (bool, string) {
	switch {
	case tips == "":
		return false, "the lake holds no complete tips yet"
	case s.Tips == "":
		return true, ""
	case s.Tips == tips:
		return false, "no tip moved since the last bundle"
	case minInterval > 0 && now.Sub(s.PublishedAt) < minInterval:
		return false, fmt.Sprintf("a tip moved, but the last bundle is %s old and the minimum interval is %s",
			now.Sub(s.PublishedAt).Round(time.Second), minInterval)
	}
	return true, ""
}

// LoadState reads the state file; a missing file is an empty state.
func LoadState(path string) (State, error) {
	var s State
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, fmt.Errorf("bundle: state file %s: %w", path, err)
	}
	return s, nil
}

// Save writes the state through a temporary file and a rename, so a stop never leaves half.
func (s State) Save(path string) error {
	b, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if d, derr := os.Open(filepath.Dir(path)); derr == nil { // best effort: the rename's own durability
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// Add returns ids with id appended last. An id already listed moves to the end instead of
// repeating, so a reused --id can never make Prune delete the newest bundle's manifest.
func (s State) Add(id string) []string {
	ids := make([]string, 0, len(s.IDs)+1)
	for _, x := range s.IDs {
		if x != id {
			ids = append(ids, x)
		}
	}
	return append(ids, id)
}

// Prune deletes the manifest and signature of the oldest ids until keep remain, and
// returns the ids that are left. The objects stay: they are shared across bundles and
// across prefixes, so removing them needs a reference count (a follow-up). A failed
// delete leaves the id in the list, so the next run tries again.
func (p *Publisher) Prune(ctx context.Context, ids []string, keep int) ([]string, error) {
	prefix, err := Prefix(p.Prefix)
	if err != nil {
		return ids, err
	}
	if keep < 1 || len(ids) <= keep {
		return ids, nil
	}
	drop := len(ids) - keep
	for i, id := range ids[:drop] {
		for _, name := range []string{"manifest.sig", "manifest.json"} {
			if err := p.Client.Delete(ctx, prefix+"/"+id+"/"+name); err != nil {
				return ids[i:], err
			}
		}
		p.line("pruned %s/%s", prefix, id)
	}
	return ids[drop:], nil
}
