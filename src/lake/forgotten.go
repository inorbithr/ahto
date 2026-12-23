package lake

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
)

// forgottenFile holds the names of the repositories storage gc took out of the lake. It lies
// beside the manifest, not in it or in a table: nothing that lists, queries or publishes a lake
// reads it, and an older ahto ignores it.
const forgottenFile = "forgotten.json"

// Forgotten is what the lake keeps of a repository after storage gc: enough to tell which
// repository an id or a name written elsewhere (a task, an artifact) meant.
type Forgotten struct {
	RepoID      string `json:"repo_id"`
	IdentityKey string `json:"identity_key"`
	DisplayName string `json:"display_name"`
}

// Forgotten reads the repositories storage gc took out, by repository id. A lake that never
// collected one has none. A file that cannot be read is an error, never an empty answer: the
// never_share check depends on it.
func (l *Lake) Forgotten() ([]Forgotten, error) {
	b, err := l.root.ReadFile(forgottenFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lake: %w", err)
	}
	var out []Forgotten
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("lake: %s: %w", forgottenFile, err)
	}
	return out, nil
}

// Remember adds the repositories ids names to the forgotten ones, from their rows in the lake.
// Storage gc calls it before it publishes the lake without them, so a gc that stops half way
// leaves a name too many and never one too few.
func (l *Lake) Remember(ids []string) error {
	old, err := l.Forgotten()
	if err != nil {
		return err
	}
	rows, err := ReadTable[RepositoryRow](l, TableRepositories)
	if err != nil {
		return err
	}
	latest := LatestRepos(rows)
	all := make(map[string]Forgotten, len(old)+len(ids))
	for _, f := range old {
		all[f.RepoID] = f
	}
	for _, id := range ids {
		if r, ok := latest[id]; ok {
			all[id] = Forgotten{RepoID: id, IdentityKey: r.IdentityKey, DisplayName: DisplayName(r.DisplayName, r.IdentityKey)}
		}
	}
	out := make([]Forgotten, 0, len(all))
	for _, f := range all {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b Forgotten) int { return strings.Compare(a.RepoID, b.RepoID) })
	if slices.Equal(out, old) {
		return nil
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	if err := atomicfile.WriteInShared(l.root, forgottenFile, append(b, '\n')); err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	return nil
}

// CarryForgotten gives the lake directory to, which is about to replace the one at from,
// the forgotten repositories from has, and none that to brought itself: the list is this
// node's own. A from that does not exist, or has none, leaves to without one.
func CarryForgotten(from, to string) error {
	dst, err := os.OpenRoot(to)
	if err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	defer func() { _ = dst.Close() }()
	if err := dst.RemoveAll(forgottenFile); err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	b, err := os.ReadFile(filepath.Join(from, forgottenFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	if err := atomicfile.WriteInShared(dst, forgottenFile, b); err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	return nil
}
