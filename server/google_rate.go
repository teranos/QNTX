package server

// "a limit on that project in a limit on _that project_"
// "i think i just want to present to a user one currency, USD in this case"
// 「[Opus 5.6] The max a day, a week and a month of each project at Google, and of the billing account: kept beside the」
// 「[Opus 5.6] limits the node already halts on, in dollars, and weighed in what Google bills in. The node halts what it」
// 「[Opus 5.6] spends itself. What runs in another project it cannot stop, so of that it mails ROOT.」

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/usage"
	errors "github.com/teranos/sacred-error"
)

const (
	googleWeekLimitLineSubject = "GOOGLE-WEEK-LIMIT"
	// 「[Opus 5.6] googleDollarLineSubject is what Google bills a dollar at, in the currency the account is billed in.」
	googleDollarLineSubject = "GOOGLE-DOLLAR"
	// 「[Opus 5.6] googleDollarStands is how long that is taken as read.」
	googleDollarStands = 12 * time.Hour
	// 「[Opus 5.6] googlePricedService is Compute Engine in Google's catalog: a price of any service says the rate.」
	googlePricedService = "services/6F81-5844-456A"
	// 「[Opus 5.6] googleItemProject is a project on the billing account in which the node spends nothing itself.」
	googleItemProject = "project"
	googleInDollars   = "USD"
)

// 「[Opus 5.6] googleLimitSubjects is the line each max is kept in.」
var googleLimitSubjects = map[string]string{usage.Day: googleDayLimitLineSubject, usage.Week: googleWeekLimitLineSubject, usage.Month: googleLimitLineSubject}

// 「[Opus 5.6] googleMost is a max as ROOT set it. No currency is the one Google bills in, as every limit was before.」
type googleMost struct {
	amount   float64
	currency string
	// 「[Opus 5.6] meter is the budget that counts it, said on the lines of the billing account.」
	meter string
	at    time.Time
}

// 「[Opus 5.6] googleItemMost is ROOT's newest max of subject on item. A line naming no item is the node's.」
func (s *QNTXServer) googleItemMost(subject, item string) (googleMost, error) {
	lines, err := s.googleCostLines(subject)
	if err != nil {
		return googleMost{}, err
	}
	for _, line := range lines {
		text := func(name string) string { held, _ := line.Attributes[name].(string); return held }
		if cmp.Or(text("item"), googleNodeItem) != item {
			continue
		}
		amount, _ := line.Attributes["amount"].(float64)
		return googleMost{amount: amount, currency: text("currency"), meter: text("meter"), at: line.Timestamp}, nil
	}
	return googleMost{}, nil
}

// 「[Opus 5.6] googleDollar is what Google bills a dollar at, and when that was read; 0 is not read yet.」
func (s *QNTXServer) googleDollar() (perDollar float64, at time.Time, err error) {
	lines, err := s.googleCostLines(googleDollarLineSubject)
	if err != nil || len(lines) == 0 {
		return 0, at, err
	}
	perDollar, _ = lines[0].Attributes["per_dollar"].(float64)
	return perDollar, lines[0].Timestamp, nil
}

// 「[Opus 5.6] billed is the max in the currency Google bills in, and dollars that in dollars.」
func (m googleMost) billed(perDollar float64) (float64, error) {
	if m.currency == "" || m.amount == 0 {
		return m.amount, nil
	}
	if perDollar <= 0 {
		return 0, errors.Newf("a max of %.2f %s stands, and what Google bills a dollar at is not read", m.amount, m.currency)
	}
	return m.amount * perDollar, nil
}

func (m googleMost) dollars(perDollar float64) float64 {
	if m.currency == googleInDollars || perDollar <= 0 {
		return m.amount
	}
	return math.Round(m.amount/perDollar*100) / 100
}

// 「[Opus 5.6] googleMosts is each max of item, by its length.」
func (s *QNTXServer) googleMosts(item string) (map[string]googleMost, error) {
	mosts := map[string]googleMost{}
	for per, subject := range googleLimitSubjects {
		most, err := s.googleItemMost(subject, item)
		if err != nil {
			return nil, err
		}
		mosts[per] = most
	}
	return mosts, nil
}

// 「[Opus 5.6] googleReached is what spent of a max has reached the share a halt is at.」
type googleReached struct {
	per, currency string
	spent, of     float64
}

