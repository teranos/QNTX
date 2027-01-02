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
	"strconv"
	"strings"
	"time"

	"github.com/teranos/QNTX/server/usage"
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

// 「[Opus 5.6] sentryAsked is what Sentry is asked the count of: its errors or its spans, of one project or of every one.」
type sentryAsked struct{ dataset, project string }

// 「[Opus 5.6] sentryCount is what Sentry counted from start on, for as long as it was asked to count in one.」
type sentryCount struct {
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
	Start   int64  `json:"start"`
	Count   int    `json:"count"`
}

// 「[Opus 5.6] overQuota is an event Sentry refused as its quota is used up. It says so of spans as span_usage_exceeded.」
func (c sentryCount) overQuota() bool {
	return c.Outcome == "rate_limited" && strings.HasSuffix(c.Reason, "usage_exceeded") && c.Count > 0
}

// 「[Opus 5.6] sentryCounted is what Sentry accepted and what it dropped since from, by every, which is 1h or 1d.」
func (s *QNTXServer) sentryCounted(ctx context.Context, of sentryAsked, every string, from, now time.Time) (accepted, dropped []sentryCount, err error) {
	call := s.sentryCall
	if call == nil {
		if _, _, err := s.grantOf(reportSentryServer); err != nil {
			return nil, nil, err
		}
		call = s.sentryToolCall
	}
	arguments := map[string]any{
		"dataset": of.dataset, "interval": every,
		"start": from.Format(time.RFC3339), "end": now.Format(time.RFC3339),
	}
	whose := "every project"
	if of.project != everySentryProject {
		whose = of.project
		arguments["projectSlug"] = s.sentryIDOf(of.project)
	}
	if s.sentryConfig.Organization != "" {
		arguments["organizationSlug"] = s.sentryConfig.Organization
	}
	if s.sentryConfig.API != "" {
		arguments["regionUrl"] = s.sentryConfig.API
	}
	said, err := call(ctx, "find_dropped_events", arguments)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "Sentry was not asked what %s of %s it took since %s", of.dataset, whose, from.Format(time.RFC3339))
	}
	var answer struct {
		Accepted []sentryCount `json:"acceptedEvents"`
		Dropped  []sentryCount `json:"droppedEvents"`
	}
	if err := json.Unmarshal(said, &answer); err != nil {
		return nil, nil, errors.Wrapf(err, "what Sentry said it took of the %s of %s does not read: %s", of.dataset, whose, said)
	}
	return answer.Accepted, answer.Dropped, nil
}

// 「[Fable 5.2] hoursRead is what Sentry said a project took each hour, and when it was asked.」
type hoursRead struct {
	at    time.Time
	hours [sentryHoursDrawn]int
	// 「[Opus 5.6] refused is that Sentry last refused some of it, its quota used up, and took none in an hour since.」
	refused bool
}

// 「[Fable 5.2] sentryHours is how many errors Sentry accepted of project in each of the last hours, the last」
// 「[Fable 5.2] the hour now is in.」
func (s *QNTXServer) sentryHours(ctx context.Context, project string, now time.Time) ([sentryHoursDrawn]int, error) {
	read, err := s.sentryHoursOf(ctx, sentryAsked{usage.SentryErrors, project}, now)
	return read.hours, err
}

// 「[Fable 5.2] Asked again once what it said is sentryTookFor old, or of another hour.」
func (s *QNTXServer) sentryHoursOf(ctx context.Context, of sentryAsked, now time.Time) (hoursRead, error) {
	now = now.UTC()
	first := now.Truncate(time.Hour).Add(-(sentryHoursDrawn - 1) * time.Hour)
	s.sentryTookMu.Lock()
	read, asked := s.sentryHoursRead[of]
	s.sentryTookMu.Unlock()
	if asked && read.at.Truncate(time.Hour).Equal(now.Truncate(time.Hour)) && now.Sub(read.at) < sentryTookFor {
		return read, nil
	}
	accepted, dropped, err := s.sentryCounted(ctx, of, "1h", first, now)
	if err != nil {
		return read, err
	}
	read = hoursRead{at: now}
	var latest time.Time
	for _, bucket := range accepted {
		if start := time.UnixMilli(bucket.Start); bucket.Count > 0 && start.After(latest) {
			latest = start
		}
		hour := int(time.UnixMilli(bucket.Start).Sub(first) / time.Hour)
		if hour >= 0 && hour < sentryHoursDrawn {
			read.hours[hour] += bucket.Count
		}
	}
	// 「[Opus 5.6] What was refused before the quota was whole again says nothing of the one that stands.」
	if from, _ := sentryPeriod(now); from.After(latest) {
		latest = from
	}
	read.refused = slices.ContainsFunc(dropped, func(one sentryCount) bool {
		return one.overQuota() && !time.UnixMilli(one.Start).Before(latest)
	})
	s.sentryTookMu.Lock()
	if s.sentryHoursRead == nil {
		s.sentryHoursRead = map[sentryAsked]hoursRead{}
	}
	s.sentryHoursRead[of] = read
	s.sentryTookMu.Unlock()
	return read, nil
}

