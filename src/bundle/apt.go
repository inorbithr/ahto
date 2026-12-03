package bundle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/inorbithr/ahto/src/objstore"
)

// APTPrefix is where the APT repository lives in the publish bucket (atlas/adr/0008).
const APTPrefix = "apt"

const (
	aptCacheImmutable = "public, max-age=31536000, immutable"
	aptCacheIndex     = "public, max-age=60"
	aptCacheKey       = "public, max-age=300"
)

// UploadAPT puts the repository in dir under apt/, in the order a client can follow: pool
// files (kept when already there), the other indexes, the key, InRelease last.
func UploadAPT(ctx context.Context, c *objstore.Client, dir string, out io.Writer) error {
	type file struct{ rel, cache string }
	var pool, dists []file
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case strings.HasPrefix(rel, "pool/"):
			pool = append(pool, file{rel, aptCacheImmutable})
		case rel == "dists/stable/InRelease", rel == "ahto.gpg":
		case strings.HasPrefix(rel, "dists/"):
			dists = append(dists, file{rel, aptCacheIndex})
		default:
			return fmt.Errorf("upload-apt: %s is not part of an APT repository", rel)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(pool) == 0 {
		return errors.New("upload-apt: no package under pool/ in " + dir)
	}
	sort.Slice(pool, func(i, j int) bool { return pool[i].rel < pool[j].rel })
	sort.Slice(dists, func(i, j int) bool { return dists[i].rel < dists[j].rel })
	order := append(pool, dists...)
	order = append(order, file{"ahto.gpg", aptCacheKey}, file{"dists/stable/InRelease", aptCacheIndex})
	for _, f := range order {
		full := filepath.Join(dir, filepath.FromSlash(f.rel))
		sum, size, err := hashFile(full)
		if err != nil {
			return err
		}
		key := path.Join(APTPrefix, f.rel)
		err = c.Put(ctx, key, size, sum, func() (io.ReadCloser, error) { return os.Open(full) },
			objstore.PutOptions{CacheControl: f.cache, IfAbsent: strings.HasPrefix(f.rel, "pool/")})
		switch {
		case errors.Is(err, objstore.ErrExists):
			_, _ = fmt.Fprintf(out, "kept %s (already there)\n", key)
		case err != nil:
			return err
		default:
			_, _ = fmt.Fprintf(out, "uploaded %s\n", key)
		}
	}
	return nil
}

func hashFile(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	return digest.Reader(f)
}
