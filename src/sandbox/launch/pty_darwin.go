package launch

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	getTermios      = unix.TIOCGETA
	setTermios      = unix.TIOCSETA
	setTermiosFlush = unix.TIOCSETAF // TCSAFLUSH
)

func flushInput(fd int) error { return unix.IoctlSetPointerInt(fd, unix.TIOCFLUSH, 1) } // FREAD

// OpenPTY makes a fresh pty pair and answers the path of its program side. Neither end
// becomes the caller's controlling terminal.
func OpenPTY() (ptm, pts *os.File, name string, err error) {
	ptm, err = os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, "", err
	}
	fd := int(ptm.Fd())
	var buf [128]byte // the size TIOCPTYGNAME is declared with
	err = unix.IoctlSetInt(fd, unix.TIOCPTYGRANT, 0)
	if err == nil {
		err = unix.IoctlSetInt(fd, unix.TIOCPTYUNLK, 0)
	}
	if err == nil {
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&buf[0]))); errno != 0 { //nolint:gosec,staticcheck // G103: the ioctl writes into buf; SA1019: x/sys has no wrapper for it
			err = errno
		}
	}
	if err == nil {
		name = unix.ByteSliceToString(buf[:])
		pts, err = os.OpenFile(name, os.O_RDWR|unix.O_NOCTTY, 0) //nolint:gosec // G304: the pty just made
	}
	if err != nil {
		_ = ptm.Close()
		return nil, nil, "", err
	}
	return ptm, pts, name, nil
}
