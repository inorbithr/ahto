package outside

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/childenv"
)

// entry is one line of `git ls-tree -r -t -l`.
type entry struct {
	Mode, Type, SHA string
	Size            int64
}

// gitRepo reads objects of the checkout. It fetches nothing and runs no hook or filter.
type gitRepo struct{ root string }

func (r gitRepo) git(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", slices.Concat(git.QuietArgs, []string{"-C", r.root}, args)...) //nolint:gosec // our own arguments
	env := slices.DeleteFunc(childenv.Tools(os.Environ()), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	cmd.Env = append(env, git.NoLazyFetch, "GIT_NO_REPLACE_OBJECTS=1")
	cmd.Stdin = strings.NewReader(stdin)
	return cmd.Output()
}

func (r gitRepo) has(ctx context.Context, commit string) bool {
	_, err := r.git(ctx, "", "cat-file", "-e", commit+"^{commit}")
	return err == nil
}

// tree is every file and folder of a commit.
func (r gitRepo) tree(ctx context.Context, commit string) (map[string]entry, error) {
	out, err := r.git(ctx, "", "ls-tree", "-r", "-t", "-l", "-z", "--full-tree", commit)
	if err != nil {
		return nil, err
	}
	tree := map[string]entry{}
	for _, l := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		meta, p, ok := strings.Cut(l, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 4 {
			return nil, errors.New("git ls-tree answered an unknown line")
		}
		size, _ := strconv.ParseInt(f[3], 10, 64) // "-" for what is not a blob
		tree[p] = entry{Mode: f[0], Type: f[1], SHA: f[2], Size: size}
	}
	return tree, nil
}

// blobs reads the objects ids name.
func (r gitRepo) blobs(ctx context.Context, ids []string) (map[string][]byte, error) {
	out := make(map[string][]byte, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	b, err := r.git(ctx, strings.Join(ids, "\n")+"\n", "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	in := bufio.NewReader(bytes.NewReader(b))
	for range ids {
		head, err := in.ReadString('\n')
		if err != nil {
			return nil, err
		}
		f := strings.Fields(head)
		if len(f) != 3 || f[1] != "blob" {
			return nil, errors.New("an object is missing")
		}
		n, err := strconv.Atoi(f[2])
		if err != nil || n < 0 || n > len(b) {
			return nil, errors.New("git cat-file answered an unknown line")
		}
		data := make([]byte, n+1)
		if _, err := io.ReadFull(in, data); err != nil {
			return nil, err
		}
		out[f[0]] = data[:n]
	}
	return out, nil
}
