//go:build cgo && rustsqlite && !quickdev

package rustdriver_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/ats/storage/sqlitecgo"
	"github.com/teranos/QNTX/internal/db/rustdriver"
)

// 「[Fable 5.2, Opus 5.5] A read that takes long: rows counted one by one.」
const long = `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c WHERE x < 20000000) SELECT COUNT(*) FROM c`

func opened(t *testing.T) *sql.DB {
	t.Helper()
	store, err := sqlitecgo.NewFileStore(filepath.Join(t.TempDir(), "store.db"))
	require.NoError(t, err)
	db := sql.OpenDB(rustdriver.Connector("test", store.StorePtr(), store.ReadConnPtr(), store.Mu(), store.MuRead(), store))
	db.SetMaxOpenConns(8)
	t.Cleanup(func() { require.NoError(t, db.Close()); require.NoError(t, store.Close()) })
	return db
}

// 「[Fable 5.2, Opus 5.5] reading starts n long reads and answers when they are all done.」
func reading(t *testing.T, db *sql.DB, n int) (done func() bool, wait func()) {
	t.Helper()
	var all sync.WaitGroup
	ended := make(chan struct{})
	for range n {
		all.Add(1)
		go func() {
			defer all.Done()
			var rows int
			if err := db.QueryRow(long).Scan(&rows); err != nil {
				t.Errorf("the long read failed: %v", err)
			}
		}()
	}
	go func() { all.Wait(); close(ended) }()
	time.Sleep(100 * time.Millisecond)
	return func() bool {
		select {
		case <-ended:
			return true
		default:
			return false
		}
	}, func() { <-ended }
}

// "K can be healthy and stable and i know it"
func TestALongReadHoldsNoOther(t *testing.T) {
	db := opened(t)
	done, wait := reading(t, db, 1)
	defer wait()
	var tables int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM sqlite_master").Scan(&tables))
	require.False(t, done(), "the short read waited until the long one was done")
	require.Positive(t, tables)
}

func TestAReservedConnectionWaitsBehindNoRead(t *testing.T) {
	db := opened(t)
	own, err := db.Conn(context.Background())
	require.NoError(t, err)
	defer func() { require.NoError(t, own.Close()) }()
	require.NoError(t, own.Raw(func(c any) error { c.(interface{ Reserve() }).Reserve(); return nil }))

	// 「[Fable 5.2, Opus 5.5] More long reads than the store has read connections.」
	done, wait := reading(t, db, 6)
	defer wait()
	var tables int
	require.NoError(t, own.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM sqlite_master").Scan(&tables))
	require.False(t, done(), "the reserved read waited until the long ones were done")
}

// 「[Fable 5.2, Opus 5.5] What is committed is read at once, whichever connection reads it.」
func TestAWriteIsReadByEveryConnection(t *testing.T) {
	db := opened(t)
	_, err := db.Exec("CREATE TABLE held (n INTEGER)")
	require.NoError(t, err)
	for n := 1; n <= 40; n++ {
		_, err := db.Exec("INSERT INTO held VALUES (?)", n)
		require.NoError(t, err)
		var rows int
		require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM held").Scan(&rows))
		require.Equal(t, n, rows)
	}
}
