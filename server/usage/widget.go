package usage

// 「[Opus 5.6] What the usage widget on the phone draws (QNTX-App usage-widget/): a row for each thing that runs out, as it」
// 「[Opus 5.6] reads, and the step up or down of the one that was tapped.」

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	// 「[Opus 5.6] The phone names its own time zone, and not every machine a node is on has them.」
	_ "time/tzdata"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/sacred"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] WidgetPath answers the rows: GET ?zone=Europe/Amsterdam. POST {"row": "Azure", "by": 1} is a press on a max, and」
// 「[Opus 5.6] answers them as they are then.」
const WidgetPath = "/api/usage/widget"

// 「[Opus 5.6] WidgetRow is one row. Used is empty where nothing was read; Why is that something was not, whole.」
type WidgetRow struct {
	Name string `json:"name"`
	Used string `json:"used"`
	// 「[Opus 5.6] The max, and nothing where there is none or the line's end says it.」
	Of string `json:"of,omitempty"`
	// "instead that piece of text should show, when expanded"
	Says string `json:"says"`
	// 「[Opus 5.6] Of the whole, from 0 to 1: what was used, and what will have been when it starts over.」
	Share   float64 `json:"share"`
	Heading float64 `json:"heading"`
	// 「[Opus 5.6] PaidBefore is a usage paid for beforehand, which has colours of its own.」
	PaidBefore bool        `json:"paid_before,omitempty"`
	Keys       *WidgetKeys `json:"keys,omitempty"`
	Why        string      `json:"why,omitempty"`
}

// 「[Opus 5.6] WidgetKeys is what stands under a row that has a max: a step up, the max as it is, and a step down. No」
// 「[Opus 5.6] step down is a max that is off.」
type WidgetKeys struct {
	More string `json:"more"`
	Says string `json:"says"`
	Less string `json:"less,omitempty"`
}

// 「[Opus 5.6] widgetReads is one drawing of the rows: when, and in whose time.」
type widgetReads struct {
	now  time.Time
	zone *time.Location
}

const widgetDay = 24 * time.Hour

// 「[Opus 5.6] date is a day, and weekday one in the week to come; within a day either is a time.」
func (r widgetReads) date(at time.Time) string    { return r.when(at, "2 Jan") }
func (r widgetReads) weekday(at time.Time) string { return r.when(at, "Mon 15:04") }

func (r widgetReads) when(at time.Time, as string) string {
	if at.Sub(r.now) < widgetDay {
		as = "15:04"
	}
	return at.In(r.zone).Format(as)
}

// 「[Opus 5.6] heads is what will have been used at until, at this rate.」
func (r widgetReads) heads(used, perDay float64, until time.Time) float64 {
	return used + max(0, perDay)*max(0, until.Sub(r.now).Hours()/24)
}

// 「[Opus 5.6] runsOut is when most is reached at this rate; perDay is over 0.」
func (r widgetReads) runsOut(used, most, perDay float64) time.Time {
	return r.now.Add(time.Duration((most - used) / perDay * float64(widgetDay)))
}

func widgetShare(of, whole float64) float64 {
	if whole <= 0 {
		return 0
	}
	return min(1, max(0, of/whole))
}

// 「[Opus 5.6] widgetMoney is an amount, whole where it has no cents.」
func widgetMoney(n float64, currency string) string {
	sign, known := map[string]string{"USD": "$", "EUR": "€"}[currency]
	if !known {
		sign = currency + " "
	}
	cents := math.Round(n * 100)
	if math.Mod(cents, 100) == 0 {
		return sign + strconv.FormatFloat(cents/100, 'f', 0, 64)
	}
	return sign + strconv.FormatFloat(cents/100, 'f', 2, 64)
}

// 「[Opus 5.6] widgetCount is a count as short as it reads. It is cut and not rounded: one short of 5M is not 5M.」
func widgetCount(n int) string {
	short := func(one int, unit string) string {
		return strings.TrimSuffix(strconv.FormatFloat(float64(n/(one/10))/10, 'f', 1, 64), ".0") + unit
	}
	switch {
	case n >= 1_000_000:
		return short(1_000_000, "M")
	case n >= 10_000:
		return short(1_000, "k")
	}
	return strconv.Itoa(n)
}