// "Nowhere do I see how many days we have until we run out"
// "Could be tomorrow, tonight, in two weeks"
// "You own making sure we don't hit sentry usage before January 11th?"
// 「[Fable 5.2] sentryPeriodDay is the day of the month Sentry's quota is whole again: the 11th.」
const sentryPeriodDay = 11

// 「[Fable 5.2] sentryPeriod is the quota period now is in: from the latest 11th to the next, in UTC.」
func sentryPeriod(now time.Time) (from, to time.Time) {
	now = now.UTC()
	from = time.Date(now.Year(), now.Month(), sentryPeriodDay, 0, 0, 0, 0, time.UTC)
	if now.Before(from) {
		from = from.AddDate(0, -1, 0)
	}
	return from, from.AddDate(0, 1, 0)
}

// 「[Fable 5.2] periodRead is what Sentry said a project took this quota period, and when it was asked.」
type periodRead struct {
	at   time.Time
	took int
}

// 「[Fable 5.2] sentryPeriodTook is how many Sentry accepted since its quota period began, as Sentry says it. Asked」
// 「[Fable 5.2] again once what it said is sentryTookFor old.」
func (s *QNTXServer) sentryPeriodTook(ctx context.Context, of sentryAsked, now time.Time) (int, error) {
	now = now.UTC()
	from, _ := sentryPeriod(now)
	s.sentryTookMu.Lock()
	read, asked := s.sentryPeriodRead[of]
	s.sentryTookMu.Unlock()
	if asked && !read.at.Before(from) && now.Sub(read.at) < sentryTookFor {
		return read.took, nil
	}
	accepted, _, err := s.sentryCounted(ctx, of, "1d", from, now)
	if err != nil {
		return 0, err
	}
	took := 0
	for _, bucket := range accepted {
		if !time.UnixMilli(bucket.Start).Before(from) {
			took += bucket.Count
		}
	}
	s.sentryTookMu.Lock()
	if s.sentryPeriodRead == nil {
		s.sentryPeriodRead = map[sentryAsked]periodRead{}
	}
	s.sentryPeriodRead[of] = periodRead{at: now, took: took}
	s.sentryTookMu.Unlock()
	return took, nil
}

// 「[Fable 5.2] everySentryProject asks Sentry of the whole organization: no project is named.」
const everySentryProject = ""

// 「[Fable 5.2] sentryTookThisPeriod is what Sentry accepted since the period began of every project of the」
// 「[Fable 5.2] organization: the quota is the organization's, and projects the node never sends to take from it.」
// 「[Fable 5.2] On 14 December 2026 Sentry said 1211 of the organization and 1172 of qntx-go, qntx-app and」
// 「[Fable 5.2] qntx-island together.」
func (s *QNTXServer) sentryTookThisPeriod(ctx context.Context, now time.Time) (int, error) {
	return s.sentryPeriodTook(ctx, sentryAsked{usage.SentryErrors, everySentryProject}, now)
}

// 「[Fable 5.2] sentryPeriodAskedAt is when Sentry was asked what errors the period took, of the project asked longest」
// 「[Fable 5.2] ago: what the node sent since is in none of what Sentry said. now where nothing was asked.」
func (s *QNTXServer) sentryPeriodAskedAt(now time.Time) time.Time {
	s.sentryTookMu.Lock()
	defer s.sentryTookMu.Unlock()
	asked := now.UTC()
	for of, read := range s.sentryPeriodRead {
		if of.dataset == usage.SentryErrors && read.at.Before(asked) {
			asked = read.at
		}
	}
	return asked
}

