package server

// "what i want is for qntx to be better owner of timing based metrics as well, spans"
// "and call them spans"
// "just make it so we also keep spans for some time in qntx"
// "just like how we keep errors"
//
// 「[Opus 5.5] Every span the node ends and does not call routine is written to spans_kept every」
// 「[Opus 5.5] minute, as errors are to errors_kept. A row goes spansKeptFor after its span ended,」
// 「[Opus 5.5] or when ROOT deletes it.」
//
// "make sure QNTX can boot under a minute"
// "Software needs to be more lean, more based on what is actually happening."
//
// 「[Opus 5.6] They stand in a file of their own. On k on 2026-12-24 they were 766 of the 875 MB of the」
// 「[Opus 5.6] operational store, which is read whole before each start, 27 s, and 21% of the time its slow」
// 「[Opus 5.6] saves took in a day. What the operational store still holds goes once its seven days are over.」

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/otlp"
	errors "github.com/teranos/sacred-error"
)

const (
	spansKeptEvery = time.Minute
	spansKeptFor   = 7 * 24 * time.Hour
	// 「[Opus 5.5] spansListed is how many rows one read answers, the latest ended first.」
	spansListed = 500
	// 「[Opus 5.6] spansWalMost is how large the log beside the spans' file grows before it starts over.」
	spansWalMost = 4 << 20
	spansPath    = "/api/spans"
)

// 「[Opus 5.6] SpansFile is the file the node keeps its spans in, opened as every store of it is.」
type SpansFile struct {
	DB *sql.DB
	WALCheckpointer
	Close func() error
}

// 「[Opus 5.6] SetSpansFile has the node keep its spans in file. Without one they stand in the operational store.」
// 「[Opus 5.6] The write of every minute is started before the file is there.」
func (s *QNTXServer) SetSpansFile(file *SpansFile) {
	s.spansWrite.Lock()
	defer s.spansWrite.Unlock()
	s.spansFile = file
}

// 「[Opus 5.6] spansIn is where a span is written.」
func (s *QNTXServer) spansIn() *sql.DB {
	if s.spansFile != nil {
		return s.spansFile.DB
	}
	return s.nodeDB
}

// 「[Opus 5.6] spansStand is everywhere a span can stand, the newest first.」
func (s *QNTXServer) spansStand() []*sql.DB {
	if s.spansFile != nil {
		return []*sql.DB{s.spansFile.DB, s.nodeDB}
	}
	return []*sql.DB{s.nodeDB}
}

// 「[Opus 5.6] closeSpans is after the last write.」
func (s *QNTXServer) closeSpans() {
	if s.spansFile == nil {
		return
	}
	if err := s.spansFile.Close(); err != nil {
		s.logger.Named("spans").Errorw("The file the node keeps its spans in did not close", "error", err)
	}
}

// 「[Opus 5.5] keepSpansKept writes what ended every spansKeptEvery. The last write is flushSpans', as the node stops.」
func (s *QNTXServer) keepSpansKept() {
	if s.nodeDB == nil {
		return
	}
	s.wg.Go("spans.kept", func() {
		ticker := time.NewTicker(spansKeptEvery)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				s.writeSpansOnce(s.ctx, time.Now())
			}
		}
	})
}

// 「[Opus 5.5] flushSpans is the last write, as the node stops.」
func (s *QNTXServer) flushSpans() {
	if s.nodeDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.writeSpansOnce(ctx, time.Now())
}

