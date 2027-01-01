package server

// "that's like where errors end up. No matter what like node you address."
// "We don't want to send to Sentry directly if Q is down."
//
// 「[Opus 5.6] Errors are kept by one node, whose am.toml says which Sentry project each source's go to」
// 「[Opus 5.6] ([sentry.projects]), and which says so on its card. Every other node takes an error the same,」
// 「[Opus 5.6] writes it to its own errors_kept first, and passes it on each errorsKeptEvery with how often it」
// 「[Opus 5.6] was seen since. What was not taken waits here. Such a node sends Sentry no error.」

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/version"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

const (
	// 「[Opus 5.6] errorsPassedMost is how many different errors one pass takes, the longest waiting first:」
	// 「[Opus 5.6] under errorsHeldBySender, so one pass never spends a sender's share at the node that keeps them.」
	errorsPassedMost = 200
	// 「[Opus 5.6] errorsPassedBytes is how long one envelope grows, under ixSentryMost.」
	errorsPassedBytes = ixSentryMost / 2
	// 「[Opus 5.6] errorsPassedWithin bounds one envelope, and one read of the node that keeps them.」
	errorsPassedWithin = 20 * time.Second
	// 「[Opus 5.6] errorsReadMost is the most of an answer about errors that is read.」
	errorsReadMost = 16 << 20
	// 「[Opus 5.6] passedOnAs is where an event says in extra that a node passed it on.」
	passedOnAs = "passed_on"
	// 「[Opus 5.6] passedOnMost is the most one event may say an error was seen: anyone may send one.」
	passedOnMost = 1_000_000
)

// 「[Opus 5.6] passedOn is how often the node that passed an error on saw it, and when: an error that」
// 「[Opus 5.6] waited for days is not said to be of the day it arrived.」
type passedOn struct {
	Count int       `json:"count"`
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
	// 「[Opus 5.6] Where is the line of code the node it came from keys it by, so it is one row at both.」
	Where string `json:"where"`
	// 「[Opus 5.6] IDs is each id it was shown under there, and when, so it is found by any of them here.」
	IDs map[string]time.Time `json:"ids,omitempty"`
}

// 「[Opus 5.6] asOf is what was passed on as it can be true at now: once at least, and never later than now.」
func (p passedOn) asOf(now time.Time) passedOn {
	p.Count = min(max(p.Count, 1), passedOnMost)
	if p.Last.IsZero() || p.Last.After(now) {
		p.Last = now
	}
	if p.First.IsZero() || p.First.After(p.Last) {
		p.First = p.Last
	}
	return p
}

// 「[Opus 5.6] errorsGoTo is the origin of the node that keeps errors, or empty where this one does: the」
// 「[Opus 5.6] peer whose card says it, when one does, and else this node's primary.」
func (s *QNTXServer) errorsGoTo() string {
	if s.authHandler == nil || s.saysErrorsProjects() {
		return ""
	}
	if keepers := s.peersThatKeep(keepsErrors); len(keepers) == 1 {
		return strings.TrimSuffix(keepers[0].Origin.String(), "/")
	}
	return s.authHandler.Primary()
}

// 「[Opus 5.6] saysErrorsProjects is whether am.toml here says where each source's errors go.」
func (s *QNTXServer) saysErrorsProjects() bool { return len(s.sentryConfig.Projects) > 0 }

// 「[Opus 5.6] passesErrorsOn is whether this node's errors are another's to keep. One whose own DSN is」
// 「[Opus 5.6] another node's ix/sentry sends them there under the name it has in it, as f42d does.」
func (s *QNTXServer) passesErrorsOn() bool {
	return !strings.Contains(s.sentryConfig.DSN, ixSentryPrefix) && s.errorsGoTo() != ""
}

// 「[Opus 5.6] waitingError is one row of errors_kept that was seen since it was last passed on, under the」
// 「[Opus 5.6] id it goes as: the same one until it was taken, so what was taken and not answered counts once.」
type waitingError struct {
	key, as string
	ids     map[string]time.Time
	event   []byte
}

// 「[Opus 5.6] passErrorsOn hands the node that keeps errors what was seen here since. Why it did not is」
// 「[Opus 5.6] said once, and once more when it goes again.」
func (s *QNTXServer) passErrorsOn(ctx context.Context) {
	if !s.passesErrorsOn() {
		return
	}
	s.errorsPassing.Lock()
	defer s.errorsPassing.Unlock()
	to := s.errorsGoTo()
	err := func() error {
		waiting, err := s.errorsWaiting(ctx)
		if err != nil {
			return err
		}
		for len(waiting) > 0 {
			fits, long := 1, len(waiting[0].event)
			for fits < len(waiting) && long+len(waiting[fits].event) <= errorsPassedBytes {
				long += len(waiting[fits].event)
				fits++
			}
			if err := s.passOn(ctx, to, waiting[:fits]); err != nil {
				return err
			}
			waiting = waiting[fits:]
		}
		return nil
	}()
	switch {
	case ctx.Err() != nil:
	case err != nil && !s.errorsWait:
		s.errorsWait = true
		s.logger.Named("errors").Warnw("The errors of this node wait here: the node that keeps them did not take them", "node", to, "error", err)
	case err == nil && s.errorsWait:
		s.errorsWait = false
		s.logger.Named("errors").Infow("The node that keeps errors takes them again", "node", to)
	}
}