// "in this specific case, it needs to say Sentry Errors because its about that specific limit"
func (s *Usage) widgetSentry(ctx context.Context, name, of string, r widgetReads) WidgetRow {
	row := WidgetRow{Name: name}
	quota, err := s.node.Sentry.All(ctx, of, r.now)
	if err != nil {
		s.logger.Named("usage").Errorw("A quota at Sentry was not read for the usage widget", "of", of, "error", err)
		row.Why = err.Error()
		return row
	}
	_, whole := s.node.Sentry.Period(r.now)
	took, most, perDay := float64(quota.Took), float64(quota.Of), float64(quota.PerDay)
	row.Used, row.Of = widgetCount(quota.Took), widgetCount(quota.Of)
	row.Share = widgetShare(took, most)
	row.Heading = widgetShare(r.heads(took, perDay, whole), most)
	back := "back " + r.date(whole)
	switch {
	case quota.Refused || quota.Took >= quota.Of:
		row.Share, row.Heading, row.Says = 1, 1, "out, "+back
	case r.heads(took, perDay, whole) >= most:
		row.Says = "runs out " + r.date(r.runsOut(took, most, perDay)) + ", " + back
	case quota.PerDay > 0:
		row.Says = widgetCount(int(r.heads(took, perDay, whole))) + " by " + r.date(whole)
	default:
		row.Says = "until " + r.date(whole)
	}
	return row
}

func (e Each) of(per string) float64 {
	return map[string]float64{Day: e.Day, Week: e.Week, Month: e.Month}[per]
}

// 「[Opus 5.6] widgetSpent is what was spent of a max, or of none, until it begins again.」
func (r widgetReads) widgetSpent(row *WidgetRow, spent, most, perDay float64, until, currency string, when func(time.Time) string) {
	row.Used = widgetMoney(spent, currency)
	if most > 0 {
		row.Of = widgetMoney(most, currency)
	}
	ends, err := time.Parse(time.RFC3339, until)
	if err != nil {
		row.Why = errors.Wrapf(err, "%s begins again at %q, which is no time", row.Name, until).Error()
		return
	}
	heads := r.heads(spent, perDay, ends)
	row.Share, row.Heading = widgetShare(spent, most), widgetShare(heads, most)
	row.Says = "until " + when(ends)
	if by := widgetMoney(heads, currency); by != row.Used {
		row.Says = by + " by " + when(ends)
	}
}

// 「[Opus 5.6] widgetCloud is a cloud against the max that was pressed last, which is the one the page draws too.」
func (r widgetReads) widgetCloud(name string, cloud Cloud) WidgetRow {
	row := WidgetRow{Name: name}
	if cloud.unsure || cloud.Currency == "" || (cloud.unsureDays && cloud.Rate != nil && cloud.Rate.Last != Month) {
		row.Why = cloud.Why
	}
	if cloud.Currency == "" {
		return row
	}
	per, spent, most, until, when := Month, cloud.Cost, cloud.Limit, cloud.Until, r.date
	if cloud.Rate != nil {
		per = cloud.Rate.Last
		spent, most = cloud.Rate.Took.of(per), cloud.Rate.Of.of(per)
		row.Keys = widgetKeys(most, per)
	}
	switch per {
	case Day:
		until = Began(Day, r.now).AddDate(0, 0, 1).Format(time.RFC3339)
	case Week:
		until, when = Began(Week, r.now).AddDate(0, 0, 7).Format(time.RFC3339), r.weekday
	}
	r.widgetSpent(&row, spent, most, cloud.PerDay, until, cloud.Currency, when)
	// 「[Opus 5.6] What the credit paid does not count towards the max, so it is said beside it.」
	if credit := cloud.Credit; credit != nil && credit.Left > 0 {
		row.Says = widgetMoney(credit.Paid.Day, cloud.Currency) + " today from credit, " + widgetMoney(credit.Left, cloud.Currency) + " left"
	}
	return row
}

// 「[Opus 5.6] A max is in dollars, whatever is billed in.」
func widgetKeys(most float64, per string) *WidgetKeys {
	if most <= 0 {
		return &WidgetKeys{More: "+$1", Says: "no max a " + per}
	}
	return &WidgetKeys{More: "+$1", Says: "max " + widgetMoney(most, "USD") + " a " + per, Less: "\u2212$1"}
}

