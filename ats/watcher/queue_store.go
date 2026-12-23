package watcher

import (
	"database/sql"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/internal/sqlclose"

	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/internal/db"
	errors "github.com/teranos/sacred-error"
)

// QueueEntry represents a single entry in the watcher execution queue.
type QueueEntry struct {
	ID              int64
	WatcherID       string
	AttestationJSON string
	Status          string // queued, running, completed, failed
	Reason          string // rate_limited, retry
	Attempt         int
	NotBefore       time.Time
	LastError       string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// QueueStats holds aggregate statistics about the execution queue.
type QueueStats struct {
	TotalQueued      int            `json:"total_queued"`
	PerWatcher       map[string]int `json:"per_watcher"`
	OldestAgeSeconds float64        `json:"oldest_age_seconds"`
}

// QueueStore manages the watcher_execution_queue table.
type QueueStore struct {
	db *sql.DB

	// "Software needs to be more lean, more based on what is actually happening."
	// 「[Opus 5.6] When the next row is due, so that nobody looks before it. What puts a row in or」
	// 「[Opus 5.6] back says so here, and counts itself: a look that was under way meanwhile does not」
	// 「[Opus 5.6] lay the queue to rest over it.」
	mu         sync.Mutex
	quietUntil time.Time
	put        uint64
}

// 「[Opus 5.6] queueLooksAnyway is how long the queue is left alone at most, for a row that came in」
// 「[Opus 5.6] by another way than this store.」
const queueLooksAnyway = time.Minute

// 「[Opus 5.6] dueAt says a row is due at t; the zero time is now.」
func (s *QueueStore) dueAt(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.put++
	if t.Before(s.quietUntil) {
		s.quietUntil = t
	}
}

// 「[Opus 5.6] quiet is whether nothing is due yet.」
func (s *QueueStore) quiet(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return now.Before(s.quietUntil)
}

// 「[Opus 5.6] rest leaves the queue alone until its next row is due, the rows of the watchers that」
// 「[Opus 5.6] wait aside.」
func (s *QueueStore) rest(now time.Time, waiting []string) error {
	s.mu.Lock()
	put := s.put
	s.mu.Unlock()
	aside, args := besides(waiting)
	var first sql.NullString
	if err := s.db.QueryRow(`SELECT MIN(not_before) FROM watcher_execution_queue WHERE status = 'queued'`+aside, args...).Scan(&first); err != nil {
		return errors.Wrap(err, "failed to read when the next queued run is due")
	}
	until := now.Add(queueLooksAnyway)
	if first.Valid {
		due, err := time.Parse(sqlTimeFormat, first.String)
		if err != nil {
			return errors.Wrapf(err, "when the next queued run is due does not read: %q", first.String)
		}
		if due.Before(until) {
			until = due
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.put == put {
		s.quietUntil = until
	}
	return nil
}

// 「[Opus 5.6] besides is the words that leave out the rows of these watchers, and their arguments.」
func besides(watcherIDs []string) (string, []any) {
	if len(watcherIDs) == 0 {
		return "", nil
	}
	args := make([]any, len(watcherIDs))
	for i, id := range watcherIDs {
		args[i] = id
	}
	return " AND watcher_id NOT IN (?" + strings.Repeat(", ?", len(watcherIDs)-1) + ")", args
}

// NewQueueStore creates a new QueueStore.
func NewQueueStore(db *sql.DB) *QueueStore {
	return &QueueStore{db: db}
}

// Enqueue inserts a new entry into the execution queue.
func (s *QueueStore) Enqueue(entry *QueueEntry) error {
	now := time.Now().UTC().Format(sqlTimeFormat)
	notBefore := entry.NotBefore.UTC().Format(sqlTimeFormat)

	_, err := s.db.Exec(`
		INSERT INTO watcher_execution_queue (watcher_id, attestation_json, status, reason, attempt, not_before, last_error, created_at, updated_at)
		VALUES (?, ?, 'queued', ?, ?, ?, ?, ?, ?)`,
		entry.WatcherID, entry.AttestationJSON, entry.Reason, entry.Attempt, notBefore, entry.LastError, now, now)
	if err != nil {
		return errors.Wrapf(err, "failed to enqueue execution for watcher %s", entry.WatcherID)
	}
	s.dueAt(entry.NotBefore)
	return nil
}

// DequeueRoundRobin atomically claims up to one entry per watcher where status='queued'
// and not_before <= now. Returns the claimed entries (status set to 'running').
// 「[Opus 5.6] The rows of the watchers named waiting are left where they are.」
//
// 「[Opus 5.6] The search is made before the write lock is taken, and with nothing due the lock is」
// 「[Opus 5.6] not taken: on k, 2026-12-23, it was held for up to 11 s while the disk was read, and」
// 「[Opus 5.6] every attestation waited behind it. A row is claimed only while it is still queued.」
func (s *QueueStore) DequeueRoundRobin(now time.Time, limit int, waiting ...string) (claimed []*QueueEntry, err error) {
	nowStr := now.UTC().Format(sqlTimeFormat)

	entries, err := s.dequeueCandidates(nowStr, limit, waiting)
	if err != nil || len(entries) == 0 {
		return nil, err
	}

	// Use Exec to start an IMMEDIATE transaction so the write lock is acquired
	// upfront (with busy_timeout) rather than failing at UPDATE time with
	// "database is locked" when another writer holds the lock.
	tx, err := s.db.Begin()
	if err != nil {
		return nil, errors.Wrap(err, "failed to begin dequeue transaction")
	}
	defer func() { err = db.Undone(err, tx) }()

	// Mark all selected entries as 'running'
	for _, e := range entries {
		marked, err := tx.Exec(`UPDATE watcher_execution_queue SET status = 'running', updated_at = ? WHERE id = ? AND status = 'queued'`,
			nowStr, e.ID)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to mark entry %d as running", e.ID)
		}
		n, err := marked.RowsAffected()
		if err != nil {
			return nil, errors.Wrapf(err, "whether entry %d was marked as running is not known", e.ID)
		}
		if n == 0 {
			continue
		}
		e.Status = "running"
		claimed = append(claimed, e)
	}

	if err := tx.Commit(); err != nil {
		return nil, errors.Wrap(err, "failed to commit dequeue transaction")
	}

	return claimed, nil
}

// dequeueCandidates selects the MIN(id) per watcher_id where status='queued'
// and not_before <= now — round-robin fairness, one entry per watcher per
// drain cycle. Reads in its own scope so the rows are closed before the
// status updates that follow, which need the connection they would hold.
func (s *QueueStore) dequeueCandidates(nowStr string, limit int, waiting []string) (_ []*QueueEntry, err error) {
	aside, args := besides(waiting)
	args = append(append([]any{nowStr}, args...), limit)
	rows, err := s.db.Query(`
		SELECT q.id, q.watcher_id, q.attestation_json, q.status, q.reason, q.attempt, q.not_before, q.last_error, q.created_at, q.updated_at
		FROM watcher_execution_queue q
		INNER JOIN (
			SELECT watcher_id, MIN(id) as min_id
			FROM watcher_execution_queue
			WHERE status = 'queued' AND not_before <= ?`+aside+`
			GROUP BY watcher_id
			LIMIT ?
		) sub ON q.id = sub.min_id
		ORDER BY q.id`, args...)
	if err != nil {
		return nil, errors.Wrap(err, "failed to query dequeue candidates")
	}
	defer func() { err = sqlclose.With(err, rows.Close(), "dequeue rows for DequeueRoundRobin") }()

	var entries []*QueueEntry
	for rows.Next() {
		e := &QueueEntry{}
		var lastError sql.NullString
		if err := rows.Scan(&e.ID, &e.WatcherID, &e.AttestationJSON, &e.Status, &e.Reason, &e.Attempt,
			storage.At(&e.NotBefore), &lastError, storage.At(&e.CreatedAt), storage.At(&e.UpdatedAt)); err != nil {
			return nil, errors.Wrap(err, "failed to scan dequeue entry")
		}
		if lastError.Valid {
			e.LastError = lastError.String
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Wrap(err, "error iterating dequeue rows")
	}
	return entries, nil
}

// 「[Opus 5.6] WaitedSince is the queued rows of a watcher made before since, the oldest first.」
func (s *QueueStore) WaitedSince(watcherID string, since time.Time, limit int) (_ []*QueueEntry, err error) {
	rows, err := s.db.Query(`
		SELECT id, watcher_id, attestation_json FROM watcher_execution_queue
		WHERE watcher_id = ? AND status = 'queued' AND created_at < ?
		ORDER BY id LIMIT ?`, watcherID, since.UTC().Format(sqlTimeFormat), limit)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read what waits for watcher %s", watcherID)
	}
	defer func() { err = sqlclose.With(err, rows.Close(), "rows for WaitedSince") }()
	var waited []*QueueEntry
	for rows.Next() {
		e := &QueueEntry{}
		if err := rows.Scan(&e.ID, &e.WatcherID, &e.AttestationJSON); err != nil {
			return nil, errors.Wrap(err, "failed to scan what waits")
		}
		waited = append(waited, e)
	}
	return waited, errors.Wrap(rows.Err(), "error iterating what waits")
}

// Complete marks a queue entry as completed.
func (s *QueueStore) Complete(id int64) error {
	now := time.Now().UTC().Format(sqlTimeFormat)
	_, err := s.db.Exec(`UPDATE watcher_execution_queue SET status = 'completed', updated_at = ? WHERE id = ?`, now, id)
	if err != nil {
		return errors.Wrapf(err, "failed to complete queue entry %d", id)
	}
	return nil
}

// Requeue resets a running entry back to queued with a new not_before.
// Used when a rate-limited entry can't execute yet — avoids creating a new row.
func (s *QueueStore) Requeue(id int64, notBefore time.Time) error {
	now := time.Now().UTC().Format(sqlTimeFormat)
	nb := notBefore.UTC().Format(sqlTimeFormat)
	_, err := s.db.Exec(`UPDATE watcher_execution_queue SET status = 'queued', not_before = ?, updated_at = ? WHERE id = ?`, nb, now, id)
	if err != nil {
		return errors.Wrapf(err, "failed to requeue entry %d", id)
	}
	s.dueAt(notBefore)
	return nil
}

// Fail marks a queue entry as failed with an error message.
func (s *QueueStore) Fail(id int64, errMsg string) error {
	now := time.Now().UTC().Format(sqlTimeFormat)
	_, err := s.db.Exec(`UPDATE watcher_execution_queue SET status = 'failed', last_error = ?, updated_at = ? WHERE id = ?`, errMsg, now, id)
	if err != nil {
		return errors.Wrapf(err, "failed to fail queue entry %d", id)
	}
	return nil
}

// RequeueOrphans resets any entries with status='running' back to 'queued'.
// Called on startup (crash recovery) and during graceful shutdown.
func (s *QueueStore) RequeueOrphans() (int64, error) {
	now := time.Now().UTC().Format(sqlTimeFormat)
	result, err := s.db.Exec(`UPDATE watcher_execution_queue SET status = 'queued', updated_at = ? WHERE status = 'running'`, now)
	if err != nil {
		return 0, errors.Wrap(err, "failed to requeue orphaned entries")
	}
	s.dueAt(time.Time{})
	return result.RowsAffected()
}

// Stats returns aggregate statistics about the queue.
func (s *QueueStore) Stats() (_ *QueueStats, err error) {
	stats := &QueueStats{
		PerWatcher: make(map[string]int),
	}

	// Per-watcher counts
	rows, err := s.db.Query(`SELECT watcher_id, COUNT(*) FROM watcher_execution_queue WHERE status = 'queued' GROUP BY watcher_id`)
	if err != nil {
		return nil, errors.Wrap(err, "failed to query queue stats")
	}
	defer func() { err = sqlclose.With(err, rows.Close(), "rows for Stats") }()

	for rows.Next() {
		var watcherID string
		var count int
		if err := rows.Scan(&watcherID, &count); err != nil {
			return nil, errors.Wrap(err, "failed to scan queue stats row")
		}
		stats.PerWatcher[watcherID] = count
		stats.TotalQueued += count
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Wrap(err, "error iterating queue stats rows")
	}

	// Oldest entry age
	var oldestCreatedAt sql.NullString
	err = s.db.QueryRow(`SELECT MIN(created_at) FROM watcher_execution_queue WHERE status = 'queued'`).Scan(&oldestCreatedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, errors.Wrap(err, "failed to query oldest queue entry")
	}
	if oldestCreatedAt.Valid {
		t, err := time.Parse(time.RFC3339Nano, oldestCreatedAt.String)
		if err == nil {
			stats.OldestAgeSeconds = time.Since(t).Seconds()
		}
	}

	return stats, nil
}

// sqlTimeFormat is fixed-width, so string comparison matches time order.
// time.RFC3339Nano strips trailing zeros, which sorts ".5Z" after ".53Z" —
// the later timestamp compares as smaller and the row is never selected.
const sqlTimeFormat = "2006-01-02T15:04:05.000000000Z07:00"

// PurgeCompleted deletes completed and failed entries older than the given duration.
func (s *QueueStore) PurgeCompleted(olderThan time.Duration) (int64, error) {
	cutoff := time.Now().Add(-olderThan).UTC().Format(sqlTimeFormat)
	result, err := s.db.Exec(`DELETE FROM watcher_execution_queue WHERE status IN ('completed', 'failed') AND updated_at <= ?`, cutoff)
	if err != nil {
		return 0, errors.Wrap(err, "failed to purge completed queue entries")
	}
	return result.RowsAffected()
}

// PruneExcess deletes the oldest queued entries for a watcher, keeping only the
// newest `keep` entries. Returns the number of deleted rows.
func (s *QueueStore) PruneExcess(watcherID string, keep int) (int64, error) {
	result, err := s.db.Exec(`
		DELETE FROM watcher_execution_queue
		WHERE watcher_id = ? AND status = 'queued'
		  AND id NOT IN (
		    SELECT id FROM watcher_execution_queue
		    WHERE watcher_id = ? AND status = 'queued'
		    ORDER BY id DESC LIMIT ?
		  )`, watcherID, watcherID, keep)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to prune excess queue entries for watcher %s", watcherID)
	}
	return result.RowsAffected()
}

// PurgeForWatcher removes all queued entries for a specific watcher.
func (s *QueueStore) PurgeForWatcher(watcherID string) (int64, error) {
	result, err := s.db.Exec(`DELETE FROM watcher_execution_queue WHERE watcher_id = ? AND status = 'queued'`, watcherID)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to purge queue entries for watcher %s", watcherID)
	}
	return result.RowsAffected()
}
