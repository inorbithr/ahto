//go:build unix

package git

import (
	"sync"
	"syscall"
)

// childOpenFiles is the open-files soft limit git children get at least (#1226).
const childOpenFiles = 65536

var nofileOnce sync.Once

// raiseOpenFiles gives every git child a usable open-files limit. Go raises the soft limit
// of its own process to the hard one at start, then hands each child the soft limit it
// found, which under systemd is 1024 (the hard limit of 524288 is what the service shows).
// A fetch into a mirror with many packs opens more files than that and git failed with
// "Too many open files" while the gateway held 16. Setting the limit ourselves tells Go to
// stop lowering it for children. Run once; an error leaves the limits as they were.
func raiseOpenFiles() {
	nofileOnce.Do(func() {
		var l syscall.Rlimit
		if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &l); err != nil {
			return
		}
		if want := min(l.Max, childOpenFiles); l.Cur < want {
			l.Cur = want
		}
		_ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &l)
	})
}
