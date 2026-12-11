//go:build linux

package firecracker

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"syscall"
)

// dirUsedMiB returns the disk a folder holds, in MiB rounded up: the blocks its files
// really take (a sparse work disk counts what was written to it), each hard-linked file
// once, since every jail links the staged kernel and root image. A file that vanishes
// while the walk runs is skipped.
func dirUsedMiB(dir string) (int64, error) {
	type key struct{ dev, ino uint64 }
	seen := map[key]bool{}
	var bytes int64
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d == nil && path == dir {
				return err
			}
			return nil
		}
		fi, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil // vanished between the walk and the stat
		}
		if err != nil {
			return err
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return nil
		}
		if k := (key{uint64(st.Dev), st.Ino}); !fi.IsDir() && st.Nlink > 1 { //nolint:unconvert // Dev is not a uint64 on every arch
			if seen[k] {
				return nil
			}
			seen[k] = true
		}
		bytes += st.Blocks * 512
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("firecracker: measure %s: %w", dir, err)
	}
	return (bytes + 1<<20 - 1) >> 20, nil
}

// admitDisk refuses a sandbox with a work disk of workMiB while the host's folder, with
// that disk, would pass capMiB. It returns a *sandbox.FullError (Disk) naming the flag.
func (p *Provider) admitDisk(ctx context.Context, workMiB int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	used, err := dirUsedMiB(p.h.base)
	if err != nil {
		return err
	}
	return checkDisk(used, workMiB, p.cfg.MaxDiskMiB)
}