// 「[Opus 5.6] errorsWaiting is each error seen since it was last passed on, as the event it goes as.」
func (s *QNTXServer) errorsWaiting(ctx context.Context) ([]waitingError, error) {
	rows, err := s.nodeDB.QueryContext(ctx, `
		SELECT key, error, said_at, count, passed_on, passing, passing_as, first_seen, last_seen,
			sender_environment, sender_release, sender_server_name
		FROM errors_kept WHERE count > passed_on ORDER BY last_seen LIMIT ?`, errorsPassedMost)
	if err != nil {
		return nil, errors.Wrap(err, "the errors that wait to be passed on were not read")
	}
	defer rows.Close()
	type read struct {
		waitingError
		said  string
		since passedOn
		by    errors.Sender
	}
	var all []read
	begun := map[string]int{}
	for rows.Next() {
		var key, as, said, where, first, last string
		var count, passed, passing int
		var by errors.Sender
		if err := rows.Scan(&key, &said, &where, &count, &passed, &passing, &as, &first, &last, &by.Environment, &by.Release, &by.ServerName); err != nil {
			return nil, errors.Wrap(err, "an error that waits to be passed on was not read")
		}
		since := passedOn{Count: passing, Where: where}
		if as == "" {
			if as, err = eventID(); err != nil {
				return nil, err
			}
			since.Count = min(count-passed, passedOnMost)
			begun[key] = since.Count
		}
		if since.Last, err = time.Parse(keptTime, last); err != nil {
			return nil, errors.Wrapf(err, "error %s was last seen at no time", key)
		}
		if since.First, err = time.Parse(keptTime, first); err != nil {
			return nil, errors.Wrapf(err, "error %s was first seen at no time", key)
		}
		// 「[Opus 5.6] What was passed on before is not seen again from its first time.」
		if passed > 0 {
			since.First = since.Last
		}
		all = append(all, read{waitingError: waitingError{key: key, as: as}, said: said, since: since, by: by})
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Wrap(err, "the errors that wait to be passed on were not read whole")
	}
	if err := rows.Close(); err != nil {
		return nil, errors.Wrap(err, "the errors that wait to be passed on did not close")
	}
	var waiting []waitingError
	for _, one := range all {
		if one.ids, err = s.idsToPass(ctx, one.key); err != nil {
			return nil, err
		}
		one.since.IDs = one.ids
		if one.event, err = s.passedOnEvent(one.as, []byte(one.said), one.since, one.by); err != nil {
			return nil, errors.Wrapf(err, "error %s did not marshal", one.key)
		}
		waiting = append(waiting, one.waitingError)
	}
	return waiting, s.keepBegun(ctx, waiting, begun)
}

