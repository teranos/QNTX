//go:build cgo && !quickdev

package commands

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/storage/sqlitecgo"
	"github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/db/rustdriver"
	"github.com/teranos/QNTX/internal/logger"
	"github.com/teranos/QNTX/internal/nodedid"
	"github.com/teranos/QNTX/internal/otlp"
	"github.com/teranos/QNTX/internal/sqlclose"
	"github.com/teranos/QNTX/server"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

var driverOnce sync.Once

// 「[Opus 5.6] openSpansFile opens the file the node keeps its spans in, beside the operational store.」
func openSpansFile(dbPath string) (*server.SpansFile, error) {
	path := strings.TrimSuffix(dbPath, ".db") + "-spans.db"
	store, err := sqlitecgo.NewFileStore(path)
	if err != nil {
		return nil, errors.Wrapf(err, "the file the node keeps its spans in did not open at %s", path)
	}
	db := sql.OpenDB(rustdriver.Connector("spans", store.StorePtr(), store.ReadConnPtr(), store.Mu(), store.MuRead(), store))
	db.SetMaxOpenConns(4)
	return &server.SpansFile{DB: db, WALCheckpointer: store, Close: func() error {
		return sqlclose.With(db.Close(), store.Close(), "the store of the spans")
	}}, nil
}

// registerDriver registers the Rust SQL driver once per process, for either
// backend. Every store this process opens, namespaces' included, goes through
// it, and a call that holds one names its statement.
func registerDriver(rustStore *sqlitecgo.RustStore) {
	driverOnce.Do(func() {
		rustdriver.Register(rustStore.StorePtr(), rustStore.ReadConnPtr(), rustStore.Mu(), rustStore.MuRead(), rustStore)
		rustdriver.OnSlowCall(time.Second, func(c rustdriver.SlowCall) {
			said := []any{"conn", c.Conn, "caller", c.Caller, "waited", c.Waited, "ran", c.Ran, "sql", c.SQL}
			if c.BegunBy != "" {
				said = append(said, "begun_by", c.BegunBy, "statements", c.Statements, "in_statements", c.InStatements)
			}
			if c.CalledBy != "" {
				said = append(said, "called_by", c.CalledBy)
			}
			logger.Logger.Warnw("A call into the store was slow", said...)
			// "and it can just be qntx-native idea of spants following what sentry and otel gives us."
			//
			// 「[Opus 5.5] The slow call is a span the node keeps, beside the request it was slow in.」
			otlp.KeepOwn(storeCallSpan(c))
		})
	})
}

// 「[Opus 5.5] storeCallSpan is a slow call as a span: from when it asked for its mutex to」
// 「[Opus 5.5] when Rust was done, with the wait and the run apart, named by its connection.」
func storeCallSpan(c rustdriver.SlowCall) otlp.Ended {
	span := otlp.Ended{
		Name:    "store " + c.Conn,
		Kind:    "internal",
		Started: c.Asked,
		Ended:   c.Asked.Add(c.Waited + c.Ran),
		Status:  "Unset",
		Attributes: map[string]any{
			"db.system.name":       "sqlite",
			"db.query.text":        c.SQL,
			"qntx.store.caller":    c.Caller,
			"qntx.store.waited_ns": c.Waited.Nanoseconds(),
			"qntx.store.ran_ns":    c.Ran.Nanoseconds(),
		},
	}
	if c.BegunBy != "" {
		span.Attributes["qntx.store.begun_by"] = c.BegunBy
		span.Attributes["qntx.store.statements"] = c.Statements
		span.Attributes["qntx.store.in_statements_ns"] = c.InStatements.Nanoseconds()
	}
	if c.CalledBy != "" {
		span.Attributes["qntx.store.called_by"] = c.CalledBy
	}
	return span
}

