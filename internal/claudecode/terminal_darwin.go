package claudecode

import (
	"bytes"
	"os"
	"syscall"
	"unsafe"

	errors "github.com/teranos/sacred-error"
	"golang.org/x/sys/unix"
)

// 「[Opus 5.6] openTerminal is a new terminal: the end the node holds, and the process's.」
func openTerminal() (master, slave *os.File, err error) {
	master, err = os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, errors.Wrap(err, "this node gave no terminal")
	}
	// 「[Opus 5.6] What TIOCPTYGNAME writes is at most 128 bytes, its size in the request itself.」
	var name [128]byte
	err = control(master, func(fd int) error {
		for _, ask := range []struct {
			request uintptr
			at      unsafe.Pointer
		}{{unix.TIOCPTYGRANT, nil}, {unix.TIOCPTYUNLK, nil}, {unix.TIOCPTYGNAME, unsafe.Pointer(&name[0])}} {
			if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), ask.request, uintptr(ask.at)); errno != 0 {
				return errors.Wrapf(errno, "the terminal refused %#x", ask.request)
			}
		}
		return nil
	})
	if err == nil {
		slave, err = os.OpenFile(string(name[:bytes.IndexByte(name[:], 0)]), os.O_RDWR|unix.O_NOCTTY, 0)
	}
	if err != nil {
		return nil, nil, errors.WithSecondaryError(errors.Wrap(err, "the terminal did not open"), master.Close())
	}
	return master, slave, nil
}
