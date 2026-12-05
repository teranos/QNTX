package server

// "we own errors, not sentry"
// "for QNTX, it would be a row in a table i say. and this table should be able to empty. like, tokens, or schedules"
// "dleeting is about i want errors to go"
//
// 「[Opus 5.5] Every Error the node answers with is counted here, one row per different」
// 「[Opus 5.5] error, and written to errors_kept every minute. Two Errors are the same error」
// 「[Opus 5.5] when they have the same code, or, without one, the same line of code said no.」
// 「[Opus 5.5] A row goes errorsKeptFor after it was last seen, or when ROOT deletes it.」

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	answering "github.com/teranos/QNTX/internal/answered"
	errors "github.com/teranos/sacred-error"
)

const (
	errorsKeptEvery = time.Minute
	// 「[Opus 5.5] errorsKeptFor is how long a row stays after it was last seen.」
	errorsKeptFor = 7 * 24 * time.Hour
	// 「[Opus 5.5] errorsHeld is how many different errors wait for the next write. Past it,」
	// 「[Opus 5.5] a new one is counted as missed, and the write says how many were.」
	errorsHeld = 4096
	// 「[Opus 5.5] errorsListed is how many rows one read answers, the latest first.」
	errorsListed = 500
	errorsPath   = "/api/errors"
)

// 「[Opus 5.5] keptTime sorts as time does, so last_seen compares as text.」
const keptTime = "2006-01-02T15:04:05.000000000Z"

// 「[Opus 5.5] keptHour is the UTC hour an error was seen in, as the page's sparklines key one.」
const keptHour = "2006-01-02T15"

// 「[Opus 5.5] errorSeen is one different error since the last write.」
type errorSeen struct {
	made        errors.Error
	count       int
	first, last time.Time
	hours       map[string]int
}

// 「[Opus 5.5] errorLedger is what was seen since the last write.」
type errorLedger struct {
	mu     sync.Mutex
	now    func() time.Time
	seen   map[string]*errorSeen
	missed int
}

func newErrorLedger(now func() time.Time) *errorLedger {
	return &errorLedger{now: now, seen: map[string]*errorSeen{}}
}

// 「[Opus 5.5] sameError is the key of the error made is: its code, or, without one, who」
// 「[Opus 5.5] made it and the line of code that said no. Without a line, where it happened.」
func sameError(made errors.Error, where string) string {
	var said string
	switch code, coded := made.Code(); {
	case coded:
		said = "code\x00" + code.Domain + "\x00" + code.Reason
	case where != "":
		said = "line\x00" + made.Source() + "\x00" + where
	default:
		said = "surface\x00" + made.Source() + "\x00" + made.Context().Surface
	}
	sum := sha256.Sum256([]byte(said))
	return hex.EncodeToString(sum[:])
}

func (l *errorLedger) count(made errors.Error, where string) {
	key := sameError(made, where)
	l.mu.Lock()
	defer l.mu.Unlock()
	// 「[Opus 5.5] The time is taken under the lock, so a later one is never written before an earlier.」
	now := l.now()
	seen, held := l.seen[key]
	if !held {
		if len(l.seen) >= errorsHeld {
			l.missed++
			return
		}
		seen = &errorSeen{first: now, hours: map[string]int{}}
		l.seen[key] = seen
	}
	seen.made, seen.last = made, now
	seen.count++
	seen.hours[now.UTC().Format(keptHour)]++
}

// 「[Opus 5.5] take hands over what was seen, and how many were missed, since the last take.」
func (l *errorLedger) take() (map[string]*errorSeen, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	taken, missed := l.seen, l.missed
	l.seen, l.missed = map[string]*errorSeen{}, 0
	return taken, missed
}

// 「[Opus 5.5] forget drops what waits to be written of one error, or of all with no key: a」
// 「[Opus 5.5] deleted row is not written again by what was seen before it was deleted.」
func (l *errorLedger) forget(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if key == "" {
		l.seen = map[string]*errorSeen{}
		return
	}
	delete(l.seen, key)
}

// 「[Opus 5.5] giveBack puts back what a write did not keep. What was seen since is added to it.」
func (l *errorLedger) giveBack(taken map[string]*errorSeen) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, back := range taken {
		since, held := l.seen[key]
		if !held {
			if len(l.seen) >= errorsHeld {
				l.missed += back.count
				continue
			}
			l.seen[key] = back
			continue
		}
		since.count += back.count
		since.first = back.first
		for hour, n := range back.hours {
			since.hours[hour] += n
		}
	}
}

