package server

// "so it's not just Sentry wont accept errors anymore"
// "its like, We arent sending plugin errors anymore, and worse is we arent sending anything anymore, and there are gradations between."
//
// 「[Opus 5.5] What the node knows of Sentry refusing its errors is kept in its own records, so a restarted node」
// 「[Opus 5.5] still knows it: the node sends Sentry few errors (errors_sentry.go), and would otherwise not be told」
// 「[Opus 5.5] again for hours, while the island showed nothing of it.」

import (
	"context"
	"encoding/json"
	"time"

	"github.com/teranos/QNTX/internal/logger"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] sentryRefusalSubject is the node's record of Sentry refusing its errors; its one predicate is sentryRefusalOf.」
const (
	sentryRefusalSubject = "SENTRY-REFUSAL"
	sentryRefusalOf      = "errors"
)

// 「[Opus 5.5] keepSentryRefusal reads back what the node kept of a refusal, and keeps each change from here on.」
func (s *QNTXServer) keepSentryRefusal() {
	if s.held == nil {
		return
	}
	if kept, err := newestLines(s, sentryRefusalSubject, "Sentry's refusal"); err != nil {
		s.logger.Named("errors").Warnw("What the node kept of Sentry refusing its errors was not read", "error", err)
	} else if line, held := kept[sentryRefusalOf]; held {
		if refused, stands := sentryRefusalKept(line.Attributes); stands {
			logger.SeedRefusal(refused)
		}
	}
	logger.KeepRefusalWith(func(refused *logger.SentryRefusal) bool {
		said := map[string]any{"gone": true}
		if refused != nil {
			said = map[string]any{
				"since": refused.Since.UTC().Format(time.RFC3339Nano),
				"last":  refused.Last.UTC().Format(time.RFC3339Nano),
				"ends":  refused.Ends.UTC().Format(time.RFC3339Nano),
				"said":  refused.Said,
				"times": refused.Times,
			}
		}
		if err := s.nodeRecords().nodeRecord(s.nodeActor(), sentryRefusalSubject, sentryRefusalOf, "_", said); err != nil {
			// 「[Opus 5.5] Handed again within a minute (errors_kept.go, writeErrorsOnce).」
			s.logger.Named("errors").Warnw("Sentry refusing the node's errors was not kept", "error", err)
			return false
		}
		return true
	})
	if _, known := logger.SentryRefuses(time.Now()); !known && logger.SentryRunning() {
		s.wg.Go("errors.sentry.asked", func() { s.askSentry(s.ctx, shownBy) })
	}
}

// "right, I should be seeing we are still on fire, and i am not seeing it yet"
// 「[Opus 5.5] askSentry sends Sentry the latest error the node kept, at error or panic, when the node knows no」
// 「[Opus 5.5] refusal: Sentry's answer to it says at once whether it refuses (internal/logger/sentry_refused.go),」
// 「[Opus 5.5] and that is kept. A real error, counted against the month as the ladder counts what it sends.」
func (s *QNTXServer) askSentry(ctx context.Context, send func(errors.Error, errors.Sender) bool) {
	// 「[Opus 5.6] A node whose errors another keeps sends Sentry none, this one included.」
	if s.nodeDB == nil || s.passesErrorsOn() {
		return
	}
	rows, err := s.nodeDB.QueryContext(ctx,
		`SELECT key, error, sender_environment, sender_release, sender_server_name FROM errors_kept ORDER BY last_seen DESC`)
	if err != nil {
		s.logger.Named("errors").Warnw("Sentry was not asked whether it refuses: errors_kept was not read", "error", err)
		return
	}
	var key string
	var latest errors.Error
	var by errors.Sender
	for rows.Next() {
		var said string
		if rows.Scan(&key, &said, &by.Environment, &by.Release, &by.ServerName) != nil {
			continue
		}
		var made errors.Error
		if json.Unmarshal([]byte(said), &made) == nil && (made.Severity() == errors.Err || made.Severity() == errors.Panic) {
			latest = made
			break
		}
	}
	rows.Close()
	if latest.ID() == "" {
		return
	}
	// 「[Opus 5.5] CodeRabbit on #2015: the ask is a real send, so a project full today is not asked with: it waits for」
	// 「[Opus 5.5] +10 or the next UTC day, as an ordinary send does (errors_sentry.go, offerToSentry).」
	s.errorsWrite.Lock()
	defer s.errorsWrite.Unlock()
	now := time.Now().UTC()
	if project := s.projectOf(latest.Source()); project != "" {
		today, err := s.projectDay(ctx, project, now)
		if err != nil {
			s.logger.Named("errors").Warnw("Sentry was not asked whether it refuses: its project's day was not read", "project", project, "error", err)
			return
		}
		if today.full() {
			s.logger.Named("errors").Infow("Sentry was not asked whether it refuses: its project's day is full", "project", project, "took", today.Took, "per_day", today.PerDay)
			return
		}
	}
	if !send(latest, by) {
		return
	}
	// 「[Opus 5.5] CodeRabbit on #2015: the send is counted against its source's project; a row offered earlier that」
	// 「[Opus 5.5] day keeps the source it was offered with.」
	if _, err := s.nodeDB.ExecContext(ctx,
		`INSERT INTO errors_to_sentry (key, day, at, priority, sent, source) VALUES (?, ?, ?, ?, 1, ?)
		 ON CONFLICT (key, day) DO UPDATE SET sent = 1,
		 source = CASE WHEN errors_to_sentry.source = '' THEN excluded.source ELSE errors_to_sentry.source END`,
		key, now.Format(time.DateOnly), now.Format(keptTime), s.priorityOf(latest.Source()), latest.Source()); err != nil {
		s.logger.Named("errors").Warnw("What Sentry was asked with was not counted against the month", "error", err)
	}
}

// 「[Opus 5.5] sentryRefusalKept reads a kept refusal back; one kept as gone, or not read whole, is none.」
func sentryRefusalKept(said map[string]any) (logger.SentryRefusal, bool) {
	if gone, _ := said["gone"].(bool); gone {
		return logger.SentryRefusal{}, false
	}
	at := func(name string) time.Time {
		text, _ := said[name].(string)
		parsed, _ := time.Parse(time.RFC3339Nano, text)
		return parsed
	}
	refused := logger.SentryRefusal{Since: at("since"), Last: at("last"), Ends: at("ends")}
	refused.Said, _ = said["said"].(string)
	switch times := said["times"].(type) {
	case float64:
		refused.Times = int(times)
	case int:
		refused.Times = times
	case int64:
		refused.Times = int(times)
	}
	return refused, !refused.Since.IsZero()
}
