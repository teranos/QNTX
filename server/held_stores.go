package server

import (
	"os"
	"sync"
	"time"

	"github.com/teranos/QNTX/server/subsystem"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] heldStore is a subsystem's own DuckDB as the node holds it: the subsystem reads and」
// 「[Opus 5.6] writes it, and the node, which opened it, closes it.」
type heldStore interface {
	subsystem.Held
	Close()
}

// 「[Opus 5.6] openStores is every one that is open, in the order they were.」
type openStores struct {
	mu   sync.Mutex
	open []namedStore
}

type namedStore struct {
	name, path string
	heldStore
}

// 「[Opus 5.6] holdStore opens the DuckDB of the subsystem that names it, and says how long that took」
// 「[Opus 5.6] and how much of a log there was to read back first.」
func (s *QNTXServer) holdStore(name, path string, migrations []subsystem.Migration) (subsystem.Held, error) {
	behind, err := logOf(path)
	if err != nil {
		return nil, err
	}
	began := time.Now()
	store, err := openHeld(path, migrations)
	if err != nil {
		return nil, err
	}
	s.logger.Infow("A subsystem's DuckDB is open", "store", name, "took_ms", time.Since(began).Milliseconds(), "log_bytes", behind)
	s.stores.mu.Lock()
	defer s.stores.mu.Unlock()
	s.stores.open = append(s.stores.open, namedStore{name: name, path: path, heldStore: store})
	return store, nil
}

// "make sure QNTX can boot under a minute"
//
// 「[Opus 5.6] closeStores writes what each DuckDB has in its log into the file, and closes it. Nobody」
// 「[Opus 5.6] did, and every start read the log back: on k (2026-12-24) 15 MB of it took 25 s of the」
// 「[Opus 5.6] 58 s a start took, where the same file without it is open in half a second.」
func (s *QNTXServer) closeStores() {
	s.stores.mu.Lock()
	defer s.stores.mu.Unlock()
	for _, store := range s.stores.open {
		began := time.Now()
		if _, err := store.Exec("CHECKPOINT"); err != nil {
			s.logger.Errorw("A subsystem's DuckDB kept its log; the next start reads it back", "store", store.name, "error", err)
		}
		store.Close()
		s.logger.Infow("A subsystem's DuckDB is closed", "store", store.name, "took_ms", time.Since(began).Milliseconds())
	}
	s.stores.open = nil
}

// 「[Opus 5.6] logOf is how large the log beside a DuckDB is, 0 for none.」
func logOf(path string) (int64, error) {
	held, err := os.Stat(path + ".wal")
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, errors.Wrapf(err, "the log of the DuckDB at %s", path)
	}
	return held.Size(), nil
}
