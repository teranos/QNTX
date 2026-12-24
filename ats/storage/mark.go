package storage

import (
	"os"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// FileMark is a Mark kept in a file beside the operational db: one RFC3339
// instant, which a person can read, and delete to make the next open take in
// the whole record again.
type FileMark struct {
	Path string
}

func (m FileMark) Read() (time.Time, bool, error) {
	body, err := os.ReadFile(m.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return time.Time{}, false, nil
		}
		return time.Time{}, false, errors.Wrapf(err, "failed to read the take-in mark at %s", m.Path)
	}
	at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(body)))
	if err != nil {
		return time.Time{}, false, errors.Wrapf(err, "the take-in mark at %s is not an RFC3339 instant", m.Path)
	}
	return at, true, nil
}

func (m FileMark) Write(at time.Time) error {
	body := at.UTC().Format(time.RFC3339Nano) + "\n"
	if err := os.WriteFile(m.Path, []byte(body), 0o640); err != nil {
		return errors.Wrapf(err, "failed to write the take-in mark at %s", m.Path)
	}
	return nil
}

// FileSentMark is a SentMark kept in a file beside the landing file: the id
// of the last attestation sent to the record, which a person can read.
// Deleting it makes the next open count everything the file holds as sent.
type FileSentMark struct {
	Path string
}

func (m FileSentMark) Read() (string, bool, error) {
	body, err := os.ReadFile(m.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, errors.Wrapf(err, "failed to read the send mark at %s", m.Path)
	}
	id := strings.TrimSpace(string(body))
	if id == "" {
		return "", false, errors.Newf("the send mark at %s names no attestation", m.Path)
	}
	return id, true, nil
}

// Write replaces the mark through a rename, so a reader never finds half an id.
func (m FileSentMark) Write(id string) error {
	next := m.Path + ".next"
	if err := os.WriteFile(next, []byte(id+"\n"), 0o640); err != nil {
		return errors.Wrapf(err, "failed to write the send mark at %s", next)
	}
	if err := os.Rename(next, m.Path); err != nil {
		return errors.Wrapf(err, "failed to move the send mark into place at %s", m.Path)
	}
	return nil
}

// 「[Opus 5.6] FilesMark keeps which of the record's files the landing file holds every row of, beside the」
// 「[Opus 5.6] landing file, a path to a line. Deleting it makes the next open read the record.」
type FilesMark struct {
	Path string
}

func (m FilesMark) Read() ([]string, error) {
	body, err := os.ReadFile(m.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, errors.Wrapf(err, "failed to read which files are held at %s", m.Path)
	}
	var files []string
	for _, line := range strings.Split(string(body), "\n") {
		if line != "" {
			files = append(files, line)
		}
	}
	return files, nil
}

// 「[Opus 5.6] Write replaces the mark through a rename, so a reader never finds half a list.」
func (m FilesMark) Write(files []string) error {
	var body strings.Builder
	for _, file := range files {
		body.WriteString(file)
		body.WriteByte('\n')
	}
	next := m.Path + ".next"
	if err := os.WriteFile(next, []byte(body.String()), 0o640); err != nil {
		return errors.Wrapf(err, "failed to write which files are held at %s", next)
	}
	if err := os.Rename(next, m.Path); err != nil {
		return errors.Wrapf(err, "failed to move which files are held into place at %s", m.Path)
	}
	return nil
}