// 「[Opus 5.6] widgetOwner is whom the one row of GitHub is of: the organization furthest along its max, or the one billed most」
// 「[Opus 5.6] where none has a max.」
func widgetOwner(owners []usageOwner) (usageOwner, bool) {
	if len(owners) == 0 {
		return usageOwner{}, false
	}
	along := func(one usageOwner) float64 {
		if one.Max == nil || *one.Max <= 0 {
			return -1
		}
		return one.Billed / *one.Max
	}
	return slices.MaxFunc(owners, func(a, b usageOwner) int {
		return cmp.Or(cmp.Compare(along(a), along(b)), cmp.Compare(a.Billed, b.Billed))
	}), true
}

func (r widgetReads) widgetGitHub(said usageGitHubSaid) WidgetRow {
	row := WidgetRow{Name: "GitHub", Why: said.Why}
	owner, billed := widgetOwner(said.Owners)
	if !billed {
		return row
	}
	if owner.Why != "" {
		row.Why = owner.Why
	}
	if owner.ReadAt == "" {
		return row
	}
	most := 0.0
	if owner.Max != nil {
		most = *owner.Max
	}
	r.widgetSpent(&row, owner.Billed, most, owner.PerDay, owner.Until, "USD", r.date)
	if most > 0 {
		row.Keys = widgetKeys(most, Month)
		// 「[Opus 5.6] GitHub's own budget is never taken away (budget.go), so the last dollar stays.」
		if most <= 1 {
			row.Keys.Less = ""
		}
	}
	return row
}

func (r widgetReads) widgetClaude(windows []usageWindow, why string) WidgetRow {
	row := WidgetRow{Name: "Claude", PaidBefore: true, Why: why}
	at := slices.IndexFunc(windows, func(one usageWindow) bool { return one.Name == usageClaude[0].name })
	if at < 0 {
		if why == "" {
			row.Why = "Claude Code said nothing of its week in the last " + strconv.Itoa(2*usageHoursDrawn) + " hours"
		}
		return row
	}
	week := windows[at]
	ends, err := time.Parse(time.RFC3339, week.Until)
	if err != nil {
		row.Why = errors.Wrapf(err, "the week of Claude Code ends at %q, which is no time", week.Until).Error()
		return row
	}
	if !r.now.Before(ends) {
		row.Why = "Claude Code said nothing since its week began again on " + ends.In(r.zone).Format("Mon 2 Jan 15:04")
		return row
	}
	percent := func(n float64) string { return strconv.FormatFloat(math.Round(n), 'f', 0, 64) + "%" }
	heads := r.heads(week.Used, week.PerDay, ends)
	row.Used, row.Share, row.Heading = percent(week.Used), widgetShare(week.Used, 100), widgetShare(heads, 100)
	switch {
	case week.Used >= 100:
		row.Says = "out, back " + r.weekday(ends)
	case heads >= 100:
		row.Says = "runs out " + r.weekday(r.runsOut(week.Used, 100, week.PerDay)) + ", back " + r.weekday(ends)
	case percent(heads) != row.Used:
		row.Says = percent(heads) + " by " + r.weekday(ends)
	default:
		row.Says = "until " + r.weekday(ends)
	}
	return row
}

// "i made a last change, then i think i want to lock in everything except small"
// 「[Opus 5.6] widgetRows is every row in the order it was locked in: Medium has room for the first three.」
func (s *Usage) widgetRows(req *http.Request, r widgetReads) []WidgetRow {
	var spans, failures WidgetRow
	var waits sync.WaitGroup
	for _, one := range []struct {
		into     *WidgetRow
		name, of string
	}{{&spans, "Sentry Spans", SentrySpans}, {&failures, "Sentry Errors", SentryErrors}} {
		waits.Add(1)
		sacred.Go("a quota at Sentry, for the usage widget", func() {
			defer waits.Done()
			*one.into = s.widgetSentry(req.Context(), one.name, one.of, r)
		})
	}
	clouds := s.cloudsNow(req.Context(), r.now)
	cloud := func(rows []WidgetRow, name string) []WidgetRow {
		if said, named := clouds[name]; named {
			return append(rows, r.widgetCloud(name, said))
		}
		return rows
	}
	github, err := s.usageGitHubNow(req.Context(), r.now)
	if err != nil {
		s.logger.Named("usage").Errorw("What GitHub bills was not read for the usage widget", "error", err)
		github.Why = err.Error()
	}
	windows, why := []usageWindow{}, ""
	store, err := s.node.StoreFor(req)
	if err == nil {
		windows, err = usageClaudeNow(store, r.now)
	}
	if err != nil {
		s.logger.Named("usage").Errorw("What Claude Code says of its week was not read for the usage widget", "error", err)
		why = err.Error()
	}
	waits.Wait()
	rows := cloud([]WidgetRow{spans, failures}, "Azure")
	rows = append(rows, r.widgetClaude(windows, why))
	rows = append(cloud(rows, "AWS"), r.widgetGitHub(github))
	return cloud(rows, "Google")
}

