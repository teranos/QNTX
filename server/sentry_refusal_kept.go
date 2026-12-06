package server

// "so it's not just Sentry wont accept errors anymore"
// "its like, We arent sending plugin errors anymore, and worse is we arent sending anything anymore, and there are gradations between."
//
// 「[Opus 5.5] What the node knows of Sentry refusing its errors is kept in its own records, so a restarted node」
// 「[Opus 5.5] still knows it: the node sends Sentry few errors (errors_sentry.go), and would otherwise not be told」
// 「[Opus 5.5] again for hours, while the island showed nothing of it.」

import (
	"time"

	"github.com/teranos/QNTX/internal/logger"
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
	logger.KeepRefusalWith(func(refused *logger.SentryRefusal) {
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
			s.logger.Named("errors").Warnw("Sentry refusing the node's errors was not kept", "error", err)
		}
	})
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
