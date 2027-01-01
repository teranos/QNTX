package server

// "so, yes to the user, in a way that makes sense, so it could be an id we later look up in QNTX Errors and sentry."
// "it means everything should be inspectable, the thing should not be a black box,"
//
// 「[Opus 5.6] A person is shown an Error's id. The same error said again has another id, and its row keeps the」
// 「[Opus 5.6] latest alone, so each id is kept beside it (errors_kept_ids), for as long as the row is.」

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] errorIDsHeld is how many ids of one error one write holds, and one pass takes. Past it an」
// 「[Opus 5.6] occurrence is counted, its id is not kept, and the write says how many were not.」
const errorIDsHeld = 1000

// 「[Opus 5.6] shownAs adds an id this error was shown under, each once.」
func (e *errorSeen) shownAs(at time.Time, id string) {
	if _, held := e.ids[id]; held || id == "" {
		return
	}
	if len(e.ids) >= errorIDsHeld {
		e.idsMissed++
		return
	}
	if e.ids == nil {
		e.ids = map[string]time.Time{}
	}
	e.ids[id] = at
}

// 「[Opus 5.6] writeIDsIn keeps the ids one error was shown under. One known already stays as it was.」
func writeIDsIn(ctx context.Context, tx *sql.Tx, key string, seen *errorSeen) error {
	for id, at := range seen.ids {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO errors_kept_ids (id, key, at) VALUES (?, ?, ?)`,
			id, key, at.UTC().Format(keptTime)); err != nil {
			return errors.Wrapf(err, "that error %s was shown as %s was not kept", key, id)
		}
	}
	return nil
}

// 「[Opus 5.6] idsToPass is the ids of one error the node that keeps errors does not have yet.」
func (s *QNTXServer) idsToPass(ctx context.Context, key string) (map[string]time.Time, error) {
	rows, err := s.nodeDB.QueryContext(ctx, `SELECT id, at FROM errors_kept_ids WHERE key = ? AND passed_on = 0 ORDER BY at LIMIT ?`, key, errorIDsHeld)
	if err != nil {
		return nil, errors.Wrapf(err, "the ids of error %s were not read", key)
	}
	defer rows.Close()
	ids := map[string]time.Time{}
	for rows.Next() {
		var id, at string
		if err := rows.Scan(&id, &at); err != nil {
			return nil, errors.Wrapf(err, "an id of error %s was not read", key)
		}
		if ids[id], err = time.Parse(keptTime, at); err != nil {
			return nil, errors.Wrapf(err, "error %s was shown as %s at no time", key, id)
		}
	}
	return ids, errors.Wrapf(rows.Err(), "the ids of error %s were not read whole", key)
}

// 「[Opus 5.6] errorShown is the row an id is of, and when it was shown.」
type errorShown struct {
	ID string `json:"id"`
	At string `json:"at"`
	errorKept
}

// 「[Opus 5.6] readShown answers GET /api/errors/{id}: the error shown under id, on whichever node has the id.」
// 「[Opus 5.6] What was seen since the last write is found too.」
func (s *QNTXServer) readShown(w http.ResponseWriter, r *http.Request, id string) {
	if s.errorsSeen != nil {
		if shown, held, err := s.errorsSeen.shown(id); err != nil {
			writeWrappedError(w, s.logger, err, governance.Say("failed-to-read-a-row-of-errors"), http.StatusInternalServerError)
			return
		} else if held {
			shown.Project = s.projectOfKept(shown.Error)
			respond(w, s.logger, http.StatusOK, shown)
			return
		}
	}
	shown, said := errorShown{ID: id}, ""
	err := s.nodeDB.QueryRowContext(r.Context(), `
		SELECT i.at, k.key, k.count, COALESCE(d.count, 0), k.first_seen, k.last_seen, k.error, k.sender_server_name
		FROM errors_kept_ids i JOIN errors_kept k ON k.key = i.key
		LEFT JOIN errors_kept_days d ON d.key = k.key AND d.day = ?
		WHERE i.id = ?`, time.Now().UTC().Format(errorDay), id).
		Scan(&shown.At, &shown.Key, &shown.Count, &shown.Today, &shown.FirstSeen, &shown.LastSeen, &said, &shown.Server)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if to := s.errorsGoTo(); to != "" {
			writeError(w, http.StatusMisdirectedRequest, governance.Say("errors-are-kept-at", "node", to))
			return
		}
		writeError(w, http.StatusNotFound, governance.Say("no-error-is-kept-under", "key", id))
		return
	case err != nil:
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-read-errors-kept"), http.StatusInternalServerError)
		return
	}
	shown.Error = json.RawMessage(said)
	shown.Project = s.projectOfKept(shown.Error)
	respond(w, s.logger, http.StatusOK, shown)
}

// 「[Opus 5.6] shown is the error that waits to be written and was shown as id.」
func (l *errorLedger) shown(id string) (errorShown, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, seen := range l.seen {
		at, held := seen.ids[id]
		if !held {
			continue
		}
		made, err := json.Marshal(seen.made)
		return errorShown{ID: id, At: at.UTC().Format(keptTime), errorKept: errorKept{
			Key: key, Count: seen.count, Today: seen.days[l.now().UTC().Format(errorDay)], Error: made, Server: seen.by.ServerName,
			FirstSeen: seen.first.UTC().Format(keptTime), LastSeen: seen.last.UTC().Format(keptTime),
		}}, true, errors.Wrapf(err, "error %s did not marshal", id)
	}
	return errorShown{}, false, nil
}
