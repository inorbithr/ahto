package guest

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"time"

	"golang.org/x/sys/unix"
)

// The home of the user commands run as by default, and the guest's host name.
const (
	homeDir  = "/home/ahto"
	homeUID  = 1000
	hostname = "sandbox"
)

func logf(format string, args ...any) {
	_, _ = fmt.Fprintf(os.Stderr, "ahto-guest: "+format+"\n", args...)
}

type mount struct {
	src, target, fstype string
	flags               uintptr
	data                string
}

// mounts are the file systems of the guest. The root image is read only; everything a
// command may write is a tmpfs or the work disk. None of them, the root included,
// honours set-id bits or device nodes, so the user commands run as can never gain root
// through a setuid program, even one a later image adds.
var mounts = []mount{
	{"", "/", "", unix.MS_REMOUNT | unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NODEV, ""},
	{"proc", "/proc", "proc", unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC, ""},
	{"sysfs", "/sys", "sysfs", unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC, ""},
	{"devtmpfs", "/dev", "devtmpfs", unix.MS_NOSUID, "mode=0755"},
	{"devpts", "/dev/pts", "devpts", unix.MS_NOSUID | unix.MS_NOEXEC, "gid=5,mode=0620,ptmxmode=0666"},
	{"tmpfs", "/dev/shm", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=1777"},
	{"cgroup2", "/sys/fs/cgroup", "cgroup2", unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC, ""},
	{"tmpfs", "/tmp", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=1777"},
	{"tmpfs", "/run", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=0755"},
	{"tmpfs", "/home", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=0755"},
	{"/dev/vdb", "/work", "ext4", unix.MS_NOSUID | unix.MS_NODEV, ""},
}

// Init is PID 1 of the guest. It mounts the file systems, brings up lo, starts the agent
// as its child and reaps every orphan. It powers the VM off when the host sends
// Ctrl-Alt-Del, when it gets SIGTERM, or when the agent dies. It never returns.
func Init() {
	if err := setup(); err != nil {
		logf("init: %v", err)
		poweroff()
	}
	sigs := make(chan os.Signal, 8)
	signal.Notify(sigs, unix.SIGINT, unix.SIGTERM, unix.SIGCHLD)
	agent, err := os.StartProcess("/proc/self/exe", []string{"ahto-guest", "agent"}, &os.ProcAttr{
		Dir:   "/",
		Env:   []string{"PATH=/usr/local/bin:/usr/bin:/bin"},
		Files: []*os.File{nil, os.Stdout, os.Stderr},
	})
	if err != nil {
		logf("init: start the agent: %v", err)
		poweroff()
	}
	logf("init: ready")
	for sig := range sigs {
		if sig != unix.SIGCHLD {
			logf("init: %v, powering off", sig)
			poweroff()
		}
		for {
			var ws unix.WaitStatus
			pid, err := unix.Wait4(-1, &ws, unix.WNOHANG, nil)
			if pid <= 0 || err != nil {
				break
			}
			if pid == agent.Pid {
				logf("init: the agent ended (%v), powering off", ws)
				poweroff()
			}
		}
	}
}

func setup() error {
	for _, m := range mounts {
		if err := os.MkdirAll(m.target, 0o755); err != nil && !errors.Is(err, unix.EROFS) { //nolint:gosec // a mount point every guest user may enter
			return err
		}
		err := unix.Mount(m.src, m.target, m.fstype, m.flags, m.data)
		if err != nil && (!errors.Is(err, unix.EBUSY) || m.fstype != "devtmpfs") {
			return fmt.Errorf("mount %s: %w", m.target, err)
		}
	}
	if err := os.Mkdir(homeDir, 0o755); err != nil { //nolint:gosec // the user's home, chowned to the user below
		return err
	}
	if err := os.Chown(homeDir, homeUID, homeUID); err != nil {
		return err
	}
	if err := unix.Sethostname([]byte(hostname)); err != nil {
		return err
	}
	if err := loUp(); err != nil {
		return fmt.Errorf("lo: %w", err)
	}
	// Ctrl-Alt-Del, which is how the host asks for a clean stop, now sends SIGINT to
	// PID 1 instead of rebooting at once.
	return unix.Reboot(unix.LINUX_REBOOT_CMD_CAD_OFF)
}

// loUp brings up the loopback device, the only network device the guest has.
func loUp() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	ifr, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, ifr); err != nil {
		return err
	}
	ifr.SetUint16(ifr.Uint16() | unix.IFF_UP)
	return unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, ifr)
}

// poweroff kills every process, flushes the work disk and resets the VM, which ends
// Firecracker.
func poweroff() {
	_ = unix.Kill(-1, unix.SIGKILL)
	time.Sleep(50 * time.Millisecond)
	unix.Sync()
	_ = unix.Unmount("/work", 0)
	_ = unix.Reboot(unix.LINUX_REBOOT_CMD_RESTART)
	for {
		time.Sleep(time.Hour)
	}
}
