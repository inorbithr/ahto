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
	type file struct {
		rel, cache string
		rank       int
	}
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
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("upload-apt: %s is a symbolic link", rel)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("upload-apt: %s is not a regular file", rel)
		}
		for _, seg := range strings.Split(rel, "/") {
			if seg == ".." || seg == "" {
				return fmt.Errorf("upload-apt: %s is not a path inside the repository", rel)
			}
		}
		switch {
		case strings.HasPrefix(rel, "pool/"):
			pool = append(pool, file{rel: rel, cache: aptCacheImmutable})
		case rel == "dists/stable/InRelease", rel == "ahto.gpg":
		case strings.HasPrefix(rel, "dists/"):
			// The signed Release names the Packages files, so it goes after them.
			rank := 0
			if rel == "dists/stable/Release" || rel == "dists/stable/Release.gpg" {
				rank = 1
			}
			dists = append(dists, file{rel: rel, cache: aptCacheIndex, rank: rank})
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
	sort.Slice(dists, func(i, j int) bool {
		if dists[i].rank != dists[j].rank {
			return dists[i].rank < dists[j].rank
		}
		return dists[i].rel < dists[j].rel
	})
	order := append(pool, dists...)
	order = append(order, file{rel: "ahto.gpg", cache: aptCacheKey}, file{rel: "dists/stable/InRelease", cache: aptCacheIndex})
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
			// Immutable: what is stored must be what is local, or the tag was rebuilt differently.
			stored, _, found, serr := c.Sum(ctx, key)
			if serr != nil {
				return serr
			}
			if !found || stored != sum {
				return fmt.Errorf("upload-apt: %s is already stored with different content (local sha256 %s); pool files are never replaced", key, sum)
			}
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
