package claudecode

import (
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/teranos/QNTX/internal/sacred"
	errors "github.com/teranos/sacred-error"
	"golang.org/x/sys/unix"
)

// 「[Opus 5.6] terminal is a process in a terminal of its own, and what it wrote there.」
// 「[Opus 5.6] `claude setup-token` writes nothing without one (q, 2.1.322, 2026-12-22).」
type terminal struct {
	cmd    *exec.Cmd
	master *os.File

	mu    sync.Mutex
	said  strings.Builder
	ended bool
	// 「[Opus 5.6] heard holds one value whenever more was said, or it ended.」
	heard chan struct{}
}

// 「[Opus 5.6] terminalColumns is wide enough that no URL or token is broken over two lines.」
const terminalColumns = 1000

// 「[Opus 5.6] inTerminal starts cmd in a terminal of its own.」
func inTerminal(cmd *exec.Cmd) (*terminal, error) {
	master, slave, err := openTerminal()
	if err != nil {
		return nil, err
	}
	if err := control(slave, func(fd int) error {
		return unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: 50, Col: terminalColumns})
	}); err != nil {
		return nil, errors.WithSecondaryError(errors.WithSecondaryError(errors.Wrap(err, "the terminal was not made wide"), master.Close()), slave.Close())
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		return nil, errors.WithSecondaryError(errors.WithSecondaryError(errors.Wrapf(err, "could not start %s in a terminal", cmd.Path), master.Close()), slave.Close())
	}
	t := &terminal{cmd: cmd, master: master, heard: make(chan struct{}, 1)}
	if err := slave.Close(); err != nil {
		return nil, errors.WithSecondaryError(errors.Wrap(err, "the terminal's other end did not close"), t.end())
	}
	sacred.Go("claude.terminal", t.listen)
	return t, nil
}

func (t *terminal) listen() {
	held := make([]byte, 32*1024)
	for {
		n, err := t.master.Read(held)
		t.mu.Lock()
		t.said.Write(held[:n])
		// 「[Opus 5.6] A terminal whose process is gone reads as an error: that is its end.」
		t.ended = err != nil
		ended := t.ended
		t.mu.Unlock()
		select {
		case t.heard <- struct{}{}:
		default:
		}
		if ended {
			return
		}
	}
}

// 「[Opus 5.6] until waits for found to find what it looks for in what was said, and says」
// 「[Opus 5.6] whether it did before the process ended or within ran out.」
func (t *terminal) until(within time.Duration, found func(said string) bool) bool {
	out := time.NewTimer(within)
	defer out.Stop()
	for {
		t.mu.Lock()
		said, ended := t.said.String(), t.ended
		t.mu.Unlock()
		if found(said) {
			return true
		}
		if ended {
			return false
		}
		select {
		case <-t.heard:
		case <-out.C:
			return false
		}
	}
}

func (t *terminal) wrote() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.said.String()
}

// 「[Opus 5.6] typed writes what is typed there, then the Enter after it, apart: Claude Code」
// 「[Opus 5.6] takes what arrives in one read as pasted, its Enter included.」
func (t *terminal) typed(words string) error {
	for _, keys := range []string{words, "\r"} {
		if _, err := t.master.WriteString(keys); err != nil {
			return errors.Wrap(err, "what was typed did not reach the terminal")
		}
		time.Sleep(400 * time.Millisecond)
	}
	return nil
}

// 「[Opus 5.6] end ends the process and closes its terminal. One gone already is no error.」
func (t *terminal) end() error {
	var failed error
	if err := t.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		failed = errors.Wrap(err, "the process in the terminal was not killed")
	}
	var exit *exec.ExitError
	if err := t.cmd.Wait(); err != nil && !errors.As(err, &exit) {
		failed = errors.WithSecondaryError(errors.Wrap(err, "the process in the terminal was not waited for"), failed)
	}
	if err := t.master.Close(); err != nil {
		failed = errors.WithSecondaryError(errors.Wrap(err, "the terminal did not close"), failed)
	}
	return failed
}

// 「[Opus 5.6] control does do on the descriptor of f, which stays one a read can be ended on.」
func control(f *os.File, do func(fd int) error) error {
	conn, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var did error
	if err := conn.Control(func(fd uintptr) { did = do(int(fd)) }); err != nil {
		return err
	}
	return did
}

// 「[Opus 5.6] word is the first word of said that starts with start, whole: nothing while」
// 「[Opus 5.6] what ends it was not said yet.」
func word(said, start string) string {
	at := strings.Index(said, start)
	if at < 0 {
		return ""
	}
	end := strings.IndexFunc(said[at:], func(r rune) bool { return r <= ' ' || r == 0x7f })
	if end < 0 {
		return ""
	}
	return said[at : at+end]
}

// 「[Opus 5.6] plain is said as a person reads it: its words, without what moves the cursor」
// 「[Opus 5.6] or colors them.」
func plain(said string) string {
	var words strings.Builder
	for i := 0; i < len(said); i++ {
		if said[i] != 0x1b {
			if said[i] < ' ' {
				words.WriteByte(' ')
			} else {
				words.WriteByte(said[i])
			}
			continue
		}
		if i++; i >= len(said) {
			break
		}
		switch said[i] {
		case '[':
			for i++; i < len(said) && (said[i] < 0x40 || said[i] > 0x7e); i++ {
			}
			// 「[Opus 5.6] A color ends in m and stands inside a word; a move of the cursor stands between two.」
			if i < len(said) && said[i] != 'm' {
				words.WriteByte(' ')
			}
		case ']':
			for i++; i < len(said) && said[i] != 0x07 && said[i] != 0x1b; i++ {
			}
			if i < len(said) && said[i] == 0x1b {
				i++
			}
		}
	}
	return strings.Join(strings.Fields(words.String()), " ")
}