// openSqliteDatabase creates the SQLite-backed setup: Rust owns the SQLite
// connection, Go's *sql.DB routes all SQL through Rust via the "rustsqlite"
// driver.
func openSqliteDatabase(cfg *config.Config, dbPath string) (*sql.DB, ats.AttestationStore, string, any, error) {
	dbPath, err := sqlitePath(dbPath)
	if err != nil {
		return nil, nil, "", nil, err
	}

	// Create Rust store (runs all migrations, sets up WAL/FK/busy_timeout)
	rustStore, err := sqlitecgo.NewFileStore(dbPath)
	if err != nil {
		return nil, nil, "", nil, errors.Wrapf(err, "failed to create Rust store at %s", dbPath)
	}

	// Start priority write queue — POST (high) jumps ahead of plugin writes (low).
	rustStore.StartWriteQueue(8, 64)

	registerDriver(rustStore)

	// Open *sql.DB through the Rust driver.
	// MaxOpenConns(4) lets multiple goroutines reach the driver concurrently.
	// 「[Fable 5.2, Opus 5.5] The driver's RustConn is stateless (Close is a no-op): writes go through」
	// 「[Fable 5.2, Opus 5.5] the store's one write connection, reads through its pool of them.」
	// With MaxOpenConns(1), reads and writes queue behind each other at the Go
	// pool layer even though the driver can handle them in parallel via separate
	// read/write connections (WAL mode). 4 slots eliminate the pool bottleneck.
	database, err := sql.Open("rustsqlite", dbPath)
	if err != nil {
		err = errors.Wrapf(err, "failed to open rustsqlite driver")
		return nil, nil, "", nil, sqlclose.With(err, rustStore.Close(), "the rust store")
	}
	database.SetMaxOpenConns(4)

	if err := nameTheNode(cfg, nodedid.StoreOf(database)); err != nil {
		err = sqlclose.With(err, database.Close(), "the database")
		return nil, nil, "", nil, sqlclose.With(err, rustStore.Close(), "the rust store")
	}

	// Create attestation store wrapping the Rust backend. A sqlite node keeps
	// one universe — ADR-026 does not put namespaces on sqlite — and this is it.
	atsStore, err := storage.NewStoreFromRust(rustStore, logger.Logger, auth.NamespaceDefault())
	if err != nil {
		err = errors.Wrapf(err, "failed to create attestation store")
		err = sqlclose.With(err, database.Close(), "the database")
		return nil, nil, "", nil, sqlclose.With(err, rustStore.Close(), "the rust store")
	}

	// Start mutex watchdog — only logs + dumps when there are actual waiters.
	// Write holder info is surfaced in the UI via live status; the watchdog
	// is now exclusively for diagnosing real contention (blocked goroutines).
	sqlitecgo.StartMutexWatchdog(rustStore.Mu(), sqlitecgo.WatchdogConfig{
		Interval: 30 * time.Second,
		Timeout:  5 * time.Second,
		OnAlert: func(blocked time.Duration) {
			holder, held := rustStore.WriteHolderInfo()
			if holder == "" {
				holder = "unknown"
			}

			buf := make([]byte, 64*1024)
			n := runtime.Stack(buf, true)
			dump := string(buf[:n])
			waiters := extractWaiters(dump)

			// No waiters = lock is held but nobody is blocked. Skip the log.
			if waiters == "none" {
				return
			}

			dir := "tmp/watchdog"
			if err := os.MkdirAll(dir, 0755); err != nil {
				logger.Logger.Warnf("Watchdog dump directory not created: %v", err)
			}
			filename := time.Now().Format("2006-01-02T15-04-05") + ".txt"
			path := filepath.Join(dir, filename)
			if err := os.WriteFile(path, buf[:n], 0644); err != nil {
				logger.Logger.Warnf("Watchdog stack dump not written to %s: %v", path, err)
				path = "(not written: " + err.Error() + ")"
			}

			logger.Logger.Warnf("RustStore mutex contention — op: %s (held %s) — waiters: [%s] — dump: %s",
				holder, held.Truncate(time.Millisecond), waiters, path)
		},
	})

	return database, atsStore, dbPath, rustStore, nil
}

// extractWaiters scans a goroutine dump for goroutines blocked waiting on
// the write mutex or write queue result. Returns a comma-separated list of
// callers, e.g. "put:high, batch-put, watcher:evaluate".
func extractWaiters(dump string) string {
	blocks := strings.Split(dump, "\n\n")
	var waiters []string
	for _, block := range blocks {
		lines := strings.Split(block, "\n")
		// A waiter is a goroutine that contains "semacquire" (mutex contention)
		// or is blocked on chan receive after SubmitWrite.
		isWaiting := false
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.Contains(trimmed, "semacquire") || strings.Contains(trimmed, "SubmitWrite") {
				isWaiting = true
				break
			}
		}
		if !isWaiting {
			continue
		}
		// Find the deepest QNTX application frame to identify the caller
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.Contains(trimmed, "QNTX/") &&
				!strings.Contains(trimmed, "writequeue") &&
				!strings.Contains(trimmed, "watchdog") &&
				!strings.Contains(trimmed, "runtime") {
				if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
					caller := trimmed[idx+1:]
					if spaceIdx := strings.Index(caller, " "); spaceIdx > 0 {
						caller = caller[:spaceIdx]
					}
					waiters = append(waiters, caller)
				}
				break
			}
		}
	}
	if len(waiters) == 0 {
		return "none"
	}
	return strings.Join(waiters, ", ")
}
