//go:build cgo && !quickdev

package storage

import (
	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/storage/sqlitecgo"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// NewStore returns a Rust-backed attestation store with Go domain logic (signing, observers).
func NewStore(dbPath string, logger *zap.SugaredLogger, namespace string) (ats.AttestationStore, error) {
	var rustStore *sqlitecgo.RustStore
	var err error
	if dbPath == ":memory:" {
		rustStore, err = sqlitecgo.NewMemoryStore()
	} else {
		rustStore, err = sqlitecgo.NewFileStore(dbPath)
	}
	if err != nil {
		return nil, errors.Wrapf(err, "failed to open Rust storage at %s", dbPath)
	}
	return &RustBackedStore{rust: rustStore, log: logger, namespace: namespace}, nil
}

// NewStoreFromRust wraps a pre-created RustStore with Go domain logic.
// Used when the RustStore is shared with the database/sql driver.
func NewStoreFromRust(rustStore *sqlitecgo.RustStore, logger *zap.SugaredLogger, namespace string) (ats.AttestationStore, error) {
	return &RustBackedStore{rust: rustStore, log: logger, namespace: namespace}, nil
}