// 「[Opus 5.6] when is the span of it as a sentence says it, and until when that lasts.」
func (r googleReached) when() (in, until string) {
	switch r.per {
	case usage.Day:
		return " today", " until tomorrow"
	case usage.Week:
		return " this week", " until Monday"
	}
	return " this month", ""
}

// 「[Opus 5.6] googleReachedOf is the first of mosts that what meter counted has reached, nil being none.」
func (s *QNTXServer) googleReachedOf(meter string, mosts map[string]googleMost) (*googleReached, error) {
	perDollar, _, err := s.googleDollar()
	if err != nil {
		return nil, err
	}
	for _, per := range []string{usage.Month, usage.Week, usage.Day} {
		of, err := mosts[per].billed(perDollar)
		if err != nil {
			return nil, err
		}
		if of <= 0 {
			continue
		}
		spent, on, err := s.googleSpentOn(meter, per)
		if err != nil {
			return nil, err
		}
		if spent >= of*googleHaltsAt {
			return &googleReached{per: per, currency: on.currency, spent: spent, of: of}, nil
		}
	}
	return nil, nil
}

// 「[Opus 5.6] googleSpentOn is what the budget of id counted in the day, week or month now is in, and its newest」
// 「[Opus 5.6] report. A month is Google's own, as the budget says it.」
func (s *QNTXServer) googleSpentOn(id, per string) (spent float64, on googleBudgetReport, err error) {
	reports, err := s.googleEveryBudgetReport()
	if err != nil {
		return 0, on, err
	}
	slices.SortStableFunc(reports, func(a, b googleBudgetReport) int { return a.published.Compare(b.published) })
	counted := make([]usage.GoogleReport, 0, len(reports))
	for _, report := range reports {
		if report.id == id {
			on = report
		}
		counted = append(counted, report.forUsage())
	}
	if per == usage.Month {
		return on.cost, on, nil
	}
	return usage.SpentSince(counted, id, usage.Began(per, googleNow())), on, nil
}

func (r googleBudgetReport) forUsage() usage.GoogleReport {
	return usage.GoogleReport{Budget: r.id, Name: r.name, Currency: r.currency, Since: r.since, Cost: r.cost, Published: r.published}
}

// 「[Opus 5.6] googleAccount is the billing account the costs are read of, by its name at Google. Empty is none.」
func (s *QNTXServer) googleAccount() (string, error) {
	lines, err := s.googleCostLines(googleCostsLineSubject)
	if err != nil || len(lines) == 0 {
		return "", err
	}
	account, _ := lines[0].Attributes["billing_account"].(string)
	if account == "" {
		return "", errors.Newf("%s line %s names no billing account", googleCostsLineSubject, lines[0].ID)
	}
	return account, nil
}

// 「[Opus 5.6] wholeMonth is the budget that counts a month of everything billed to the account.」
func wholeMonth(set []googleBudgetSet) (googleBudgetSet, bool) {
	at := slices.IndexFunc(set, func(one googleBudgetSet) bool { return len(one.projects) == 0 && one.period == "MONTH" })
	if at < 0 {
		return googleBudgetSet{}, false
	}
	return set[at], true
}

// 「[Opus 5.6] googleProjectItems is each project of the account the node meters and spends nothing in itself.」
func (s *QNTXServer) googleProjectItems() ([]googleSpendItem, error) {
	lines, err := s.googleCostLines(googleSpendLineSubject)
	if err != nil {
		return nil, err
	}
	var items []googleSpendItem
	for _, line := range lines {
		text := func(name string) string { held, _ := line.Attributes[name].(string); return held }
		if text("kind") != googleItemProject || slices.ContainsFunc(items, func(one googleSpendItem) bool { return one.name == text("item") }) {
			continue
		}
		items = append(items, googleSpendItem{name: text("item"), kind: googleItemProject, budget: text("budget"),
			project: googleProject{ProjectID: text("project_id"), ProjectNumber: text("project_number")}})
	}
	return items, nil
}

// 「[Opus 5.6] googleEveryItem is what the node spends, and the projects it spends nothing in.」
func (s *QNTXServer) googleEveryItem() ([]googleSpendItem, error) {
	spends, err := s.googleSpendItems()
	if err != nil {
		return nil, err
	}
	others, err := s.googleProjectItems()
	return append(spends, others...), err
}