// 「[Opus 5.5] keepErrors starts counting every Error the node answers with, and writes the」
// 「[Opus 5.5] count every errorsKeptEvery. The last write is flushErrors', as the node stops.」
func (s *QNTXServer) keepErrors() {
	if s.nodeDB == nil {
		return
	}
	if s.errorsSeen == nil {
		s.errorsSeen = newErrorLedger(time.Now)
	}
	answering.KeepWith(s.errorsSeen.count)
	s.wg.Go("errors.kept", func() {
		ticker := time.NewTicker(errorsKeptEvery)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				s.writeErrorsOnce(s.ctx)
			}
		}
	})
}

// 「[Opus 5.5] flushErrors is the last write, as the node stops.」
func (s *QNTXServer) flushErrors() {
	if s.nodeDB == nil || s.errorsSeen == nil {
		return
	}
	answering.KeepWith(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.writeErrorsOnce(ctx)
}

// 「[Opus 5.5] writeErrorsOnce writes what was seen, and takes away what was last seen」
// 「[Opus 5.5] errorsKeptFor ago. What did not write is given back for the next one.」
func (s *QNTXServer) writeErrorsOnce(ctx context.Context) {
	s.errorsWrite.Lock()
	defer s.errorsWrite.Unlock()
	taken, missed := s.errorsSeen.take()
	if missed > 0 {
		// 「[Opus 5.5] Warn, not Error: an Error here would be one more for a ledger that is full.」
		s.logger.Named("errors").Warnw("Different errors past what one write holds were not kept", "missed", missed, "held", errorsHeld)
	}
	if err := writeErrors(ctx, s.nodeDB, taken); err != nil {
		s.errorsSeen.giveBack(taken)
		s.logger.Named("errors").Warnw("The errors the node answered with were not written to errors_kept", "errors", len(taken), "error", err)
		return
	}
	before := s.errorsSeen.now().Add(-errorsKeptFor).UTC()
	gone := before.Format(keptTime)
	if _, err := s.nodeDB.ExecContext(ctx, `DELETE FROM errors_kept WHERE last_seen < ?`, gone); err != nil {
		s.logger.Named("errors").Warnw("Errors last seen before "+gone+" were not taken away", "error", err)
	}
	// 「[Opus 5.5] An hour goes errorsKeptFor after it, and with the error it counted.」
	if _, err := s.nodeDB.ExecContext(ctx,
		`DELETE FROM errors_kept_hours WHERE hour < ? OR key NOT IN (SELECT key FROM errors_kept)`, before.Format(keptHour)); err != nil {
		s.logger.Named("errors").Warnw("Hours of errors that have gone were not taken away", "error", err)
	}
}

// 「[Opus 5.5] writeErrors adds what was seen to each row: its count, its last time, and」
// 「[Opus 5.5] its latest Error. A row's first time is when it was first written.」
func writeErrors(ctx context.Context, db *sql.DB, taken map[string]*errorSeen) error {
	if len(taken) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errors.Wrapf(err, "failed to begin writing %d errors to errors_kept", len(taken))
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO errors_kept (key, error, count, first_seen, last_seen)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET
			error     = excluded.error,
			count     = errors_kept.count + excluded.count,
			last_seen = excluded.last_seen`)
	if err != nil {
		return errors.Wrap(err, "failed to prepare the errors_kept upsert")
	}
	defer stmt.Close()
	hours, err := tx.PrepareContext(ctx, `
		INSERT INTO errors_kept_hours (key, hour, count)
		VALUES (?, ?, ?)
		ON CONFLICT (key, hour) DO UPDATE SET count = errors_kept_hours.count + excluded.count`)
	if err != nil {
		return errors.Wrap(err, "failed to prepare the errors_kept_hours upsert")
	}
	defer hours.Close()
	for key, seen := range taken {
		for hour, n := range seen.hours {
			if _, err := hours.ExecContext(ctx, key, hour, n); err != nil {
				return errors.Wrapf(err, "failed to count error %s in hour %s", seen.made.ID(), hour)
			}
		}
		said, err := json.Marshal(seen.made)
		if err != nil {
			return errors.Wrapf(err, "error %s did not marshal", seen.made.ID())
		}
		if _, err := stmt.ExecContext(ctx, key, string(said), seen.count,
			seen.first.UTC().Format(keptTime), seen.last.UTC().Format(keptTime)); err != nil {
			return errors.Wrapf(err, "failed to write error %s to errors_kept", seen.made.ID())
		}
	}
	return errors.Wrapf(tx.Commit(), "failed to commit %d errors to errors_kept", len(taken))
}

// 「[Opus 5.5] errorKept is one row as it is read.」
type errorKept struct {
	Key       string          `json:"key"`
	Count     int             `json:"count"`
	FirstSeen string          `json:"first_seen"`
	LastSeen  string          `json:"last_seen"`
	Error     json.RawMessage `json:"error"`
	// 「[Opus 5.5] Hours is how often it was seen in each UTC hour it was, keyed as keptHour.」
	Hours map[string]int `json:"hours"`
}

// 「[Opus 5.5] HandleErrors answers /api/errors: GET reads the rows, the latest first;」
// 「[Opus 5.5] DELETE empties the table. /api/errors/{key} DELETE takes one row away.」
func (s *QNTXServer) HandleErrors(w http.ResponseWriter, r *http.Request) {
	if s.nodeDB == nil {
		writeError(w, http.StatusServiceUnavailable, "this node keeps no errors: it has no database of its own")
		return
	}
	key := strings.Trim(strings.TrimPrefix(r.URL.Path, errorsPath), "/")
	switch {
	case r.Method == http.MethodGet && key == "":
		s.listErrors(w, r)
	case r.Method == http.MethodDelete:
		s.deleteErrors(w, r, key)
	default:
		writeError(w, http.StatusMethodNotAllowed, errorsPath+" answers GET and DELETE, and "+errorsPath+"/{key} answers DELETE")
	}
}

func (s *QNTXServer) listErrors(w http.ResponseWriter, r *http.Request) {
	rows, err := s.nodeDB.QueryContext(r.Context(),
		`SELECT key, count, first_seen, last_seen, error FROM errors_kept ORDER BY last_seen DESC LIMIT ?`, errorsListed)
	if err != nil {
		writeWrappedError(w, s.logger, err, "failed to read errors_kept", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	kept := []errorKept{}
	for rows.Next() {
		var row errorKept
		var said string
		if err := rows.Scan(&row.Key, &row.Count, &row.FirstSeen, &row.LastSeen, &said); err != nil {
			writeWrappedError(w, s.logger, err, "failed to read a row of errors_kept", http.StatusInternalServerError)
			return
		}
		row.Error = json.RawMessage(said)
		row.Hours = map[string]int{}
		kept = append(kept, row)
	}
	if err := rows.Err(); err != nil {
		writeWrappedError(w, s.logger, err, "failed to read every row of errors_kept", http.StatusInternalServerError)
		return
	}
	if err := readHours(r.Context(), s.nodeDB, kept); err != nil {
		writeWrappedError(w, s.logger, err, "failed to read errors_kept_hours", http.StatusInternalServerError)
		return
	}
	respond(w, s.logger, http.StatusOK, map[string]any{"errors": kept, "count": len(kept)})
}

// 「[Opus 5.5] readHours fills in each row's hours.」
func readHours(ctx context.Context, db *sql.DB, kept []errorKept) (err error) {
	of := map[string]*errorKept{}
	for i := range kept {
		of[kept[i].Key] = &kept[i]
	}
	rows, err := db.QueryContext(ctx, `SELECT key, hour, count FROM errors_kept_hours`)
	if err != nil {
		return errors.Wrap(err, "failed to read errors_kept_hours")
	}
	defer func() {
		if closed := rows.Close(); err == nil && closed != nil {
			err = errors.Wrap(closed, "failed to close the read of errors_kept_hours")
		}
	}()
	for rows.Next() {
		var key, hour string
		var n int
		if err := rows.Scan(&key, &hour, &n); err != nil {
			return errors.Wrap(err, "failed to read an hour of errors_kept_hours")
		}
		if row, listed := of[key]; listed {
			row.Hours[hour] = n
		}
	}
	return errors.Wrap(rows.Err(), "failed to read every hour of errors_kept_hours")
}

func (s *QNTXServer) deleteErrors(w http.ResponseWriter, r *http.Request, key string) {
	// 「[Opus 5.5] Not while a write is taking or committing what was seen: it would put the row back.」
	s.errorsWrite.Lock()
	defer s.errorsWrite.Unlock()
	var gone sql.Result
	var err error
	if key == "" {
		gone, err = s.nodeDB.ExecContext(r.Context(), `DELETE FROM errors_kept`)
		if err == nil {
			_, err = s.nodeDB.ExecContext(r.Context(), `DELETE FROM errors_kept_hours`)
		}
	} else {
		gone, err = s.nodeDB.ExecContext(r.Context(), `DELETE FROM errors_kept WHERE key = ?`, key)
		if err == nil {
			_, err = s.nodeDB.ExecContext(r.Context(), `DELETE FROM errors_kept_hours WHERE key = ?`, key)
		}
	}
	if err != nil {
		writeWrappedError(w, s.logger, err, "failed to delete from errors_kept", http.StatusInternalServerError)
		return
	}
	if s.errorsSeen != nil {
		s.errorsSeen.forget(key)
	}
	n, err := gone.RowsAffected()
	if err != nil {
		writeWrappedError(w, s.logger, err, "failed to count what was deleted from errors_kept", http.StatusInternalServerError)
		return
	}
	if key != "" && n == 0 {
		writeError(w, http.StatusNotFound, "no error is kept under "+key)
		return
	}
	respond(w, s.logger, http.StatusOK, map[string]any{"deleted": n})
}
