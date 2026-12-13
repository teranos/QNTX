//go:build cgo

package commands

import (
	"database/sql"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/nodedid"
	errors "github.com/teranos/sacred-error"
)

// openDatabase dispatches to the backend-specific opener based on
// cfg.Storage.Backend (ADR-023). Each backend returns the same tuple:
// a *sql.DB for the operational Go-side tables, an ats.AttestationStore for
// attestation CRUD, the resolved path or location (for logging), and an
// opaque handle used by the server for backend-specific hooks
// (WALCheckpointer, etc.) via type assertions.
func openDatabase(dbPath string) (*sql.DB, ats.AttestationStore, string, any, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, "", nil, errors.Wrap(err, "failed to load config for openDatabase")
	}
	if !cfg.Said("storage.backend") {
		return nil, nil, "", nil, errors.New("storage.backend is not said: am.toml names sqlite or parquet, and no store is opened on a guess")
	}
	switch cfg.Storage.Backend {
	case "parquet":
		return openParquetDatabase(cfg, dbPath)
	case "sqlite":
		return openSqliteDatabase(cfg, dbPath)
	default:
		return nil, nil, "", nil, errors.Newf("unknown storage backend: %q", cfg.Storage.Backend)
	}
}

// sqlitePath is the SQLite file a node opens: the one asked for, else the
// configured one. Neither is no file, and none is opened.
func sqlitePath(dbPath string) (string, error) {
	if dbPath != "" {
		return dbPath, nil
	}
	path, err := config.GetDatabasePath()
	if err != nil {
		return "", errors.Wrapf(err, "failed to get database path")
	}
	if path == "" {
		return "", errors.New("storage.sqlite.path is not said, and no --db-path or DB_PATH names a file: no store is opened on a guess")
	}
	return path, nil
}

// 「[Opus 5.5] nameTheNode settles what the node and its default namespace are called」
// 「[Opus 5.5] (ADR-061, ADR-026), before any store is opened under the default's name.」
func nameTheNode(cfg *config.Config, store nodedid.IdentityStore) error {
	_, err := nodedid.Named(store, cfg.Node.Name)
	return errors.Wrap(err, "the node is not named, so it does not start")
}