// 「[Opus 5.6] googleProjectsOn is the id of every project billed to account.」
func googleProjectsOn(ctx context.Context, token, account string) ([]string, error) {
	projects := []string{}
	for next := ""; ; {
		var page struct {
			Projects []struct {
				ProjectID string `json:"projectId"`
				Billed    bool   `json:"billingEnabled"`
			} `json:"projectBillingInfo"`
			Next string `json:"nextPageToken"`
		}
		if err := googleCall(ctx, token, http.MethodGet, googleBilling+"/v1/"+account+"/projects?pageToken="+url.QueryEscape(next), nil, &page); err != nil {
			return nil, errors.Wrapf(err, "the projects billed to %s were not read", account)
		}
		for _, one := range page.Projects {
			if one.Billed {
				projects = append(projects, one.ProjectID)
			}
		}
		if next = page.Next; next == "" {
			return projects, nil
		}
	}
}

// 「[Opus 5.6] meterTheRest makes the meter of each project of account that has none, on ROOT's token, for the node may」
// 「[Opus 5.6] read the account's budgets and make none. It says how many it made.」
func (s *QNTXServer) meterTheRest(ctx context.Context, token, account, topic, by string) (made int, err error) {
	projects, err := googleProjectsOn(ctx, token, account)
	if err != nil {
		return 0, err
	}
	items, err := s.googleEveryItem()
	if err != nil {
		return 0, err
	}
	for _, id := range projects {
		if slices.ContainsFunc(items, func(one googleSpendItem) bool { return one.project.ProjectID == id }) {
			continue
		}
		var read struct {
			Name string `json:"name"`
		}
		if err := googleCall(ctx, token, http.MethodGet, googleProjects+"/v3/projects/"+url.PathEscape(id), nil, &read); err != nil {
			return made, errors.Wrapf(err, "the project %s was not read, so nothing meters it", id)
		}
		item := googleSpendItem{name: "projects/" + id, kind: googleItemProject, project: googleProject{ProjectID: id, ProjectNumber: strings.TrimPrefix(read.Name, "projects/")}}
		if item.budget, err = meterProject(ctx, token, account, topic, "qntx "+id, item.project); err != nil {
			return made, err
		}
		if err := s.keepSpendItem(item, by); err != nil {
			return made, err
		}
		made++
	}
	return made, nil
}

// 「[Opus 5.6] readGoogleAccount reads which projects are billed to the account, and what Google bills a dollar at. What」
// 「[Opus 5.6] did not come through is said in Usage until it does.」
func (s *QNTXServer) readGoogleAccount(ctx context.Context) (err error) {
	defer func() {
		s.googleHaltMu.Lock()
		defer s.googleHaltMu.Unlock()
		if s.googleAccountWhy = ""; err != nil {
			s.googleAccountWhy = err.Error()
		}
	}()
	account, err := s.googleAccount()
	if err != nil || account == "" {
		return err
	}
	token, err := s.usageGoogleToken(ctx)
	if err != nil {
		return err
	}
	if err := s.readGoogleDollar(ctx, token); err != nil {
		return err
	}
	projects, err := googleProjectsOn(ctx, token, account)
	if err != nil {
		return err
	}
	s.googleHaltMu.Lock()
	s.googleAccountProjects = projects
	s.googleHaltMu.Unlock()
	return nil
}

// 「[Opus 5.6] readGoogleDollar keeps the rate Google's own prices are converted at, what it adds for billing in」
// 「[Opus 5.6] another currency included.」
func (s *QNTXServer) readGoogleDollar(ctx context.Context, token string) error {
	_, at, err := s.googleDollar()
	if err != nil || time.Since(at) < googleDollarStands {
		return err
	}
	s.googleHaltMu.Lock()
	whole, found := wholeMonth(s.googleBudgetsSet)
	s.googleHaltMu.Unlock()
	if !found || whole.currency == "" {
		return nil
	}
	var priced struct {
		SKUs []struct {
			Pricing []struct {
				Rate float64 `json:"currencyConversionRate"`
			} `json:"pricingInfo"`
		} `json:"skus"`
	}
	if err := googleCall(ctx, token, http.MethodGet, googleBilling+"/v1/"+googlePricedService+"/skus?pageSize=1&currencyCode="+url.QueryEscape(whole.currency), nil, &priced); err != nil {
		return errors.Wrapf(err, "what Google bills a dollar at in %s was not read", whole.currency)
	}
	for _, sku := range priced.SKUs {
		for _, price := range sku.Pricing {
			if price.Rate <= 0 {
				continue
			}
			if refused := s.keepGoogleCostLine(googleDollarLineSubject, "read", "google", map[string]any{"currency": whole.currency, "per_dollar": price.Rate}); refused != nil {
				return errors.New(refused.Says)
			}
			return nil
		}
	}
	return errors.Newf("Google's prices in %s name no rate", whole.currency)
}

