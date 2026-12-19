//go:build rustsqlite && !quickdev

package rustdriver_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/teranos/QNTX/ats/storage/sqlitecgo"
	"github.com/teranos/QNTX/internal/db/rustdriver"
)

// 「[Opus 5.5] Through database/sql, on a store of its own: the transaction is told with the」
// 「[Opus 5.5] function that began it and the statements it ran.」
func TestATransactionThroughDatabaseSQLSaysWhoBeganIt(t *testing.T) {
	store, err := sqlitecgo.NewFileStore(filepath.Join(t.TempDir(), "qntx.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := sql.OpenDB(rustdriver.Connector("", store.StorePtr(), store.ReadConnPtr(), store.Mu(), store.MuRead(), store))
	t.Cleanup(func() { _ = db.Close() })

	var mu sync.Mutex
	var told []rustdriver.SlowCall
	rustdriver.OnSlowCall(0, func(c rustdriver.SlowCall) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(c.SQL, "a transaction") {
			told = append(told, c)
		}
	})
	t.Cleanup(func() { rustdriver.OnSlowCall(time.Hour, func(rustdriver.SlowCall) {}) })

	beginsATransaction(t, db)

	mu.Lock()
	defer mu.Unlock()
	if len(told) != 1 {
		t.Fatalf("told %d transactions, want 1: %+v", len(told), told)
	}
	got := told[0]
	if !strings.Contains(got.BegunBy, "beginsATransaction") || !strings.Contains(got.BegunBy, "tx_test.go:") {
		t.Errorf("the transaction is said begun by %q", got.BegunBy)
	}
	if got.Statements != 2 || got.InStatements > got.Ran {
		t.Errorf("the transaction is told with %d statements, %s of its %s", got.Statements, got.InStatements, got.Ran)
	}
}

func beginsATransaction(t *testing.T, db *sql.DB) {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("UPDATE errors_to_sentry SET source = source WHERE 0"); err != nil {
		t.Fatal(err)
	}
	var one int
	if err := tx.QueryRow("SELECT 1").Scan(&one); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// "the slow-call log doesn't say who called. seems problematic"
//
// 「[Opus 5.5] Through database/sql, a read is told with the helper that made it and who」
// 「[Opus 5.5] called the helper.」
func TestAReadThroughDatabaseSQLSaysWhoCalledIt(t *testing.T) {
	store, err := sqlitecgo.NewFileStore(filepath.Join(t.TempDir(), "qntx.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := sql.OpenDB(rustdriver.Connector("", store.StorePtr(), store.ReadConnPtr(), store.Mu(), store.MuRead(), store))
	t.Cleanup(func() { _ = db.Close() })

	var mu sync.Mutex
	var told []rustdriver.SlowCall
	rustdriver.OnSlowCall(0, func(c rustdriver.SlowCall) {
		mu.Lock()
		defer mu.Unlock()
		if c.SQL == "SELECT 2" {
			told = append(told, c)
		}
	})
	t.Cleanup(func() { rustdriver.OnSlowCall(time.Hour, func(rustdriver.SlowCall) {}) })

	asksThroughAHelper(t, db)

	mu.Lock()
	defer mu.Unlock()
	if len(told) != 1 {
		t.Fatalf("told %d reads, want 1: %+v", len(told), told)
	}
	t.Logf("called_by: %s", told[0].CalledBy)
	got := strings.Split(told[0].CalledBy, " < ")
	if len(got) < 2 || !strings.Contains(got[0], "readsThroughDatabaseSQL tx_test.go:") || !strings.Contains(got[1], "asksThroughAHelper tx_test.go:") {
		t.Errorf("the read is said called by %q", told[0].CalledBy)
	}
}

func asksThroughAHelper(t *testing.T, db *sql.DB) {
	t.Helper()
	readsThroughDatabaseSQL(t, db)
}

func readsThroughDatabaseSQL(t *testing.T, db *sql.DB) {
	t.Helper()
	var two int
	if err := db.QueryRow("SELECT 2").Scan(&two); err != nil {
		t.Fatal(err)
	}
}
