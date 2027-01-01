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
	"strconv"
	"strings"
	"sync"
	"time"

	answering "github.com/teranos/QNTX/internal/answered"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/logger"
	errors "github.com/teranos/sacred-error"
)

const (
	errorsKeptEvery = time.Minute
	// 「[Opus 5.5] errorsKeptFor is how long a row stays after it was last seen.」
	errorsKeptFor = 7 * 24 * time.Hour
	// 「[Opus 5.5] errorsHeld is how many different errors wait for the next write. Past it,」
	// 「[Opus 5.5] a new one is counted as missed, and the write says how many were.」
	errorsHeld = 4096
	// "right, so another issue is that the island actually took down observability for the rest"
	// 「[Opus 5.5] errorsHeldBySender is how many of those one sender's errors may be: past it,」
	// 「[Opus 5.5] a new one of that sender is missed, and every other sender's still held.」
	errorsHeldBySender = errorsHeld / 8
	// 「[Opus 5.5] errorsListed is how many rows one read answers, the latest first.」
	errorsListed = 500
	errorsPath   = "/api/errors"
)

// 「[Opus 5.5] keptTime sorts as time does, so last_seen compares as text.」
const keptTime = "2006-01-02T15:04:05.000000000Z"

// 「[Opus 5.5] errorDay is a UTC day as errors_kept_days keys it, the same as errors_to_sentry's day.」
const errorDay = "2006-01-02"

// 「[Opus 5.5] errorSeen is one different error since the last write.」
type errorSeen struct {
	made errors.Error
	// 「[Opus 5.6] where is the line of code it is keyed by: it goes with the error to the node that keeps it.」
	where       string
	count       int
	first, last time.Time
	// "With rows of most frequently firing errors"
	// 「[Opus 5.5] days is count by the UTC day each was seen on, so a write that spans midnight splits it truly.」
	days map[string]int
	// 「[Opus 5.6] ids is each id it was shown under, and when (errors_shown.go).」
	ids       map[string]time.Time
	idsMissed int
	// 「[Claude] by is what the binary that sent it to ix/sentry last said of itself; zero for the node's own.」
	by errors.Sender
}

// 「[Opus 5.5] errorLedger is what was seen since the last write.」
type errorLedger struct {
	mu     sync.Mutex
	now    func() time.Time
	seen   map[string]*errorSeen
	missed int
	// 「[Opus 5.5] held is how many different errors of each sender wait, by its source.」
	held map[string]int
}

func newErrorLedger(now func() time.Time) *errorLedger {
	return &errorLedger{now: now, seen: map[string]*errorSeen{}, held: map[string]int{}}
}

// "The right thing is making the error immediately obvious to solve and not require deep investigation and for the error's to not lie"
// 「[Opus 5.5] sameError is the key of a row: everything the error says. Two errors that say anything」
// 「[Opus 5.5] different are two rows, and one said again is counted on its own row.」
func sameError(made errors.Error, where string) string {
	code, _ := made.Code()
	// 「[Opus 5.5] Each field is said with its length first, so no field's words can stand for two.」
	var said strings.Builder
	for _, field := range []string{made.Source(), made.Context().Surface, where,
		code.Domain, code.Reason, made.Title(), made.Why()} {
		said.WriteString(strconv.Itoa(len(field)) + ":" + field)
	}
	sum := sha256.Sum256([]byte(said.String()))
	return hex.EncodeToString(sum[:])
}

func (l *errorLedger) count(made errors.Error, where string) { l.countBy(made, where, errors.Sender{}) }

// 「[Claude] countBy counts an Error another binary sent, with what that binary says of itself.」
func (l *errorLedger) countBy(made errors.Error, where string, by errors.Sender) {
	l.countPassed(made, where, by, passedOn{Count: 1, Where: where})
}

// 「[Opus 5.6] countPassed counts an Error another node passed on, as often as it was seen there, on the day」
// 「[Opus 5.6] it was last seen (errors_passed_on.go).」
func (l *errorLedger) countPassed(made errors.Error, where string, by errors.Sender, passed passedOn) {
	key := sameError(made, where)
	l.mu.Lock()
	defer l.mu.Unlock()
	// 「[Opus 5.5] The time is taken under the lock, so a later one is never written before an earlier.」
	passed = passed.asOf(l.now())
	seen, held := l.seen[key]
	if !held {
		if len(l.seen) >= errorsHeld || l.held[made.Source()] >= errorsHeldBySender {
			l.missed++
			return
		}
		seen = &errorSeen{first: passed.First, where: where, days: map[string]int{}}
		l.seen[key] = seen
		l.held[made.Source()]++
	}
	if passed.First.Before(seen.first) {
		seen.first = passed.First
	}
	if !passed.Last.Before(seen.last) {
		seen.made, seen.last, seen.by = made, passed.Last, by
	}
	seen.count += passed.Count
	for id, at := range passed.IDs {
		// 「[Opus 5.6] Never later than it was last seen: a time to come would keep the id for ever.」
		if at.After(passed.Last) {
			at = passed.Last
		}
		seen.shownAs(at, id)
	}
	seen.shownAs(passed.Last, made.ID())
	if seen.days == nil {
		seen.days = map[string]int{}
	}
	seen.days[passed.Last.UTC().Format(errorDay)] += passed.Count
}