// 「[Opus 5.6] usageMax is the maxes of item in dollars, and which was pressed last.」
func (s *QNTXServer) usageMax(item string, perDollar float64) (usage.Max, error) {
	mosts, err := s.googleMosts(item)
	if err != nil {
		return usage.Max{}, err
	}
	said, newest := usage.Max{Last: usage.Month}, time.Time{}
	for _, per := range usage.Pers {
		if mosts[per].at.After(newest) {
			said.Last, newest = per, mosts[per].at
		}
	}
	said.Of = usage.Each{Day: mosts[usage.Day].dollars(perDollar), Week: mosts[usage.Week].dollars(perDollar), Month: mosts[usage.Month].dollars(perDollar)}
	return said, nil
}

// 「[Opus 5.6] usageSetsGoogle keeps a max ROOT pressed, on a project or on the billing account. One nothing counts is」
// 「[Opus 5.6] refused: it would stand there and never be reached.」
func (s *QNTXServer) usageSetsGoogle(ctx context.Context, project, per string, amount float64) (string, error) {
	account, err := s.googleAccount()
	if err != nil {
		return "", err
	}
	perDollar, _, err := s.googleDollar()
	if err != nil {
		return "", err
	}
	if account == "" || perDollar <= 0 {
		return governance.Say("what-google-bills-is-not-read-yet"), nil
	}
	line := map[string]any{"amount": amount, "currency": googleInDollars, "item": account}
	if project == "" {
		s.googleHaltMu.Lock()
		whole, found := wholeMonth(s.googleBudgetsSet)
		s.googleHaltMu.Unlock()
		if !found {
			return governance.Say("what-google-bills-is-not-read-yet"), nil
		}
		line["meter"] = whole.id
	} else {
		items, err := s.googleEveryItem()
		if err != nil {
			return "", err
		}
		at := slices.IndexFunc(items, func(one googleSpendItem) bool { return one.project.ProjectID == project })
		if at < 0 || items[at].budget == "" {
			return governance.Say("nothing-counts-what-costs-yet", "project", project), nil
		}
		line["item"] = items[at].name
	}
	by := "root"
	if admitted, ok := auth.AdmissionFrom(ctx); ok && admitted.Identity != "" {
		by = admitted.Identity
	}
	if refused := s.keepGoogleCostLine(googleLimitSubjects[per], "set", by, line); refused != nil {
		return "", errors.New(refused.Says)
	}
	s.googleHaltChanged()
	return "", nil
}

// 「[Opus 5.6] googleProjectsReached mails ROOT once when a project the node cannot stop reached a max of its own.」
func (s *QNTXServer) googleProjectsReached() {
	items, err := s.googleProjectItems()
	if err != nil {
		s.logger.Errorw("The projects at Google were not read to say which reached its max", "error", err)
		return
	}
	for _, item := range items {
		mosts, err := s.googleMosts(item.name)
		var reached *googleReached
		if err == nil {
			reached, err = s.googleReachedOf(item.meter(), mosts)
		}
		if err != nil {
			s.logger.Errorw("Whether a project at Google reached its max was not read", "project", item.project.ProjectID, "error", err)
			continue
		}
		s.googleHaltMu.Lock()
		if s.googleHalted == nil {
			s.googleHalted = map[string]bool{}
		}
		told := s.googleHalted[item.name]
		s.googleHalted[item.name] = reached != nil
		s.googleHaltMu.Unlock()
		if reached == nil || told {
			continue
		}
		in, _ := reached.when()
		s.tellGoogleOutcome(googleOutcomeMail(item.project.ProjectID+" is near its max at Google Cloud",
			fmt.Sprintf("It has spent %.2f %s%s, of a max of %.2f. The node does not stop what runs there: it goes on costing.\n", reached.spent, reached.currency, in, reached.of)))
	}
}
