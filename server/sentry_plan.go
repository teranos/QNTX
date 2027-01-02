package server

// "why can't the number be derived?"
//
// 「[Opus 5.6] How much Sentry takes in a period is Sentry's to say, and it says it on its pricing page: a table, in」
// 「[Opus 5.6] markdown, of what each plan holds. The node reads its plan's column. The number was a constant here, 2000,」
// 「[Opus 5.6] where the plan holds 5,000: on 1 January 2027 the node sent Sentry nothing more, with 2038 errors left.」
//
// 「[Opus 5.6] What Sentry took before it first refuses is not the quota: it refused after 5379 errors in October 2026」
// 「[Opus 5.6] and after 8475 in November, on the same plan.」

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/server/usage"
	errors "github.com/teranos/sacred-error"
)

const (
	// 「[Opus 5.6] sentryPlanPage is where Sentry says what each of its plans holds.」
	sentryPlanPage = "https://sentry.io/pricing/index.md"
	// 「[Opus 5.6] sentryPlanFor is how long what the page said stands, and sentryPlanAgain how soon a page that was not」
	// 「[Opus 5.6] read is asked for again. Until it is, what it last said stands.」
	sentryPlanFor    = 24 * time.Hour
	sentryPlanAgain  = 5 * time.Minute
	sentryPlanWithin = 10 * time.Second
	sentryPlanMost   = 1 << 20
)

// 「[Opus 5.6] sentryPlanRows is each quota the node asks after, by the row of it on the page.」
var sentryPlanRows = map[string]string{"errors": usage.SentryErrors, "spans": usage.SentrySpans}

// 「[Opus 5.6] sentryPlanRead is what the plan holds as the page last said it, by quota; when it is asked again; and why」
// 「[Opus 5.6] it was not read the last time it was asked. page is what reads it, and nil reads Sentry's own.」
type sentryPlanRead struct {
	sync.Mutex
	holds map[string]int
	again time.Time
	why   error
	page  func(context.Context) (string, error)
}

// 「[Opus 5.6] sentryMost is how much of a quota the node's plan at Sentry holds in one period. An error where the page was」
// 「[Opus 5.6] never read: no number stands in for it.」
func (s *QNTXServer) sentryMost(ctx context.Context, of string, now time.Time) (int, error) {
	s.sentryPlan.Lock()
	defer s.sentryPlan.Unlock()
	if !now.Before(s.sentryPlan.again) {
		holds, err := s.readSentryPlan(ctx)
		s.sentryPlan.why, s.sentryPlan.again = err, now.Add(sentryPlanFor)
		if err != nil {
			s.sentryPlan.again = now.Add(sentryPlanAgain)
			s.logger.Named("errors").Warnw("What the plan at Sentry holds was not read", "page", sentryPlanPage, "plan", s.sentryConfig.PlanNamed(), "error", err)
		} else {
			s.sentryPlan.holds = holds
		}
	}
	if most, said := s.sentryPlan.holds[of]; said {
		return most, nil
	}
	if s.sentryPlan.why != nil {
		return 0, s.sentryPlan.why
	}
	return 0, errors.Newf("%s says no quota of %s", sentryPlanPage, of)
}

func (s *QNTXServer) readSentryPlan(ctx context.Context) (map[string]int, error) {
	read := s.sentryPlan.page
	if read == nil {
		read = sentryPlanSaid
	}
	// 「[Opus 5.6] What is read stands for every one who asks, so one who leaves does not end it.」
	ctx, done := context.WithTimeout(context.WithoutCancel(ctx), sentryPlanWithin)
	defer done()
	page, err := read(ctx)
	if err != nil {
		return nil, err
	}
	return planHolds(page, s.sentryConfig.PlanNamed())
}

// 「[Opus 5.6] sentryPlanSaid is the page as Sentry answers it.」
func sentryPlanSaid(ctx context.Context) (string, error) {
	asked, err := http.NewRequestWithContext(ctx, http.MethodGet, sentryPlanPage, nil)
	if err != nil {
		return "", errors.Wrapf(err, "%s is no address", sentryPlanPage)
	}
	asked.Header.Set("Accept", "text/markdown")
	asked.Header.Set("User-Agent", "QNTX")
	answered, err := http.DefaultClient.Do(asked)
	if err != nil {
		return "", errors.Wrapf(err, "%s did not answer", sentryPlanPage)
	}
	defer answered.Body.Close()
	if answered.StatusCode != http.StatusOK {
		return "", errors.Newf("%s answered %d", sentryPlanPage, answered.StatusCode)
	}
	page, err := io.ReadAll(io.LimitReader(answered.Body, sentryPlanMost))
	return string(page), errors.Wrapf(err, "%s was not read whole", sentryPlanPage)
}

// 「[Opus 5.6] planHolds is what plan holds of each quota, from the table on page that has a column of its name. Every quota」
// 「[Opus 5.6] the node asks after is there, or the page is not read: it is not guessed at.」
func planHolds(page, plan string) (map[string]int, error) {
	holds, column := map[string]int{}, 0
	for line := range strings.Lines(page) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			column = 0
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for i := range cells {
			cells[i] = strings.Trim(cells[i], " *`")
			if i > 0 && strings.EqualFold(cells[i], plan) {
				column = i
			}
		}
		of, asked := sentryPlanRows[strings.ToLower(cells[0])]
		if _, said := holds[of]; !asked || said || column == 0 || column >= len(cells) {
			continue
		}
		most, err := planCount(cells[column])
		if err != nil {
			return nil, errors.Wrapf(err, "what %s holds of %s does not read", plan, of)
		}
		holds[of] = most
	}
	for _, of := range sentryPlanRows {
		if holds[of] == 0 {
			return nil, errors.Newf("no table says what %s holds of %s", plan, of)
		}
	}
	return holds, nil
}

// 「[Opus 5.6] planCount is a count as the page writes it: 5,000 or 5M.」
func planCount(said string) (int, error) {
	digits, one := strings.ReplaceAll(said, ",", ""), 1.0
	for unit, holds := range map[string]float64{"K": 1e3, "M": 1e6, "B": 1e9} {
		if cut, has := strings.CutSuffix(strings.ToUpper(digits), unit); has {
			digits, one = cut, holds
			break
		}
	}
	count, err := strconv.ParseFloat(digits, 64)
	if err != nil {
		return 0, errors.Newf("%q is no count", said)
	}
	if most := count * one; most >= 1 && most <= 1e15 {
		return int(most), nil
	}
	return 0, errors.Newf("%q is no count", said)
}