// 「[Opus 5.6] keepBegun keeps the id and the count each goes as, before it goes.」
func (s *QNTXServer) keepBegun(ctx context.Context, waiting []waitingError, begun map[string]int) error {
	if len(begun) == 0 {
		return nil
	}
	tx, err := s.nodeDB.BeginTx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "failed to begin keeping which errors go")
	}
	defer tx.Rollback()
	for _, one := range waiting {
		count, fresh := begun[one.key]
		if !fresh {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE errors_kept SET passing = ?, passing_as = ? WHERE key = ?`, count, one.as, one.key); err != nil {
			return errors.Wrapf(err, "what error %s goes as was not kept", one.key)
		}
	}
	return errors.Wrapf(tx.Commit(), "what %d errors go as was not kept", len(begun))
}

func eventID() (string, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return "", errors.Wrap(err, "no id was made for the event")
	}
	return hex.EncodeToString(id), nil
}

// 「[Opus 5.6] passedOnEvent is a kept error as a Sentry event: the Error whole, as its maker made it, and」
// 「[Opus 5.6] what its sender said of itself. The node's own is this node's.」
func (s *QNTXServer) passedOnEvent(as string, made []byte, since passedOn, by errors.Sender) ([]byte, error) {
	if by == (errors.Sender{}) {
		by = errors.Sender{Environment: s.sentryConfig.Environment, Release: version.VersionTag, ServerName: s.sentryConfig.ServerName}
		if by.ServerName == "" {
			by.ServerName = s.nodeName
		}
	}
	return json.Marshal(map[string]any{
		"event_id":    as,
		"timestamp":   since.Last.UTC().Format(time.RFC3339Nano),
		"platform":    "go",
		"environment": by.Environment,
		"release":     by.Release,
		"server_name": by.ServerName,
		"contexts":    map[string]any{sentWhole: json.RawMessage(made)},
		"extra":       map[string]any{passedOnAs: since},
	})
}

// 「[Opus 5.6] passOn posts these in one envelope, and keeps that they went. Refused as what cannot be read,」
// 「[Opus 5.6] they are sent in halves until the one that cannot stands alone: it stays kept here, and is not」
// 「[Opus 5.6] sent again until it is seen again. Any other answer leaves them waiting.」
func (s *QNTXServer) passOn(ctx context.Context, to string, these []waitingError) error {
	status, said, err := postEnvelope(ctx, to, these)
	if err != nil {
		return err
	}
	switch {
	case status >= 200 && status < 300:
	case status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge:
		if len(these) > 1 {
			half := len(these) / 2
			if err := s.passOn(ctx, to, these[:half]); err != nil {
				return err
			}
			return s.passOn(ctx, to, these[half:])
		}
		s.logger.Named("errors").Warnw("An error was refused by the node that keeps errors, and is kept here alone", "node", to, "key", these[0].key, "answered", status, "said", said)
	default:
		return errors.Newf("%s answered %d: %s", to, status, said)
	}
	// 「[Opus 5.6] They went: that is kept though the node is stopping.」
	ctx = context.WithoutCancel(ctx)
	tx, err := s.nodeDB.BeginTx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "failed to begin keeping which errors were passed on")
	}
	defer tx.Rollback()
	for _, one := range these {
		if _, err := tx.ExecContext(ctx, `
			UPDATE errors_kept SET passed_on = passed_on + passing, passing = 0, passing_as = '' WHERE key = ? AND passing_as = ?`, one.key, one.as); err != nil {
			return errors.Wrapf(err, "that error %s was passed on was not kept", one.key)
		}
		for id := range one.ids {
			if _, err := tx.ExecContext(ctx, `UPDATE errors_kept_ids SET passed_on = 1 WHERE id = ?`, id); err != nil {
				return errors.Wrapf(err, "that id %s was passed on was not kept", id)
			}
		}
	}
	return errors.Wrapf(tx.Commit(), "that %d errors were passed on was not kept", len(these))
}

// 「[Opus 5.6] toErrorsKeeper follows no redirect: errors go to the node they were sent to.」
var toErrorsKeeper = &http.Client{Timeout: errorsPassedWithin,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func postEnvelope(ctx context.Context, to string, these []waitingError) (int, string, error) {
	envelope := bytes.NewBufferString("{}\n")
	for _, one := range these {
		envelope.WriteString("{\"type\":\"event\"}\n")
		envelope.Write(one.event)
		envelope.WriteByte('\n')
	}
	at := to + ixSentryPrefix + "api/1/envelope/?sentry_key=" + nodeSource
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, at, envelope)
	if err != nil {
		return 0, "", errors.Wrapf(err, "%s takes no envelope", at)
	}
	req.Header.Set("Content-Type", "application/x-sentry-envelope")
	resp, err := toErrorsKeeper.Do(req)
	if err != nil {
		return 0, "", errors.Wrapf(err, "%s did not answer", to)
	}
	defer resp.Body.Close()
	// 「[Opus 5.6] The status is the answer; what is said beside it is for the log.」
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	return resp.StatusCode, string(said), nil
}

// 「[Opus 5.6] takesPassedOn is whether an error another node passed on may stay here. One that would go on」
// 「[Opus 5.6] to this node's primary is refused, so no two nodes hand one error around.」
func (s *QNTXServer) takesPassedOn() bool {
	to := s.errorsGoTo()
	return to == "" || to != s.authHandler.Primary()
}

// 「[Opus 5.6] takePassedOn writes what a node passed on, each once by its id, and all of it or none. It is」
// 「[Opus 5.6] offered to Sentry with the next write (errors_kept.go, writeErrorsOnce).」
func (s *QNTXServer) takePassedOn(ctx context.Context, events []sentEvent, passed []passedOn, from *errors.Origin, sender string) error {
	s.errorsWrite.Lock()
	defer s.errorsWrite.Unlock()
	tx, err := s.nodeDB.BeginTx(ctx, nil)
	if err != nil {
		return errors.Wrapf(err, "failed to begin writing %d errors passed on", len(events))
	}
	defer tx.Rollback()
	now := s.errorsSeen.now
	batch := newErrorLedger(now)
	for i, event := range events {
		if event.EventID == "" {
			return errors.New("an error passed on has no event_id, so it would count again if it were sent again")
		}
		fresh, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO errors_taken_in (id, at) VALUES (?, ?)`, event.EventID, now().UTC().Format(keptTime))
		if err != nil {
			return errors.Wrapf(err, "that error %s was taken in was not kept", event.EventID)
		}
		if n, err := fresh.RowsAffected(); err != nil {
			return errors.Wrapf(err, "whether error %s was taken in before was not read", event.EventID)
		} else if n == 0 {
			continue
		}
		made, where := event.made(from, sender)
		if passed[i].Where != "" {
			where = passed[i].Where
		}
		batch.countPassed(made, where, event.sender(), passed[i])
	}
	taken, missed := batch.take()
	if missed > 0 {
		return errors.Newf("%d of the errors passed on are more than one write holds", missed)
	}
	if err := writeErrorsIn(ctx, tx, taken); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return errors.Wrapf(err, "failed to commit %d errors passed on", len(events))
	}
	if s.errorsTakenIn == nil {
		s.errorsTakenIn = map[string]*errorSeen{}
	}
	for key, seen := range taken {
		s.errorsTakenIn[key] = seen
	}
	return nil
}

