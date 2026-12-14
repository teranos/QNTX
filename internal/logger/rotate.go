package logger

import (
	"io"
	"os"
	"sync"

	errors "github.com/teranos/sacred-error"
)

// fileLogMost is how large the log file grows before it becomes its .1, which
// replaces the one before: the node's file log is at most twice this.
const fileLogMost = 64 << 20

// rotatingFile is the log file, held to fileLogMost.
type rotatingFile struct {
	mu   sync.Mutex
	path string
	file *os.File
	size int64
	most int64
	// 「[Opus 5.5] closed is set by Close: a closed log is not opened again by a write.」
	closed bool
}

// openRotating opens path for appending; one already past most is moved aside first.
func openRotating(path string, most int64) (*rotatingFile, error) {
	r := &rotatingFile{path: path, most: most}
	if err := r.open(); err != nil {
		return nil, err
	}
	if r.size >= most {
		if err := r.rotate(); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *rotatingFile) open() error {
	file, err := os.OpenFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return errors.Wrapf(err, "failed to open log file %s", r.path)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return errors.Wrapf(err, "failed to read the size of log file %s", r.path)
	}
	r.file, r.size = file, info.Size()
	return nil
}

// rotate moves the file to its .1, replacing the one there, and starts it empty.
func (r *rotatingFile) rotate() error {
	closeErr := r.file.Close()
	r.file = nil
	if closeErr != nil {
		if reopened := r.open(); reopened != nil {
			return errors.WithSecondaryError(errors.Wrapf(closeErr, "failed to close log file %s to rotate it", r.path), reopened)
		}
		return errors.Wrapf(closeErr, "failed to close log file %s to rotate it", r.path)
	}
	if err := os.Rename(r.path, r.path+".1"); err != nil {
		// Not moved aside, it is reopened as it was, and written on.
		if reopened := r.open(); reopened != nil {
			return errors.WithSecondaryError(errors.Wrapf(err, "failed to rotate log file %s", r.path), reopened)
		}
		return errors.Wrapf(err, "failed to rotate log file %s", r.path)
	}
	return r.open()
}

func (r *rotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, errors.Newf("log file %s is closed", r.path)
	}
	if r.size > 0 && r.size+int64(len(p)) > r.most {
		if err := r.rotate(); err != nil && r.file == nil {
			return 0, err
		}
	}
	if r.file == nil {
		return 0, errors.Newf("log file %s is not open", r.path)
	}
	n, err := r.file.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *rotatingFile) WriteString(s string) (int, error) { return r.Write([]byte(s)) }

func (r *rotatingFile) Sync() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file == nil {
		return nil
	}
	return r.file.Sync()
}

func (r *rotatingFile) Name() string { return r.path }

func (r *rotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	return errors.Wrapf(err, "failed to close log file %s", r.path)
}

// 「[Opus 5.5] BoundedFile is a log file that, with its .1, holds at most what it was opened with.」
type BoundedFile = rotatingFile

// 「[Opus 5.5] OpenBounded opens path for appending, so that it and its .1 together hold at」
// 「[Opus 5.5] most bytes: past half of it, the file becomes its .1, replacing the one there.」
func OpenBounded(path string, most int64) (*BoundedFile, error) {
	if most < 2 {
		return nil, errors.Newf("log file %s cannot be held to %d bytes", path, most)
	}
	bounded, err := openRotating(path, most/2)
	if err != nil {
		return nil, err
	}
	return bounded, nil
}

// 「[Opus 5.5] HoldOne keeps of the .1 only its last half of what the file was opened with:」
// 「[Opus 5.5] a log larger than that, from before it was bounded, is held to it when opened.」
func (r *BoundedFile) HoldOne() error {
	one := r.path + ".1"
	info, err := os.Stat(one)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return errors.Wrapf(err, "failed to read the size of %s", one)
	}
	if info.Size() <= r.most {
		return nil
	}
	src, err := os.Open(one)
	if err != nil {
		return errors.Wrapf(err, "failed to open %s to hold it to %d bytes", one, r.most)
	}
	defer src.Close()
	if _, err := src.Seek(info.Size()-r.most, io.SeekStart); err != nil {
		return errors.Wrapf(err, "failed to read the last %d bytes of %s", r.most, one)
	}
	held := one + ".held"
	dst, err := os.OpenFile(held, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
	if err != nil {
		return errors.Wrapf(err, "failed to create %s", held)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(held)
		return errors.Wrapf(err, "failed to keep the last %d bytes of %s", r.most, one)
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(held)
		return errors.Wrapf(err, "failed to write %s", held)
	}
	if err := os.Rename(held, one); err != nil {
		_ = os.Remove(held)
		return errors.Wrapf(err, "failed to put %s in place of %s", held, one)
	}
	return nil
}