// 「[Opus 5.5] take hands over what was seen, and how many were missed, since the last take.」
func (l *errorLedger) take() (map[string]*errorSeen, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	taken, missed := l.seen, l.missed
	l.seen, l.missed, l.held = map[string]*errorSeen{}, 0, map[string]int{}
	return taken, missed
}

// 「[Opus 5.5] forget drops what waits to be written of one error, or of all with no key: a」
// 「[Opus 5.5] deleted row is not written again by what was seen before it was deleted.」
func (l *errorLedger) forget(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if key == "" {
		l.seen, l.held = map[string]*errorSeen{}, map[string]int{}
		return
	}
	if seen, held := l.seen[key]; held {
		l.held[seen.made.Source()]--
		delete(l.seen, key)
	}
}

// 「[Opus 5.5] giveBack puts back what a write did not keep. What was seen since is added to it.」
func (l *errorLedger) giveBack(taken map[string]*errorSeen) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, back := range taken {
		since, held := l.seen[key]
		if !held {
			if len(l.seen) >= errorsHeld || l.held[back.made.Source()] >= errorsHeldBySender {
				l.missed += back.count
				continue
			}
			l.seen[key] = back
			l.held[back.made.Source()]++
			continue
		}
		since.count += back.count
		for id, at := range back.ids {
			since.shownAs(at, id)
		}
		since.idsMissed += back.idsMissed
		// 「[Opus 5.6] What came since may be older, where a node passed it on.」
		if back.first.Before(since.first) {
			since.first = back.first
		}
		if back.last.After(since.last) {
			since.made, since.last, since.by = back.made, back.last, back.by
		}
		for day, n := range back.days {
			since.days[day] += n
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
				s.passErrorsOn(s.ctx)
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
	s.passErrorsOn(ctx)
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
	for _, seen := range taken {
		if seen.idsMissed > 0 {
			s.logger.Named("errors").Warnw("An error was shown under more ids than one write holds", "title", seen.made.Title(), "missed", seen.idsMissed, "held", errorIDsHeld)
		}
	}
	// 「[Opus 5.5] What the node knows of Sentry refusing, kept where a write of it failed before.」
	logger.KeepRefusal()
	// 「[Opus 5.6] What a node passed on since is written already, and is offered with the rest.」
	for key, seen := range s.errorsTakenIn {
		if _, here := taken[key]; !here {
			taken[key] = seen
		}
	}
	s.errorsTakenIn = nil
	// "so everything goes to QNTX, we make nice errors to send to Sentry"
	// 「[Opus 5.6] The node that keeps them does, and no other: one whose errors go on sends Sentry none.」
	if logger.SentryRunning() && !s.passesErrorsOn() {
		s.offerToSentry(ctx, taken, shownBy)
	}
	gone := s.errorsSeen.now().Add(-errorsKeptFor).UTC()
	if _, err := s.nodeDB.ExecContext(ctx, `DELETE FROM errors_kept WHERE last_seen < ?`, gone.Format(keptTime)); err != nil {
		s.logger.Named("errors").Warnw("Errors last seen before "+gone.Format(keptTime)+" were not taken away", "error", err)
	}
	s.forgetTakenIn(ctx, gone)
	// 「[Opus 5.5] A day goes with its error, and a day older than errorsKeptFor goes on its own.」
	if _, err := s.nodeDB.ExecContext(ctx,
		`DELETE FROM errors_kept_days WHERE day < ? OR key NOT IN (SELECT key FROM errors_kept)`, gone.Format(errorDay)); err != nil {
		s.logger.Named("errors").Warnw("Days of errors before "+gone.Format(errorDay)+" were not taken away", "error", err)
	}
	// 「[Opus 5.6] An id goes with its error, and one shown longer ago than errorsKeptFor goes on its own.」
	if _, err := s.nodeDB.ExecContext(ctx,
		`DELETE FROM errors_kept_ids WHERE at < ? OR key NOT IN (SELECT key FROM errors_kept)`, gone.Format(keptTime)); err != nil {
		s.logger.Named("errors").Warnw("Ids of errors shown before "+gone.Format(keptTime)+" were not taken away", "error", err)
	}
}

// 「[Opus 5.5] writeErrors adds what was seen to each row: its count, its last time, and」
// 「[Opus 5.5] its latest Error.」
// 「[Opus 5.6] One passed on may be older than the row, so a row's times are its earliest and its latest.」
func writeErrors(ctx context.Context, db *sql.DB, taken map[string]*errorSeen) error {
	if len(taken) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errors.Wrapf(err, "failed to begin writing %d errors to errors_kept", len(taken))
	}
	defer tx.Rollback()
	if err := writeErrorsIn(ctx, tx, taken); err != nil {
		return err
	}
	return errors.Wrapf(tx.Commit(), "failed to commit %d errors to errors_kept", len(taken))
}