// 「[Opus 5.5] writeSpansOnce writes what ended, and takes away what ended spansKeptFor before now.」
func (s *QNTXServer) writeSpansOnce(ctx context.Context, now time.Time) {
	s.spansWrite.Lock()
	defer s.spansWrite.Unlock()
	taken, missed := otlp.TakeKept()
	if missed > 0 {
		s.logger.Named("spans").Warnw("Spans past what one write holds were not kept", "missed", missed)
	}
	if err := writeSpans(ctx, s.spansIn(), taken); err != nil {
		// 「[Opus 5.5] Not given back: a span is one moment, and the next minute has its own.」
		s.logger.Named("spans").Warnw("The spans the node ended were not written to spans_kept", "spans", len(taken), "error", err)
	}
	gone := now.Add(-spansKeptFor).UTC().Format(keptTime)
	for _, db := range s.spansStand() {
		if err := dropSpansBefore(ctx, db, gone); err != nil {
			s.logger.Named("spans").Warnw("Spans that ended before "+gone+" were not taken away", "error", err)
		}
	}
	if s.spansFile != nil {
		if _, _, _, err := s.spansFile.WALCheckpoint(spansWalMost); err != nil {
			s.logger.Named("spans").Warnw("The log of the file the node keeps its spans in was not written in", "error", err)
		}
	}
}