// 「[Fable 5.2] runsOutBeforeWhole is whether Sentry takes no more before its quota is whole again: it is out, or at」
// 「[Fable 5.2] the rate it is taking now it will be. took and perHour are Sentry's own, as for runsOutSaid.」
// 「[Opus 5.6] most is what the quota holds; where that is not known, 0, neither is this.」
func runsOutBeforeWhole(took, most int, perHour float64, now time.Time) bool {
	if most == 0 {
		return false
	}
	left := most - took
	if left <= 0 {
		return true
	}
	if perHour <= 0 {
		return false
	}
	_, whole := sentryPeriod(now)
	return now.UTC().Add(time.Duration(float64(left) / perHour * float64(time.Hour))).Before(whole)
}

// 「[Fable 5.2] runsOutSaid is when Sentry takes no more, at the rate it is taking now: the day and how many days」
// 「[Fable 5.2] from now, or hours inside two days. took is what Sentry accepted this period and perHour every」
// 「[Fable 5.2] project's rate now together, both Sentry's own. Empty where nothing is being taken.」
// 「[Opus 5.6] Empty too where what the quota holds, most, is not known.」
func runsOutSaid(took, most int, perHour float64, now time.Time) string {
	now = now.UTC()
	_, whole := sentryPeriod(now)
	again := fmt.Sprintf("%d %s", whole.Day(), whole.Month().String()[:3])
	left := most - took
	switch {
	case most == 0:
		return ""
	case left <= 0:
		return "Sentry is out until " + again
	case perHour <= 0:
		return ""
	}
	in := time.Duration(float64(left) / perHour * float64(time.Hour))
	out := now.Add(in)
	switch {
	case !out.Before(whole):
		return "Sentry lasts to " + again
	case in < time.Hour:
		return "Sentry runs out within the hour"
	case in < 48*time.Hour:
		return fmt.Sprintf("Sentry runs out in %d hours", int(in.Hours()))
	}
	return fmt.Sprintf("Sentry runs out %d %s, in %d days", out.Day(), out.Month().String()[:3], int(in.Hours()/24))
}

// "Slot 1 right side of symbol, leftside of camera inset. / Here is space for two rows of short text"
// "Sentry Usage / 1200/2000" and, right of the camera, "140 per day / 6 days till quota"
// 「[Fable 5.2] usageSaid is slot 1 of the expanded island (ios-common, head and side): left of the camera what」
// 「[Fable 5.2] Sentry took of the quota period, 12 characters a line at most; right of it what Sentry took of」
// 「[Opus 5.5] the whole organization in the last 24 hours, and how long until the quota at that, 18 at most.」
// 「[Opus 5.6] Where what the quota holds, most, is not known, it says what was taken and when it is whole again.」
func usageSaid(took, most, perDay int, now time.Time) (head, side []string) {
	now = now.UTC()
	_, whole := sentryPeriod(now)
	again := fmt.Sprintf("%d %s", whole.Day(), whole.Month().String()[:3])
	head = []string{"Sentry Usage", fmt.Sprintf("%d/%d", took, most)}
	said := fmt.Sprintf("%d per day", perDay)
	if most == 0 {
		return []string{"Sentry Usage", strconv.Itoa(took)}, []string{said, "until " + again}
	}
	left := most - took
	switch {
	case left <= 0:
		return head, []string{said, "out until " + again}
	case perDay <= 0:
		return head, []string{said, "lasts to " + again}
	}
	in := time.Duration(float64(left) / float64(perDay) * float64(24*time.Hour))
	switch {
	case !now.Add(in).Before(whole):
		return head, []string{said, "lasts to " + again}
	case in < time.Hour:
		return head, []string{said, "out within 1 hour"}
	case in < 48*time.Hour:
		return head, []string{said, fmt.Sprintf("%d h till quota", int(in.Hours()))}
	}
	return head, []string{said, fmt.Sprintf("%d days till quota", int(in.Hours()/24))}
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
	for _, project := range s.sentryCapped() {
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
