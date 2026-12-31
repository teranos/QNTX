package server

// "to me it seems like usage things should be in their own go subpackage, not all in server all the time"
// 「[Opus 5.6] What server/usage takes of the node: its database, its GitHub, and what it reads of Sentry, Google and the」
// 「[Opus 5.6] logins to Claude.」

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/teranos/QNTX/internal/logger"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/usage"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] theUsage is the node's usage, made on first use.」
func (s *QNTXServer) theUsage() *usage.Usage {
	s.usageOnce.Do(func() {
		s.usage = usage.New(usage.Node{
			Context: s.ctx, Logger: s.logger, DB: s.nodeDB,
			StoreFor: s.storeFor, GitHub: s.usageGitHub, Sentry: usageSentry{s}, Google: s.usageGoogle,
			Logins:        func(now time.Time) (any, error) { return s.yearLogins(now) },
			IdentityToken: s.nodeIdentityToken,
			GoogleToken:   s.usageGoogleToken, GoogleRate: s.usageSetsGoogle, Tell: s.usageTells,
			DID:    func() string { return s.nodeDID.DID },
			Method: requireMethod,
			Failed: func(w http.ResponseWriter, err error, context string, status int) {
				writeWrappedError(w, s.logger, err, context, status)
			},
			Whole: s.answerWhole,
		})
	})
	return s.usage
}

// 「[Opus 5.6] usageGitHub is the node's own GitHubService, where the node signs as the GitHub App.」
func (s *QNTXServer) usageGitHub() (usage.Asker, bool) {
	if s.authHandler == nil {
		return nil, false
	}
	if _, err := s.authHandler.GitHubAppToken(); err != nil {
		return nil, false
	}
	return s.gitHubService(), true
}

func (s *QNTXServer) jobRan(ctx context.Context, event string, body []byte) error {
	return s.theUsage().JobRan(ctx, event, body)
}

// 「[Opus 5.6] usageGoogle is what the node read of its costs at Google; nil is that they are not connected.」
func (s *QNTXServer) usageGoogle() (*usage.Google, error) {
	wired, err := s.googleCostsWired()
	if err != nil || !wired {
		return nil, err
	}
	account, err := s.googleAccount()
	if err != nil {
		return nil, err
	}
	perDollar, _, err := s.googleDollar()
	if err != nil {
		return nil, err
	}
	s.googleHaltMu.Lock()
	set, called, billed, why := s.googleBudgetsSet, s.googleAccountCalled, s.googleAccountProjects, s.googleAccountWhy
	s.googleHaltMu.Unlock()
	read := &usage.Google{Called: called, PerDollar: perDollar, Why: why}
	if set == nil {
		return read, nil
	}
	if read.Max, err = s.usageMax(account, perDollar); err != nil {
		return nil, err
	}
	// 「[Opus 5.6] Until ROOT says a max a month of the account, the budget set at Google is what halts, and what is said.」
	if whole, found := wholeMonth(set); found && read.Max.Of.Month == 0 {
		read.Max.Of.Month = googleMost{amount: whole.amount}.dollars(perDollar)
	}
	read.Budgets = []usage.GoogleBudget{}
	for _, one := range set {
		read.Budgets = append(read.Budgets, usage.GoogleBudget{ID: one.id, Currency: one.currency, Period: one.period, Whole: len(one.projects) == 0})
	}
	reports, err := s.googleEveryBudgetReport()
	if err != nil {
		return nil, err
	}
	for _, one := range reports {
		read.Reports = append(read.Reports, one.forUsage())
	}
	items, err := s.googleEveryItem()
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		most, err := s.usageMax(item.name, perDollar)
		if err != nil {
			return nil, errors.Wrapf(err, "the max of %s was not read", item.name)
		}
		read.Projects = append(read.Projects, usage.GoogleProject{Name: item.project.ProjectID, Budget: item.meter(), Max: most})
	}
	// 「[Opus 5.6] A project nothing meters yet is there, its cost unknown.」
	for _, id := range billed {
		if !slices.ContainsFunc(read.Projects, func(one usage.GoogleProject) bool { return one.Name == id }) {
			read.Projects = append(read.Projects, usage.GoogleProject{Name: id, Max: usage.Max{Last: usage.Month}})
		}
	}
	return read, nil
}

// 「[Opus 5.6] usageGoogleToken is the node let in at Google as its own service account.」
func (s *QNTXServer) usageGoogleToken(ctx context.Context) (string, error) {
	kept, held, err := s.googleLine()
	if err != nil {
		return "", err
	}
	if !held {
		return "", errors.New("the node is not connected to Google Cloud")
	}
	i, err := s.theIssuer()
	if err != nil {
		return "", err
	}
	return s.googleAccessToken(ctx, i, kept)
}

// 「[Opus 5.6] usageTells mails ROOT, from the node.」
func (s *QNTXServer) usageTells(ctx context.Context, subject, said string) error {
	root, found, err := s.authHandler.RootUser()
	if err != nil {
		return errors.Wrap(err, "the ROOT User was not read")
	}
	if !found {
		return errors.New("there is no ROOT User to mail")
	}
	_, _, err = s.nodeMailer.SendAsNode(ctx, root.ID, services.DrawnNodeMail("usage", subject, said))
	return errors.Wrapf(err, "ROOT was not mailed %q", subject)
}

// 「[Opus 5.6] usageSentry is what the node reads of Sentry, as usage asks it.」
type usageSentry struct{ s *QNTXServer }

func (u usageSentry) Capped() []string                          { return u.s.sentryCapped() }
func (u usageSentry) Period(now time.Time) (from, to time.Time) { return sentryPeriod(now) }
func (u usageSentry) RaisedBy() int                             { return sentryRaisedBy }

func (u usageSentry) Took(ctx context.Context, now time.Time) (int, error) {
	return u.s.sentryTookThisPeriod(ctx, now)
}

// 「[Opus 5.6] sentrySpansPerMonth is the most spans Sentry takes in one period on this plan: https://sentry.io/pricing, read on」
// 「[Opus 5.6] 28 December 2026.」
const sentrySpansPerMonth = 5_000_000

func (u usageSentry) All(ctx context.Context, of string, now time.Time) (usage.SentryQuota, error) {
	most := map[string]int{usage.SentryErrors: logger.SentryPerMonth, usage.SentrySpans: sentrySpansPerMonth}
	quota := usage.SentryQuota{Of: most[of]}
	if quota.Of == 0 {
		return quota, errors.Newf("the node knows no quota of %q at Sentry", of)
	}
	every := sentryAsked{dataset: of, project: everySentryProject}
	var err error
	if quota.Took, err = u.s.sentryPeriodTook(ctx, every, now); err != nil {
		return quota, err
	}
	last, err := u.s.sentryHoursOf(ctx, every, now)
	if err != nil {
		return quota, err
	}
	for _, one := range last.hours {
		quota.PerDay += one
	}
	quota.Refused = last.refused
	return quota, nil
}

func (u usageSentry) Day(ctx context.Context, project string, now time.Time) (usage.SentryDay, error) {
	today, err := u.s.projectDay(ctx, project, now)
	if err != nil {
		return usage.SentryDay{}, err
	}
	return usage.SentryDay{Project: today.Project, Took: today.Took, PerDay: today.PerDay, CountedBy: today.CountedBy, Paused: today.Paused,
		Full: today.full(), Cap: u.s.capOf(ctx, project)}, nil
}

func (u usageSentry) Hours(ctx context.Context, project string, now time.Time) ([sentryHoursDrawn]int, error) {
	return u.s.sentryHours(ctx, project, now)
}