// 「[Opus 5.6] forgetTakenIn lets go of the ids of what was taken in before gone: a node keeps what waits no」
// 「[Opus 5.6] longer than that.」
func (s *QNTXServer) forgetTakenIn(ctx context.Context, gone time.Time) {
	if _, err := s.nodeDB.ExecContext(ctx, `DELETE FROM errors_taken_in WHERE at < ?`, gone.Format(keptTime)); err != nil {
		s.logger.Named("errors").Warnw("Ids of errors taken in before "+gone.Format(keptTime)+" were not taken away", "error", err)
	}
}

// 「[Opus 5.6] readWhereErrorsAreKept answers a read of errors, or of Sentry's day, with what the node that」
// 「[Opus 5.6] keeps them says; false, and nothing written, where that is this node. A peer is asked as」
// 「[Opus 5.6] whoever asks, and a primary by this node, which admitted them. What is not a read is done」
// 「[Opus 5.6] there: a primary goes by nobody's word of who is asking.」
func (s *QNTXServer) readWhereErrorsAreKept(w http.ResponseWriter, r *http.Request, path string) bool {
	to := s.errorsGoTo()
	if to == "" {
		return false
	}
	if r.Method != http.MethodGet || r.URL.Path != path {
		writeError(w, http.StatusMisdirectedRequest, governance.Say("errors-are-kept-at", "node", to))
		return true
	}
	status, body, err := s.askErrorsKeeper(r.Context(), to, path)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("the-node-that-keeps-errors-did-not", "node", to), http.StatusBadGateway)
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(body); err != nil {
		s.logger.Debugw("What the node that keeps errors said was not written out", "path", path, "error", err)
	}
	return true
}

func (s *QNTXServer) askErrorsKeeper(ctx context.Context, to, path string) (int, []byte, error) {
	if to == s.authHandler.Primary() {
		return s.authHandler.AskErrorsOfThePrimary(ctx, path, errorsReadMost)
	}
	admitted, gated := auth.AdmissionFrom(ctx)
	keepers := s.peersThatKeep(keepsErrors)
	if !gated || len(keepers) != 1 {
		return 0, nil, errors.Newf("%s is asked as whoever asks, and nobody was admitted here", to)
	}
	asked := s.authHandler.AskPeerFor(ctx, admitted, keepers[0], path, nil, errorsPassedWithin, errorsReadMost)
	return asked.Status, asked.Body, asked.Err
}

// 「[Opus 5.6] errorsForPeer answers a peer of this node, which the auth handler knows by its signature,」
// 「[Opus 5.6] with one of the two reads a person is answered here.」
func (s *QNTXServer) errorsForPeer(w http.ResponseWriter, r *http.Request, path string) {
	asked := r.Clone(r.Context())
	asked.Method, asked.Body, asked.ContentLength = http.MethodGet, http.NoBody, 0
	asked.URL.Path, asked.URL.RawPath, asked.URL.RawQuery = path, "", ""
	switch {
	case s.errorsGoTo() != "":
		writeError(w, http.StatusMisdirectedRequest, governance.Say("errors-are-kept-at", "node", s.errorsGoTo()))
	case path == errorsPath:
		s.HandleErrors(w, asked)
	case path == sentryDayPath:
		s.HandleSentryDay(w, asked)
	default:
		writeError(w, http.StatusNotFound, governance.Say("a-peer-reads-errors-and-the-day", "path", path))
	}
}
