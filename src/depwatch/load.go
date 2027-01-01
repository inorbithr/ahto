package depwatch

import (
	"context"
	"fmt"

	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/words"
	"github.com/inorbithr/ahto/src/query"
)

// Load is the target of the repository r, named name, at commit: a is its security
// analysis there, and read reads a blob of it. It reads the pin and policy files at
// commit and gives them to TargetOf; a file that cannot be read is left out and named in
// the returned list, as TargetOf names a pin file it cannot parse. The CLI and the
// DepsService share it.
func Load(ctx context.Context, r *query.Repo, name string, commit git.OID, a *query.Analysis, read query.ReadBlob) (Target, []string, error) {
	fs, more, err := r.FilesMatching(ctx, commit, deps.PinPattern+"|"+PolicyPattern)
	if err != nil {
		return Target{}, nil, err
	}
	var skipped []string
	files := make(map[string][]byte, len(fs))
	read = read.Together()
	for _, f := range fs {
		data, err := read(f.OID, deps.MaxBytes(f.Path))
		if err != nil {
			skipped = append(skipped, words.Clip(fmt.Sprintf("%s: %v", f.Path, err), 400))
			continue
		}
		files[f.Path] = data
	}
	if more {
		skipped = append(skipped, fmt.Sprintf("more than %d pin files: the rest not read", len(fs)))
	}
	t, bad, err := TargetOf(name, string(commit), a, files)
	return t, append(skipped, bad...), err
}
