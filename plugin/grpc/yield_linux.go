//go:build linux

package grpc

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	errors "github.com/teranos/sacred-error"
	"golang.org/x/sys/unix"
)

// ioprioIdle is ioprio_set(2)'s value for the idle class: a disk request of
// this process is served when no other is waiting.
const (
	ioprioWhoProcess = 1
	ioprioClassIdle  = 3
	ioprioClassShift = 13
)

// giveWay puts every thread of the process pid at SCHED_IDLE, which runs only
// on a CPU nothing else wants, and in the idle class for the disk.
func giveWay(pid int) error {
	tasks, err := os.ReadDir(filepath.Join("/proc", strconv.Itoa(pid), "task"))
	if err != nil {
		return errors.Wrapf(err, "the threads of process %d did not read", pid)
	}
	var failed error
	for _, task := range tasks {
		tid, err := strconv.Atoi(task.Name())
		if err != nil {
			continue
		}
		attr := unix.SchedAttr{Size: unix.SizeofSchedAttr, Policy: unix.SCHED_IDLE}
		if err := unix.SchedSetAttr(tid, &attr, 0); err != nil && !errors.Is(err, unix.ESRCH) {
			failed = alongside(failed, errors.Wrapf(err, "thread %d of process %d is not at SCHED_IDLE", tid, pid))
		}
		if _, _, errno := unix.Syscall(unix.SYS_IOPRIO_SET, ioprioWhoProcess, uintptr(tid), ioprioClassIdle<<ioprioClassShift); errno != 0 && errno != unix.ESRCH {
			failed = alongside(failed, errors.Wrapf(errno, "thread %d of process %d is not in the idle class for the disk", tid, pid))
		}
	}
	return failed
}

// 「[Opus 5.5] mostMemory is VmHWM of /proc/<pid>/status: the most of it that was in memory at once,」
// 「[Opus 5.5] a file it maps counted in, as a model is.」
func mostMemory(pid int) (int64, error) {
	path := filepath.Join("/proc", strconv.Itoa(pid), "status")
	status, err := os.ReadFile(path)
	if err != nil {
		return 0, errors.Wrapf(err, "what memory process %d took did not read", pid)
	}
	for _, line := range strings.Split(string(status), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "VmHWM:" {
			continue
		}
		kib, err := strconv.ParseInt(fields[1], 10, 64)
		return kib << 10, errors.Wrapf(err, "VmHWM in %s is not a number: %s", path, line)
	}
	return 0, errors.Newf("%s says no VmHWM", path)
}
