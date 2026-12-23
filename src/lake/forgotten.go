package lake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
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
func (l *Lake) Forgotten() ([]Forgotten, error) { return readForgotten(l.root) }

func readForgotten(root *os.Root) ([]Forgotten, error) {
	b, err := root.ReadFile(forgottenFile)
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
	old, all, err := l.withForgotten(func(id string) bool { return slices.Contains(ids, id) })
	if err != nil || slices.Equal(all, old) {
		return err
	}
	return writeForgotten(l.root, all)
}

// withForgotten returns the forgotten repositories, and those together with the lake's own
// that add picks, by repository id.
func (l *Lake) withForgotten(add func(id string) bool) (old, all []Forgotten, err error) {
	if old, err = l.Forgotten(); err != nil {
		return nil, nil, err
	}
	rows, err := ReadTable[RepositoryRow](l, TableRepositories)
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[string]Forgotten, len(old))
	for _, f := range old {
		byID[f.RepoID] = f
	}
	for id, r := range LatestRepos(rows) {
		if add(id) {
			byID[id] = Forgotten{RepoID: id, IdentityKey: r.IdentityKey, DisplayName: DisplayName(r.DisplayName, r.IdentityKey)}
		}
	}
	all = slices.SortedFunc(maps.Values(byID), func(a, b Forgotten) int { return strings.Compare(a.RepoID, b.RepoID) })
	return old, all, nil
}

func writeForgotten(root *os.Root, all []Forgotten) error {
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	if err := atomicfile.WriteInShared(root, forgottenFile, append(b, '\n')); err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	return nil
}

// CarryForgotten gives the lake at to, which is about to replace the one at from, the names of
// the repositories that go with from: those from had forgotten, and those it holds and to does
// not. A list that to brought itself is dropped: the list is this node's own. A from that cannot
// be read is an error, so that no name is lost.
func CarryForgotten(ctx context.Context, from, to string) error {
	dst, err := os.OpenRoot(to)
	if err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	defer func() { _ = dst.Close() }()
	if err := dst.RemoveAll(forgottenFile); err != nil {
		return fmt.Errorf("lake: %w", err)
	}
	all, err := namesOf(ctx, from, to)
	if err != nil {
		return fmt.Errorf("lake: the names of the repositories in %s cannot be kept (move that folder aside to go on without them): %w", from, err)
	}
	if len(all) == 0 {
		return nil
	}
	return writeForgotten(dst, all)
}

// namesOf is what CarryForgotten writes: the forgotten repositories of the lake at from, and its
// own that the lake at to does not hold.
func namesOf(ctx context.Context, from, to string) ([]Forgotten, error) {
	old, err := openAt(ctx, from)
	if errors.Is(err, ErrNoLake) {
		root, err := os.OpenRoot(from)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		defer func() { _ = root.Close() }()
		return readForgotten(root)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = old.Close() }()
	var rows []RepositoryRow
	l, err := openAt(ctx, to)
	if err == nil {
		rows, err = ReadTable[RepositoryRow](l, TableRepositories)
		_ = l.Close()
	}
	if err != nil && !errors.Is(err, ErrNoLake) {
		return nil, err
	}
	held := LatestRepos(rows)
	_, all, err := old.withForgotten(func(id string) bool { _, ok := held[id]; return !ok })
	return all, err
}

// openAt opens the lake in dir for reading, with the default settings.
func openAt(ctx context.Context, dir string) (*Lake, error) {
	var s Settings
	s.SetDefaults()
	s.Dir = dir
	return Open(ctx, s, Read)
}
