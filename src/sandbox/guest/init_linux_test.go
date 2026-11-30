package guest

import (
	"testing"

	"golang.org/x/sys/unix"
)

// No guest file system may honour set-id bits: the root image ships su and friends, and
// a setuid program on any mount would let the command user become root.
func TestMountsRefuseSetID(t *testing.T) {
	if mounts[0].target != "/" || mounts[0].flags&unix.MS_REMOUNT == 0 || mounts[0].flags&unix.MS_RDONLY == 0 {
		t.Errorf("the first mount must remount / read only, got %+v", mounts[0])
	}
	for _, m := range mounts {
		if m.flags&unix.MS_NOSUID == 0 {
			t.Errorf("%s allows set-id files", m.target)
		}
		if m.fstype != "devtmpfs" && m.fstype != "devpts" && m.flags&unix.MS_NODEV == 0 {
			t.Errorf("%s allows device nodes", m.target)
		}
	}
}