// "this widget is truly just for QNTX's Usage tracking"
// 「[Opus 5.6] HandleWidget answers the rows, and a press on one's max. No line names this path, so ROOT alone reaches it.」
func (s *Usage) HandleWidget(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && !s.node.Method(w, r, http.MethodGet) {
		return
	}
	named := r.URL.Query().Get("zone")
	zone, err := time.LoadLocation(named)
	if err != nil {
		s.usageRefused(w, governance.Say("that-is-no-time-zone", "zone", named), err)
		return
	}
	if r.Method == http.MethodPost && !s.widgetPressed(w, r) {
		return
	}
	now := s.usageTime()
	s.answer(w, map[string]any{"now": now.UTC().Format(time.RFC3339), "rows": s.widgetRows(r, widgetReads{now: now, zone: zone})})
}

// 「[Opus 5.6] widgetPressed is the max of a row a dollar more or less, kept where the page keeps it. False is a press that」
// 「[Opus 5.6] was not, and is answered so.」
func (s *Usage) widgetPressed(w http.ResponseWriter, r *http.Request) bool {
	var asked struct {
		Row string `json:"row"`
		By  int    `json:"by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&asked); err != nil || asked.Row == "" || (asked.By != 1 && asked.By != -1) {
		s.usageRefused(w, governance.Say("a-press-on-the-widget-names-a-row"), cmp.Or(err, errors.Newf("it said %q and %d", asked.Row, asked.By)))
		return false
	}
	s.widgetMu.Lock()
	defer s.widgetMu.Unlock()
	// 「[Opus 5.6] A press that reached the node is carried through, waited for or not.」
	ctx := context.WithoutCancel(r.Context())
	var refused string
	var err error
	if asked.Row == "GitHub" {
		refused, err = s.widgetMonth(ctx, asked.By)
	} else {
		refused, err = s.widgetRate(ctx, asked.Row, asked.By)
	}
	if err != nil {
		s.node.Failed(w, err, governance.Say("the-max-of-was-not-kept", "project", asked.Row), http.StatusInternalServerError)
		return false
	}
	if refused != "" {
		s.usageRefused(w, governance.Say("the-max-of-was-not-kept", "project", asked.Row), refused)
		return false
	}
	s.logger.Named("usage").Infow("A max was pressed on the widget", "row", asked.Row, "by", asked.By)
	return true
}

// 「[Opus 5.6] widgetRate steps the max of a cloud that was pressed last. Under a dollar it is off, as on the page.」
func (s *Usage) widgetRate(ctx context.Context, name string, by int) (refused string, err error) {
	sets := s.setsRate(name)
	if sets == nil {
		return "the node keeps no max of " + name, nil
	}
	cloud := s.cloudsNow(ctx, s.usageTime())[name]
	if cloud.Rate == nil {
		return "what " + name + " may cost was not read yet", nil
	}
	per := cloud.Rate.Last
	return sets(ctx, "", per, max(0, cloud.Rate.Of.of(per)+float64(by)))
}

// 「[Opus 5.6] widgetMonth steps the month's max of the organization the row is of, which GitHub keeps.」
func (s *Usage) widgetMonth(ctx context.Context, by int) (refused string, err error) {
	gh, asks := s.usageGitHub()
	if !asks {
		return "this node does not sign as the GitHub App", nil
	}
	said, err := s.usageGitHubNow(ctx, s.usageTime())
	if err != nil {
		return "", err
	}
	owner, billed := widgetOwner(said.Owners)
	if !billed || owner.Max == nil || *owner.Max <= 0 {
		return "no organization there has a max", nil
	}
	err = s.sayMonthMax(ctx, gh, owner.Name, func(stands int64) int64 {
		switch to := stands + int64(by); {
		case to < 1:
			refused = "the budget of " + owner.Name + " at GitHub is at its last dollar"
		case to > usageMonthMaxMost:
			refused = "the budget of " + owner.Name + " at GitHub is at the most it is said at here"
		default:
			return to
		}
		return stands
	})
	return refused, err
}
