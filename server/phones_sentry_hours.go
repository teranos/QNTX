package server

// "Is it right that we will hit quota yes or no?"
// "Why not say rate and when we would hit it"
// "And if we know rate, we can still say something about which project is the likely offender"
// "What happened to measuring by the hour and sparkline?"
// "Tallies are a cancer"
//
// 「[Fable 5.2] What each Sentry project took, hour by hour, as Sentry itself says it: the rows the island draws」
// 「[Fable 5.2] under the month's shade. A row is a project, its last 24 hours as a sparkline, and its rate an」
// 「[Fable 5.2] hour now. No total, and nothing the node counted itself.」

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/teranos/QNTX/internal/logger"
	errors "github.com/teranos/sacred-error"
)

const (
	// 「[Fable 5.2] sentryHoursDrawn is how many hours a row's sparkline covers, the last the hour now is in.」
	sentryHoursDrawn = 24
	// 「[Fable 5.2] sentryRateOver is how many of those hours, the latest, a project's rate now is taken over.」
	sentryRateOver = 6
)

// 「[Fable 5.2] projectSending is one project Sentry took errors of: each of its last hours, and its rate now.」
type projectSending struct {
	Project string
	Hours   [sentryHoursDrawn]int
	PerHour float64
}

// 「[Fable 5.2] hoursRead is what Sentry said a project took each hour, and when it was asked.」
type hoursRead struct {
	at    time.Time
	hours [sentryHoursDrawn]int
}

// 「[Fable 5.2] sentryHours is how many errors Sentry accepted of project in each of the last hours, the last」
// 「[Fable 5.2] the hour now is in. Asked again once what it said is sentryTookFor old, or of another hour.」
func (s *QNTXServer) sentryHours(ctx context.Context, project string, now time.Time) ([sentryHoursDrawn]int, error) {
	now = now.UTC()
	first := now.Truncate(time.Hour).Add(-(sentryHoursDrawn - 1) * time.Hour)
	s.sentryTookMu.Lock()
	read, asked := s.sentryHoursRead[project]
	s.sentryTookMu.Unlock()
	if asked && read.at.Truncate(time.Hour).Equal(now.Truncate(time.Hour)) && now.Sub(read.at) < sentryTookFor {
		return read.hours, nil
	}
	call := s.sentryCall
	if call == nil {
		if _, _, err := s.grantOf(reportSentryServer); err != nil {
			return read.hours, err
		}
		call = s.sentryToolCall
	}
	arguments := map[string]any{
		"dataset": "errors", "projectSlug": project, "interval": "1h",
		"start": first.Format(time.RFC3339), "end": now.Format(time.RFC3339),
	}
	if s.sentryConfig.Organization != "" {
		arguments["organizationSlug"] = s.sentryConfig.Organization
	}
	if s.sentryConfig.API != "" {
		arguments["regionUrl"] = s.sentryConfig.API
	}
	said, err := call(ctx, "find_dropped_events", arguments)
	if err != nil {
		return read.hours, errors.Wrapf(err, "Sentry was not asked what %s took each hour", project)
	}
	var answer struct {
		Accepted []struct {
			Start int64 `json:"start"`
			Count int   `json:"count"`
		} `json:"acceptedEvents"`
	}
	if err := json.Unmarshal(said, &answer); err != nil {
		return read.hours, errors.Wrapf(err, "what Sentry said %s took each hour does not read: %.300s", project, said)
	}
	var hours [sentryHoursDrawn]int
	for _, bucket := range answer.Accepted {
		hour := int(time.UnixMilli(bucket.Start).Sub(first) / time.Hour)
		if hour >= 0 && hour < sentryHoursDrawn {
			hours[hour] += bucket.Count
		}
	}
	s.sentryTookMu.Lock()
	if s.sentryHoursRead == nil {
		s.sentryHoursRead = map[string]hoursRead{}
	}
	s.sentryHoursRead[project] = hoursRead{at: now, hours: hours}
	s.sentryTookMu.Unlock()
	return hours, nil
}

// 「[Fable 5.2] perHourNow is a project's rate now: what Sentry took of it over the latest sentryRateOver hours,」
// 「[Fable 5.2] the hour now is in counted for as much of it as has passed.」
func perHourNow(hours [sentryHoursDrawn]int, now time.Time) float64 {
	took := 0
	for _, one := range hours[sentryHoursDrawn-sentryRateOver:] {
		took += one
	}
	now = now.UTC()
	over := float64(sentryRateOver-1) + now.Sub(now.Truncate(time.Hour)).Hours()
	return float64(took) / over
}

// 「[Fable 5.2] projectsSending is each project with a cap that Sentry took an error of in the latest」
// 「[Fable 5.2] sentryRateOver hours, the fastest now first.」
func (s *QNTXServer) projectsSending(ctx context.Context, now time.Time) ([]projectSending, error) {
	sending := []projectSending{}
	for project := range logger.SentryPerDay() {
		hours, err := s.sentryHours(ctx, project, now)
		if err != nil {
			return nil, err
		}
		if rate := perHourNow(hours, now); rate > 0 {
			sending = append(sending, projectSending{Project: project, Hours: hours, PerHour: rate})
		}
	}
	slices.SortFunc(sending, func(a, b projectSending) int {
		if a.PerHour != b.PerHour {
			if a.PerHour > b.PerHour {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Project, b.Project)
	})
	return sending, nil
}

// 「[Fable 5.2] sparkLevels is an hour drawn by how much Sentry took in it, against the most any hour drawn took.」
// 「[Fable 5.2] An hour it took nothing in is a dot: not the lowest bar, which is an hour it took something in.」
var sparkLevels = []rune("▁▂▃▄▅▆▇█")

const sparkNone = '·'

func sparkOf(hours [sentryHoursDrawn]int, most int) string {
	drawn := make([]rune, 0, sentryHoursDrawn)
	for _, took := range hours {
		if took <= 0 || most <= 0 {
			drawn = append(drawn, sparkNone)
			continue
		}
		level := int(math.Ceil(float64(took)/float64(most)*float64(len(sparkLevels)))) - 1
		drawn = append(drawn, sparkLevels[min(max(level, 0), len(sparkLevels)-1)])
	}
	return string(drawn)
}

// 「[Fable 5.2] perHourSaid is a rate as a row says it: one decimal under ten an hour, whole above.」
func perHourSaid(rate float64) string {
	if rate < 10 {
		return fmt.Sprintf("%.1f/h", rate)
	}
	return fmt.Sprintf("%.0f/h", rate)
}

// 「[Fable 5.2] sendingRows is a row for each project: its name, its hours on one scale, its rate now.」
func sendingRows(sending []projectSending) []string {
	most := 0
	for _, one := range sending {
		most = max(most, slices.Max(one.Hours[:]))
	}
	rows := make([]string, 0, len(sending))
	for _, one := range sending {
		rows = append(rows, fmt.Sprintf("%s %s %s", one.Project, sparkOf(one.Hours, most), perHourSaid(one.PerHour)))
	}
	return rows
}
