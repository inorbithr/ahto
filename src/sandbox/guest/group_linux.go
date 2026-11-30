package guest

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

var cgroupSeq atomic.Uint64

// cgroup is a cgroup v2 directory that holds one command and everything it starts. The
// command is born in it (clone3 with CLONE_INTO_CGROUP), so no process of the command
// ever runs outside it, and cgroup.kill reaches all of them at once.
type cgroup struct {
	dir string
	pg  pgroup
}

func startCgroup(cmd *exec.Cmd, base string) (group, error) {
	if err := os.MkdirAll(base, 0o755); err != nil { //nolint:gosec // cgroupfs, as in Agent
		return nil, err
	}
	dir := filepath.Join(base, strconv.FormatUint(cgroupSeq.Add(1), 10))
	if err := os.Mkdir(dir, 0o755); err != nil { //nolint:gosec // as above
		return nil, err
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	cmd.SysProcAttr.UseCgroupFD = true
	cmd.SysProcAttr.CgroupFD = fd
	err = cmd.Start()
	_ = unix.Close(fd)
	if err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	return &cgroup{dir: dir, pg: pgroup{cmd.Process.Pid}}, nil
}

func (g *cgroup) kill() {
	_ = os.WriteFile(filepath.Join(g.dir, "cgroup.kill"), []byte("1"), 0)
	g.pg.kill()
}

// release waits up to five seconds for the killed processes to go, then removes the
// cgroup. A cgroup that still holds a process stays; it is empty and gone with the VM.
func (g *cgroup) release() {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(g.dir, "cgroup.events"))
		if err != nil || bytes.Contains(b, []byte("populated 0")) {
			break
		}
	}
	_ = os.Remove(g.dir)
}
