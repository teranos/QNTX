//go:build rustsqlite && !quickdev

package rustdriver_test

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/teranos/QNTX/ats/storage/sqlitecgo"
	"github.com/teranos/QNTX/internal/db/rustdriver"
)

// "insane right, how often the metrics readers have fucked us over so hard"
//
// 「[Opus 5.5] q's watcher dequeue held the write lock up to 14 s waiting for the read」
// 「[Opus 5.5] connection a long read held. A read inside a transaction waits for no read, and」
// 「[Opus 5.5] sees what the transaction wrote.」
func TestAReadInsideATransactionWaitsForNoReadAndSeesItsOwnWrite(t *testing.T) {
	store, err := sqlitecgo.NewFileStore(filepath.Join(t.TempDir(), "qntx.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if store.ReadConnPtr() == nil {
		t.Fatal("a file store holds a read connection, which this is about")
	}
	db := sql.OpenDB(rustdriver.Connector("", store.StorePtr(), store.ReadConnPtr(), store.Mu(), store.MuRead(), store))
	t.Cleanup(func() { _ = db.Close() })

	// 「[Opus 5.5] A long read holds the read connection for as long as this test says.」
	store.MuRead().Lock()
	released := false
	release := func() {
		if !released {
			released = true
			store.MuRead().Unlock()
		}
	}
	t.Cleanup(release)

	seen := make(chan int, 1)
	failed := make(chan error, 1)
	go func() {
		tx, err := db.Begin()
		if err != nil {
			failed <- err
			return
		}
		at := time.Now().UTC().Format(time.RFC3339)
		if _, err := tx.Exec(`INSERT INTO watcher_execution_queue (watcher_id, attestation_json, not_before, created_at, updated_at) VALUES (?, '{}', ?, ?, ?)`,
			"w-held", at, at, at); err != nil {
			_ = tx.Rollback()
			failed <- err
			return
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM watcher_execution_queue WHERE watcher_id = ?`, "w-held").Scan(&n); err != nil {
			_ = tx.Rollback()
			failed <- err
			return
		}
		if err := tx.Commit(); err != nil {
			failed <- err
			return
		}
		seen <- n
	}()

	select {
	case n := <-seen:
		if n != 1 {
			t.Errorf("the read inside the transaction saw %d of the rows it wrote, want 1", n)
		}
	case err := <-failed:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		release()
		t.Fatal("the read inside the transaction waited for the read connection a long read held")
	}
}
