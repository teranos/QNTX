package claudecode

import (
	"os"
	"strconv"

	errors "github.com/teranos/sacred-error"
	"golang.org/x/sys/unix"
)

// 「[Opus 5.6] openTerminal is a new terminal: the end the node holds, and the process's.」
func openTerminal() (master, slave *os.File, err error) {
	master, err = os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, errors.Wrap(err, "this node gave no terminal")
	}
	var number int
	err = control(master, func(fd int) error {
		if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
			return errors.Wrap(err, "the terminal was not unlocked")
		}
		var err error
		number, err = unix.IoctlGetInt(fd, unix.TIOCGPTN)
		return errors.Wrap(err, "the terminal has no number")
	})
	if err == nil {
		slave, err = os.OpenFile("/dev/pts/"+strconv.Itoa(number), os.O_RDWR|unix.O_NOCTTY, 0)
	}
	if err != nil {
		return nil, nil, errors.WithSecondaryError(errors.Wrap(err, "the terminal did not open"), master.Close())
	}
	return master, slave, nil
}
