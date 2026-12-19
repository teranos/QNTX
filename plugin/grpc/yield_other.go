//go:build !linux

package grpc

import (
	errors "github.com/teranos/sacred-error"
	"golang.org/x/sys/unix"
)

// giveWay sets the process pid to the lowest priority the system has for it.
// Only Linux has an idle class for the CPU and the disk.
func giveWay(pid int) error {
	if err := unix.Setpriority(unix.PRIO_PROCESS, pid, 19); err != nil {
		return errors.Wrapf(err, "process %d is not at the lowest priority", pid)
	}
	return nil
}

// 「[Opus 5.5] mostMemory: only Linux is asked what a process took.」
func mostMemory(int) (int64, error) { return 0, nil }
