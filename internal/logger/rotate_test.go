package logger

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func sizeOf(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.Size()
}

// Past its most the file becomes its .1 and starts again; nothing written is lost.
func TestTheLogFileRotatesPastItsMost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qntx.log")
	r, err := openRotating(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	line := bytes.Repeat([]byte("x"), 30)
	for range 4 {
		if _, err := r.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	if got := sizeOf(t, path+".1"); got != 90 {
		t.Errorf("the rotated file holds %d bytes, want 90", got)
	}
	if got := sizeOf(t, path); got != 30 {
		t.Errorf("the log file holds %d bytes, want 30", got)
	}
}

// A file already past its most when the node starts is moved aside before anything is written.
func TestALogFileAlreadyPastItsMostIsMovedAsideAtOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qntx.log")
	if err := os.WriteFile(path, bytes.Repeat([]byte("o"), 500), 0644); err != nil {
		t.Fatal(err)
	}
	r, err := openRotating(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.WriteString("new\n"); err != nil {
		t.Fatal(err)
	}
	if got := sizeOf(t, path+".1"); got != 500 {
		t.Errorf("the old file was not moved aside whole: %d bytes", got)
	}
	if got := sizeOf(t, path); got != 4 {
		t.Errorf("the log file holds %d bytes, want 4", got)
	}
}

// However much is written, the file and its .1 together stay within twice its most.
func TestTheLogFileStaysBounded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "qntx.log")
	r, err := openRotating(path, 1000)
	if err != nil {
		t.Fatal(err)
	}
	line := bytes.Repeat([]byte("y"), 99)
	for range 1000 {
		if _, err := r.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	if total := sizeOf(t, path) + sizeOf(t, path+".1"); total > 2000 {
		t.Errorf("the log file and its .1 hold %d bytes, past twice its most", total)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("rotation left %d files, want the file and its .1", len(entries))
	}
}

// 「[Opus 5.5] A bounded file and its .1 together hold at most what it was opened with.」
func TestABoundedFileWithItsOneHoldsAtMostItsMost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "switchai-py.log")
	f, err := OpenBounded(path, 399)
	if err != nil {
		t.Fatal(err)
	}
	line := bytes.Repeat([]byte("x"), 40)
	for range 50 {
		if _, err := f.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	if total := sizeOf(t, path) + sizeOf(t, path+".1"); total > 399 {
		t.Errorf("the log and its .1 hold %d bytes, want at most 399", total)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if f.Name() != path {
		t.Errorf("the file is named %s, want %s", f.Name(), path)
	}
}

// 「[Opus 5.5] A closed log is not opened again by a write that would rotate it.」
func TestAClosedBoundedFileIsNotOpenedAgainByAWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugin.log")
	f, err := OpenBounded(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(bytes.Repeat([]byte("x"), 50)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if n, err := f.Write([]byte("y")); err == nil {
		t.Errorf("a write after Close wrote %d bytes", n)
	}
	if f.file != nil {
		t.Errorf("a write after Close opened %s again", path)
	}
}

// 「[Opus 5.5] A log larger than its bound when opened, as switchai-py's 438 MB was, is held」
// 「[Opus 5.5] to it with its .1: of what was there, the last is kept.」
func TestALogPastItsBoundWhenOpenedIsHeldToItsLast(t *testing.T) {
	path := filepath.Join(t.TempDir(), "switchai-py.log")
	before := append(bytes.Repeat([]byte("o"), 300), bytes.Repeat([]byte("n"), 100)...)
	if err := os.WriteFile(path, before, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".1", bytes.Repeat([]byte("z"), 500), 0644); err != nil {
		t.Fatal(err)
	}
	f, err := OpenBounded(path, 200)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.HoldOne(); err != nil {
		t.Fatal(err)
	}
	if total := sizeOf(t, path) + sizeOf(t, path+".1"); total > 200 {
		t.Errorf("the log and its .1 hold %d bytes, want at most 200", total)
	}
	one, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if want := before[len(before)-100:]; !bytes.Equal(one, want) {
		t.Errorf("the .1 holds %q, want the last 100 bytes of the log", one)
	}
}
