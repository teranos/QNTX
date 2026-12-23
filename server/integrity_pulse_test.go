package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	qntxtest "github.com/teranos/QNTX/internal/testing"
	errors "github.com/teranos/sacred-error"
)

type saidIntegrity struct {
	lines []string
	err   error
}

func (s saidIntegrity) IntegrityCheck() ([]string, error) { return s.lines, s.err }

// "make sure QNTX can boot under a minute"
//
// 「[Opus 5.6] A store found whole is left alone for a week, over restarts; one that was not found」
// 「[Opus 5.6] whole is checked at the next start.」
func TestAStoreFoundWholeIsNotReadAgainForAWeek(t *testing.T) {
	store, db := qntxtest.CreateTestStore(t)
	srv, err := NewQNTXServer(db, servingOne(db, store), filepath.Join(t.TempDir(), "node.db"), 1)
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}
	due := func(at time.Time) time.Duration {
		t.Helper()
		in, err := integrityDueIn(srv.dbPath, at)
		if err != nil {
			t.Fatalf("integrityDueIn: %v", err)
		}
		return in
	}

	if in := due(time.Now()); in != 0 {
		t.Fatalf("a store never checked is due in %s, want now", in)
	}
	for _, not := range []saidIntegrity{
		{lines: []string{"row 7 missing from index"}},
		{err: errors.New("interrupted")},
	} {
		srv.integrityChecker = not
		if srv.checkIntegrity() {
			t.Fatalf("%+v was taken for whole", not)
		}
		if _, err := os.Stat(integrityFile(srv.dbPath)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%+v was written down as whole: %v", not, err)
		}
	}

	srv.integrityChecker = saidIntegrity{lines: []string{"ok"}}
	if !srv.checkIntegrity() {
		t.Fatal("a store that says ok was not taken for whole")
	}
	if in := due(time.Now()); in < integrityEvery-time.Minute || in > integrityEvery {
		t.Fatalf("a store found whole now is due in %s, want %s", in, integrityEvery)
	}
	if in := due(time.Now().Add(integrityEvery + time.Hour)); in != 0 {
		t.Fatalf("a store found whole over a week ago is due in %s, want now", in)
	}
}