// "no, nothing matters in comparison to healhy k, to k up"
//
// 「[Opus 5.5] Each span is a save of its own: whoever else saves waits for one span, not for a minute of them.」
// 「[Opus 5.5] In one transaction the 140 of a minute kept every other save of k waiting for 2 to 13 s, each」
// 「[Opus 5.5] minute (2026-12-19 00:02 to 00:18).」
func writeSpans(ctx context.Context, db *sql.DB, taken []otlp.Ended) error {
	if len(taken) == 0 {
		return nil
	}
	stmt, err := db.PrepareContext(ctx, `
		INSERT OR IGNORE INTO spans_kept (trace_id, span_id, parent_span_id, name, kind, started, ended, took_ns, status, status_message, attributes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return errors.Wrap(err, "failed to prepare the spans_kept insert")
	}
	defer stmt.Close()
	for i, span := range taken {
		attributes, err := json.Marshal(span.Attributes)
		if err != nil {
			return errors.Wrapf(err, "the attributes of span %s did not marshal, after %d of %d were written", span.SpanID, i, len(taken))
		}
		if _, err := stmt.ExecContext(ctx, span.TraceID, span.SpanID, span.ParentSpanID, span.Name, span.Kind,
			span.Started.UTC().Format(keptTime), span.Ended.UTC().Format(keptTime), span.Ended.Sub(span.Started).Nanoseconds(),
			span.Status, span.StatusMessage, string(attributes)); err != nil {
			return errors.Wrapf(err, "failed to write span %s of trace %s to spans_kept, after %d of %d were written", span.SpanID, span.TraceID, i, len(taken))
		}
	}
	return nil
}

// 「[Opus 5.5] dropSpansBefore takes away what ended before gone, each a save of its own as it was written.」
func dropSpansBefore(ctx context.Context, db *sql.DB, gone string) error {
	rows, err := db.QueryContext(ctx, `SELECT rowid FROM spans_kept WHERE ended < ?`, gone)
	if err != nil {
		return errors.Wrap(err, "failed to read which spans are past their time")
	}
	defer rows.Close()
	var past []int64
	for rows.Next() {
		var row int64
		if err := rows.Scan(&row); err != nil {
			return errors.Wrap(err, "failed to read a span that is past its time")
		}
		past = append(past, row)
	}
	if err := rows.Err(); err != nil {
		return errors.Wrap(err, "failed to read every span that is past its time")
	}
	if err := rows.Close(); err != nil {
		return errors.Wrap(err, "failed to close the read of the spans that are past their time")
	}
	for i, row := range past {
		if _, err := db.ExecContext(ctx, `DELETE FROM spans_kept WHERE rowid = ?`, row); err != nil {
			return errors.Wrapf(err, "failed to take away a span, after %d of %d", i, len(past))
		}
	}
	return nil
}

// 「[Opus 5.5] spanKept is one row as it is read.」
type spanKept struct {
	TraceID       string          `json:"trace_id"`
	SpanID        string          `json:"span_id"`
	ParentSpanID  string          `json:"parent_span_id"`
	Name          string          `json:"name"`
	Kind          string          `json:"kind"`
	Started       string          `json:"started"`
	Ended         string          `json:"ended"`
	TookNs        int64           `json:"took_ns"`
	Status        string          `json:"status"`
	StatusMessage string          `json:"status_message"`
	Attributes    json.RawMessage `json:"attributes"`
}

// 「[Opus 5.5] HandleSpans answers /api/spans: GET reads the rows, the latest ended first, or every」
// 「[Opus 5.5] span of one trace with ?trace=; DELETE empties the table.」
func (s *QNTXServer) HandleSpans(w http.ResponseWriter, r *http.Request) {
	if s.nodeDB == nil {
		writeError(w, http.StatusServiceUnavailable, governance.Say("this-node-keeps-no-spans-it-has"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.listSpans(w, r)
	case http.MethodDelete:
		s.deleteSpans(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, governance.Say("answers-get-and-delete", "spans-path", spansPath))
	}
}

func (s *QNTXServer) listSpans(w http.ResponseWriter, r *http.Request) {
	kept := []spanKept{}
	for _, db := range s.spansStand() {
		spans, read := s.spansOf(w, r, db)
		if !read {
			return
		}
		kept = append(kept, spans...)
	}
	// 「[Opus 5.6] A minute written before the file was open stands in the operational store, after what the」
	// 「[Opus 5.6] file holds of the run before.」
	slices.SortStableFunc(kept, func(a, b spanKept) int {
		if r.URL.Query().Get("trace") != "" {
			return strings.Compare(a.Started, b.Started)
		}
		return strings.Compare(b.Ended, a.Ended)
	})
	kept = kept[:min(len(kept), spansListed)]
	respond(w, s.logger, http.StatusOK, map[string]any{"spans": kept, "count": len(kept)})
}

// 「[Opus 5.6] spansOf is what db holds of what r asks for; where read is false, w was answered why.」
func (s *QNTXServer) spansOf(w http.ResponseWriter, r *http.Request, db *sql.DB) (kept []spanKept, read bool) {
	query := `SELECT trace_id, span_id, parent_span_id, name, kind, started, ended, took_ns, status, status_message, attributes
		FROM spans_kept ORDER BY ended DESC LIMIT ?`
	args := []any{spansListed}
	if trace := r.URL.Query().Get("trace"); trace != "" {
		query = `SELECT trace_id, span_id, parent_span_id, name, kind, started, ended, took_ns, status, status_message, attributes
			FROM spans_kept WHERE trace_id = ? ORDER BY started LIMIT ?`
		args = []any{trace, spansListed}
	}
	rows, err := db.QueryContext(r.Context(), query, args...)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-read-spans-kept"), http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var row spanKept
		var attributes string
		if err := rows.Scan(&row.TraceID, &row.SpanID, &row.ParentSpanID, &row.Name, &row.Kind, &row.Started, &row.Ended,
			&row.TookNs, &row.Status, &row.StatusMessage, &attributes); err != nil {
			writeWrappedError(w, s.logger, err, governance.Say("failed-to-read-a-row-of-spans"), http.StatusInternalServerError)
			return
		}
		row.Attributes = json.RawMessage(attributes)
		kept = append(kept, row)
	}
	if err := rows.Err(); err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-read-every-row-of-spans"), http.StatusInternalServerError)
		return
	}
	return kept, true
}

func (s *QNTXServer) deleteSpans(w http.ResponseWriter, r *http.Request) {
	s.spansWrite.Lock()
	defer s.spansWrite.Unlock()
	var deleted int64
	for _, db := range s.spansStand() {
		n, done := s.deleteSpansOf(w, r, db)
		if !done {
			return
		}
		deleted += n
	}
	respond(w, s.logger, http.StatusOK, map[string]any{"deleted": deleted})
}

// 「[Opus 5.6] deleteSpansOf empties what db holds; where done is false, w was answered why.」
func (s *QNTXServer) deleteSpansOf(w http.ResponseWriter, r *http.Request, db *sql.DB) (deleted int64, done bool) {
	gone, err := db.ExecContext(r.Context(), `DELETE FROM spans_kept`)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-delete-from-spans-kept"), http.StatusInternalServerError)
		return
	}
	n, err := gone.RowsAffected()
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-count-what-was-deleted-from"), http.StatusInternalServerError)
		return
	}
	return n, true
}
