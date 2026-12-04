package firecracker

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func cgroupRootDir() string { return cgroupRoot }

// checkConfig checks the files and ids c names, with the rules New applies when it
// starts: root-owned files, a base directory that allows devices, a free uid range, and
// binaries of one release at MinVersion or newer. Empty fields are skipped.
func checkConfig(c Config) []Finding {
	var out []Finding
	trusted := map[string]bool{}
	for _, p := range []struct{ name, path string }{
		{"jailer", c.Jailer}, {"firecracker", c.Firecracker}, {"kernel", c.Kernel}, {"rootfs", c.Rootfs},
	} {
		if p.path == "" {
			continue
		}
		f := Finding{Name: "sandbox " + p.name}
		if _, err := trustedPath(p.path, false); err != nil {
			f.Problem, f.Message = true, err.Error()+"; install it root-owned, for example sudo install -m 0755 -o root -g root"
		} else {
			trusted[p.name] = true
			f.Message = p.path + " is root-owned"
		}
		out = append(out, f)
	}
	if trusted["jailer"] && trusted["firecracker"] {
		out = append(out, checkVersions(c.Jailer, c.Firecracker))
	}
	if c.BaseDir != "" {
		f := Finding{Name: "sandbox base dir"}
		if err := devicesAllowed(nearest(c.BaseDir)); err != nil {
			f.Problem, f.Message = true, err.Error()
		} else {
			f.Message = c.BaseDir + " allows device files"
		}
		out = append(out, f)
	}
	base, n := c.UIDBase, c.MaxSandboxes
	if base == 0 {
		base = DefaultUIDBase
	}
	if n == 0 {
		n = DefaultMaxSandboxes
	}
	f := Finding{Name: "sandbox uids"}
	if err := idsFree(base, n); err != nil {
		f.Problem, f.Message = true, strings.TrimPrefix(err.Error(), "firecracker: ")+"; choose another uid_base"
	} else {
		f.Message = fmt.Sprintf("uids %d to %d are free", base, base+n-1)
	}
	return append(out, f)
}

// nearest is the closest existing folder at or above p: the base directory may not exist yet.
func nearest(p string) string {
	for {
		if _, err := os.Stat(p); err == nil || filepath.Dir(p) == p {
			return p
		}
		p = filepath.Dir(p)
	}
}
