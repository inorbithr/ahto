package launch

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

const (
	getTermios      = unix.TCGETS
	setTermios      = unix.TCSETS
	setTermiosFlush = unix.TCSETSF // TCSAFLUSH
)

func flushInput(fd int) error { return unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIFLUSH) }

// OpenPTY makes a fresh pty pair and answers the path of its program side. Neither end
// becomes the caller's controlling terminal.
func OpenPTY() (ptm, pts *os.File, name string, err error) {
	ptm, err = os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, "", err
	}
	fd := int(ptm.Fd())
	n, err := unix.IoctlGetUint32(fd, unix.TIOCGPTN)
	if err == nil {
		err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0)
	}
	if err == nil {
		name = "/dev/pts/" + strconv.FormatUint(uint64(n), 10)
		pts, err = os.OpenFile(name, os.O_RDWR|unix.O_NOCTTY, 0) //nolint:gosec // G304: the pty just made
	}
	if err != nil {
		_ = ptm.Close()
		return nil, nil, "", err
	}
	return ptm, pts, name, nil
}
