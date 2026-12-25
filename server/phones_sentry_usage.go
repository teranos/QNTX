package server

// "if I want to know about it, I should just be able to swipe on my iPhone to the area where the widget is"
// "and then at a glance I can see like, oh yeah, okay, we're doing like completely fine. Or I need to like actually do something now."
//
// 「[Opus 5.6] Sentry's usage as a Home Screen widget reads it (teranos/ios-common, island/shared/Usage.swift): what」
// 「[Opus 5.6] the island says of the month, said always and not only while something is wrong. Every count is what」
// 「[Opus 5.6] Sentry itself said, through what the island reads it by (phones_sentry_hours.go), so a widget that asks」
// 「[Opus 5.6] again within sentryTookFor asks Sentry nothing.」

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/teranos/QNTX/internal/logger"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] sentryUsagePath is Sentry's usage, as the widget reads it.」
const sentryUsagePath = "/api/sentry/usage"

// 「[Opus 5.6] sentryUsageRows is the most rows it says: what the largest widget has under slot 1. A smaller one draws」
// 「[Opus 5.6] the first of them.」
const sentryUsageRows = 14

// 「[Opus 5.6] sentryUsage is what the widget draws, key for key. Severity is empty where there is nothing to do.」
type sentryUsage struct {
	At       int64    `json:"at"`
	Severity string   `json:"severity"`
	Head     []string `json:"head"`
	Side     []string `json:"side"`
	Rows     []string `json:"rows"`
	Link     string   `json:"link"`
}

// 「[Opus 5.6] usageSeverity is how serious the usage is: a panic where errors are being lost now, an error where a」
// 「[Opus 5.6] project's day is full, a warning where the quota ends before it is whole again, and else nothing.」
func usageSeverity(refusing bool, full []dayFull, took int, perHour float64, now time.Time) string {
	switch {
	case refusing || took >= logger.SentryPerMonth:
		return string(errors.Panic)
	case len(full) > 0:
		return string(errors.Err)
	case runsOutBeforeWhole(took, perHour, now):
		return string(errors.Warn)
	}
	return ""
}

// 「[Opus 5.6] usageRows is a row for each full project, then one for each project sending, the fastest now first.」
func usageRows(full []dayFull, sending []projectSending) []string {
	rows := []string{}
	for _, one := range full {
		rows = append(rows, fmt.Sprintf("%s took %d of %d today", one.Project, one.Took, one.PerDay))
	}
	rows = append(rows, sendingRows(sending)...)
	if len(rows) == 0 {
		rows = append(rows, fmt.Sprintf("Sentry took no error in %d hours", sentryRateOver))
	}
	return rows[:min(len(rows), sentryUsageRows)]
}

// 「[Opus 5.6] sentryUsageNow reads it. What Sentry was not asked is an error, never a number.」
func (s *QNTXServer) sentryUsageNow(ctx context.Context, now time.Time) (sentryUsage, error) {
	took, err := s.sentryTookThisPeriod(ctx, now)
	if err != nil {
		return sentryUsage{}, err
	}
	hours, err := s.sentryHours(ctx, everySentryProject, now)
	if err != nil {
		return sentryUsage{}, err
	}
	perDay := 0
	for _, one := range hours {
		perDay += one
	}
	sending, err := s.projectsSending(ctx, now)
	if err != nil {
		return sentryUsage{}, err
	}
	full, err := s.daysFull(ctx, now)
	if err != nil {
		return sentryUsage{}, err
	}
	_, refusing := logger.SentryRefuses(now)
	head, side := usageSaid(took, perDay, now)
	return sentryUsage{
		At: now.Unix(), Severity: usageSeverity(refusing, full, took, perHourNow(hours, now), now),
		Head: head, Side: side, Rows: usageRows(full, sending), Link: sentryDayLink,
	}, nil
}

// 「[Opus 5.6] HandleSentryUsage answers it. GET. No line names this path, so ROOT alone reaches it. Not read, it」
// 「[Opus 5.6] answers with the Error whole, as the island receives one.」
func (s *QNTXServer) HandleSentryUsage(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	usage, err := s.sentryUsageNow(r.Context(), time.Now())
	if err != nil {
		s.logger.Named("phones").Warnw("Sentry's usage was not read for the widget", "error", err)
		s.answerWhole(w, http.StatusBadGateway, node.Make(errors.What{
			Severity: errors.Warn, Context: errors.Context{Surface: "sentry", Region: "usage"},
			Title: "Sentry was not asked what it took", Why: err.Error(),
		}))
		return
	}
	writeJSON(w, http.StatusOK, usage)
}