// 「[Opus 5.6] writeErrorsIn is writeErrors in a write that holds something else too.」
func writeErrorsIn(ctx context.Context, tx *sql.Tx, taken map[string]*errorSeen) error {
	const later = `excluded.last_seen >= errors_kept.last_seen`
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO errors_kept (key, error, said_at, count, first_seen, last_seen, sender_environment, sender_release, sender_server_name)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET
			error              = CASE WHEN `+later+` THEN excluded.error ELSE errors_kept.error END,
			said_at            = excluded.said_at,
			count              = errors_kept.count + excluded.count,
			first_seen         = MIN(errors_kept.first_seen, excluded.first_seen),
			last_seen          = MAX(errors_kept.last_seen, excluded.last_seen),
			sender_environment = CASE WHEN `+later+` THEN excluded.sender_environment ELSE errors_kept.sender_environment END,
			sender_release     = CASE WHEN `+later+` THEN excluded.sender_release ELSE errors_kept.sender_release END,
			sender_server_name = CASE WHEN `+later+` THEN excluded.sender_server_name ELSE errors_kept.sender_server_name END`)
	if err != nil {
		return errors.Wrap(err, "failed to prepare the errors_kept upsert")
	}
	defer stmt.Close()
	daily, err := tx.PrepareContext(ctx, `
		INSERT INTO errors_kept_days (key, day, count) VALUES (?, ?, ?)
		ON CONFLICT (key, day) DO UPDATE SET count = errors_kept_days.count + excluded.count`)
	if err != nil {
		return errors.Wrap(err, "failed to prepare the errors_kept_days upsert")
	}
	defer daily.Close()
	for key, seen := range taken {
		said, err := json.Marshal(seen.made)
		if err != nil {
			return errors.Wrapf(err, "error %s did not marshal", seen.made.ID())
		}
		if _, err := stmt.ExecContext(ctx, key, string(said), seen.where, seen.count,
			seen.first.UTC().Format(keptTime), seen.last.UTC().Format(keptTime),
			seen.by.Environment, seen.by.Release, seen.by.ServerName); err != nil {
			return errors.Wrapf(err, "failed to write error %s to errors_kept", seen.made.ID())
		}
		if err := writeIDsIn(ctx, tx, key, seen); err != nil {
			return err
		}
		for day, n := range seen.days {
			if _, err := daily.ExecContext(ctx, key, day, n); err != nil {
				return errors.Wrapf(err, "failed to write error %s's %s to errors_kept_days", seen.made.ID(), day)
			}
		}
	}
	return nil
}

// 「[Opus 5.5] errorKept is one row as it is read.」
type errorKept struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
	// "With rows of most frequently firing errors"
	// 「[Opus 5.5] Today is how often it fired on the UTC day the read was made, as written: up to a minute behind.」
	Today     int             `json:"today"`
	FirstSeen string          `json:"first_seen"`
	LastSeen  string          `json:"last_seen"`
	Error     json.RawMessage `json:"error"`
	// 「[Fable 5.2] Project is the Sentry project an error of its source goes to; none where the node does not know it.」
	Project string `json:"project,omitempty"`
	// "No matter what like node you address."
	// 「[Opus 5.6] Server is where it was last seen, as its sender says it; none for this node's own.」
	Server string `json:"server,omitempty"`
}

// 「[Opus 5.5] HandleErrors answers /api/errors: GET reads the rows, the latest first;」
// 「[Opus 5.5] DELETE empties the table. /api/errors/{key} DELETE takes one row away.」
// 「[Opus 5.6] /api/errors/{id} GET is the error that was shown under id (errors_shown.go).」
func (s *QNTXServer) HandleErrors(w http.ResponseWriter, r *http.Request) {
	if s.nodeDB == nil {
		writeError(w, http.StatusServiceUnavailable, governance.Say("this-node-keeps-no-errors-it-has"))
		return
	}
	key := strings.Trim(strings.TrimPrefix(r.URL.Path, errorsPath), "/")
	if r.Method == http.MethodGet && key != "" {
		s.readShown(w, r, key)
		return
	}
	if s.readWhereErrorsAreKept(w, r, errorsPath) {
		return
	}
	switch {
	case r.Method == http.MethodGet && key == "":
		s.listErrors(w, r)
	case r.Method == http.MethodDelete:
		s.deleteErrors(w, r, key)
	default:
		writeError(w, http.StatusMethodNotAllowed, governance.Say("answers-get-and-delete-and-key-answers", "errors-path", errorsPath))
	}
}

func (s *QNTXServer) listErrors(w http.ResponseWriter, r *http.Request) {
	now := time.Now
	if s.errorsSeen != nil {
		now = s.errorsSeen.now
	}
	today := now().UTC().Format(errorDay)
	rows, err := s.nodeDB.QueryContext(r.Context(), `
		SELECT k.key, k.count, COALESCE(d.count, 0), k.first_seen, k.last_seen, k.error, k.sender_server_name
		FROM errors_kept k LEFT JOIN errors_kept_days d ON d.key = k.key AND d.day = ?
		ORDER BY k.last_seen DESC LIMIT ?`, today, errorsListed)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-read-errors-kept"), http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	kept := []errorKept{}
	for rows.Next() {
		var row errorKept
		var said string
		if err := rows.Scan(&row.Key, &row.Count, &row.Today, &row.FirstSeen, &row.LastSeen, &said, &row.Server); err != nil {
			writeWrappedError(w, s.logger, err, governance.Say("failed-to-read-a-row-of-errors"), http.StatusInternalServerError)
			return
		}
		row.Error = json.RawMessage(said)
		// "The Error has one definition for every language"
		// 「[Opus 5.5] Its source as the Error says it, in either shape: error.proto's says it in its chain.」
		row.Project = s.projectOfKept(row.Error)
		kept = append(kept, row)
	}
	if err := rows.Err(); err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-read-every-row-of-errors"), http.StatusInternalServerError)
		return
	}
	ladder, err := s.ladder(r.Context(), time.Now())
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-read-where-the-month-stands"), http.StatusInternalServerError)
		return
	}
	respond(w, s.logger, http.StatusOK, map[string]any{"errors": kept, "count": len(kept), "day": today, "sentry": ladder})
}

// 「[Opus 5.6] projectOfKept is the Sentry project a kept Error goes to, and none for one that does not read.」
func (s *QNTXServer) projectOfKept(kept json.RawMessage) string {
	var from errors.Error
	if err := json.Unmarshal(kept, &from); err != nil {
		s.logger.Named("errors").Warnw("A kept error does not read as an Error", "kept", string(kept), "error", err)
		return ""
	}
	return s.projectOf(from.Source())
}

func (s *QNTXServer) deleteErrors(w http.ResponseWriter, r *http.Request, key string) {
	// 「[Opus 5.5] Not while a write is taking or committing what was seen: it would put the row back.」
	s.errorsWrite.Lock()
	defer s.errorsWrite.Unlock()
	// 「[Opus 5.5] An error and its days go together or not at all, and what waits to be written is forgotten」
	// 「[Opus 5.5] only once they went: a delete that fails half way would leave a day counting on a new row.」
	n, err := func() (int64, error) {
		tx, err := s.nodeDB.BeginTx(r.Context(), nil)
		if err != nil {
			return 0, errors.Wrap(err, "failed to begin deleting from errors_kept")
		}
		defer tx.Rollback()
		kept, days, ids := `DELETE FROM errors_kept`, `DELETE FROM errors_kept_days`, `DELETE FROM errors_kept_ids`
		var args []any
		if key != "" {
			kept, days, ids, args = kept+` WHERE key = ?`, days+` WHERE key = ?`, ids+` WHERE key = ?`, []any{key}
		}
		gone, err := tx.ExecContext(r.Context(), kept, args...)
		if err != nil {
			return 0, errors.Wrap(err, "failed to delete from errors_kept")
		}
		if _, err := tx.ExecContext(r.Context(), days, args...); err != nil {
			return 0, errors.Wrap(err, "failed to delete from errors_kept_days")
		}
		if _, err := tx.ExecContext(r.Context(), ids, args...); err != nil {
			return 0, errors.Wrap(err, "failed to delete from errors_kept_ids")
		}
		n, err := gone.RowsAffected()
		if err != nil {
			return 0, errors.Wrap(err, "failed to count what was deleted from errors_kept")
		}
		return n, errors.Wrap(tx.Commit(), "failed to commit what was deleted from errors_kept")
	}()
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("the-errors-were-not-deleted"), http.StatusInternalServerError)
		return
	}
	if s.errorsSeen != nil {
		s.errorsSeen.forget(key)
	}
	if key != "" && n == 0 {
		writeError(w, http.StatusNotFound, governance.Say("no-error-is-kept-under", "key", key))
		return
	}
	respond(w, s.logger, http.StatusOK, map[string]any{"deleted": n})
}
