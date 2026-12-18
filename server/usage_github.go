package server

// "i glance over my locked phone"
// "and i see that we are going to hit gh-actions limit soon"
// "did i mention like a ceiling per repo that is there by default? like 3.00 per week ?"
// "so i have good control over where i allocate spend to, given a week."
//
// 「[Fable 5.2] What GitHub bills each repository, as GitHub's own bill says it, against a ceiling a week. At its」
// 「[Fable 5.2] ceiling, or paused, a repository starts no new runs: the node switches its workflows off, and on again」
// 「[Fable 5.2] when it is given more, resumed, or its week is over. Runs already going finish. A week begins on Monday, 00:00 UTC, as the」
// 「[Fable 5.2] bill's days do. Only the node that signs as the GitHub App does any of it: one node holds a repository.」

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

const (
	// 「[Fable 5.2] usageEach names the ceiling every repository has, in usage_limits.」
	usageEach = "each repo a week"
	// 「[Fable 5.2] usageEachCents is that ceiling where ROOT said no other: $3.00.」
	usageEachCents = 300
	// 「[Fable 5.2] usageGives is what one press gives, in cents: +$0.50.」
	usageGives = 50
	// 「[Fable 5.2] usageReadEvery is how often GitHub's bill is read.」
	usageReadEvery = 5 * time.Minute
	// 「[Fable 5.2] usageHoursDrawn is how many hours a line covers, the last the hour now is in.」
	usageHoursDrawn = 24
	// 「[Fable 5.2] usageJobsKept is how long a job's row stays.」
	usageJobsKept = 40 * 24 * time.Hour
	// 「[Fable 5.2] usagePage is the most GitHub gives in one page.」
	usagePage = 100
)

// 「[Fable 5.2] usageAsker is the part of GitHubService the ceilings spend.」
type usageAsker interface {
	ListInstallationsForTheAuthenticatedApp(context.Context, *protocol.GitHubListInstallationsForTheAuthenticatedAppRequest) (*protocol.GitHubListInstallationsForTheAuthenticatedAppResponse, error)
	GetBillingUsageReportForAnOrganization(context.Context, *protocol.GitHubGetBillingUsageReportForAnOrganizationRequest) (*protocol.GitHubGetBillingUsageReportForAnOrganizationResponse, error)
	GetBillingUsageReportForAUser(context.Context, *protocol.GitHubGetBillingUsageReportForAUserRequest) (*protocol.GitHubGetBillingUsageReportForAUserResponse, error)
	GetAllBudgetsForAnOrganization(context.Context, *protocol.GitHubGetAllBudgetsForAnOrganizationRequest) (*protocol.GitHubGetAllBudgetsForAnOrganizationResponse, error)
	ListWorkflowRunsForARepository(context.Context, *protocol.GitHubListWorkflowRunsForARepositoryRequest) (*protocol.GitHubListWorkflowRunsForARepositoryResponse, error)
	ListJobsForAWorkflowRun(context.Context, *protocol.GitHubListJobsForAWorkflowRunRequest) (*protocol.GitHubListJobsForAWorkflowRunAttemptResponse, error)
	ListRepositoryWorkflows(context.Context, *protocol.GitHubListRepositoryWorkflowsRequest) (*protocol.GitHubListRepositoryWorkflowsResponse, error)
	DisableAWorkflow(context.Context, *protocol.GitHubDisableAWorkflowRequest) (*protocol.GitHubDisableAWorkflowResponse, error)
	EnableAWorkflow(context.Context, *protocol.GitHubEnableAWorkflowRequest) (*protocol.GitHubEnableAWorkflowResponse, error)
	CreateABudgetForAnOrganization(context.Context, *protocol.GitHubCreateABudgetForAnOrganizationRequest) (*protocol.GitHubCreateABudgetForAnOrganizationResponse, error)
	UpdateABudgetForAnOrganization(context.Context, *protocol.GitHubUpdateABudgetForAnOrganizationRequest) (*protocol.GitHubCreateABudgetForAnOrganizationResponse, error)
	DeleteABudgetForAnOrganization(context.Context, *protocol.GitHubDeleteABudgetForAnOrganizationRequest) (*protocol.GitHubDeleteABudgetForAnOrganizationResponse, error)
}

// 「[Fable 5.2] githubUsage is what GitHub last said it bills, held between two readings.」
type githubUsage struct {
	mu     sync.Mutex
	owners []ownerBill
	// 「[Fable 5.2] jobsRead is each repository whose jobs of this week were asked of GitHub since the node started:」
	// 「[Fable 5.2] what the webhook did not bring while the node was down.」
	jobsRead map[string]bool
	// 「[Fable 5.2] notDone is why a repository was not held or not let go, by repository.」
	notDone map[string]string
	// 「[Fable 5.2] settling holds one settling at a time: a press and a reading switch no workflow against each other.」
	settling sync.Mutex
	// 「[Fable 5.2] clock is the time a press is at, where a test says it.」
	clock func() time.Time
	// 「[Opus 5.5] budgeting holds one change of a month's max at a time.」
	budgeting sync.Mutex
}

// 「[Fable 5.2] usageTime is the time a press and what it is answered are at.」
func (s *QNTXServer) usageTime() time.Time {
	if s.usage.clock != nil {
		return s.usage.clock()
	}
	return time.Now()
}

// 「[Fable 5.2] ownerBill is what one organization or person is billed for Actions this month.」
type ownerBill struct {
	name   string
	person bool
	// 「[Opus 5.5] installation is the App's installation at this account: what a budget is changed as.」
	installation int64
	billed       float64
	gross        float64
	// 「[Fable 5.2] max is the budget GitHub itself stops Actions at, in dollars. hasMax is whether it has one.」
	max    float64
	hasMax bool
	repos  map[string]*repoBill
	readAt time.Time
	// 「[Fable 5.2] why is why GitHub did not say, in GitHub's words. What was read before stands beside it.」
	why string
}

// 「[Fable 5.2] repoBill is what one repository is billed: this week, and a minute on each of its days.」
type repoBill struct {
	week float64
	// 「[Fable 5.2] minutes is what a minute of one day on one system was billed and is worth, by minuteKey.」
	minutes map[string]minutePrice
}

type minutePrice struct{ quantity, net, gross float64 }

func minuteKey(day, os string) string { return day + " " + os }

// 「[Fable 5.2] billItem is one line of GitHub's bill, of an organization or a person.」
type billItem interface {
	GetDate() string
	GetProduct() string
	GetSku() string
	GetQuantity() float64
	GetUnitType() string
	GetGrossAmount() float64
	GetNetAmount() float64
	GetRepositoryName() string
}

// 「[Fable 5.2] usageWeek is the week now is in: from its Monday to the next, 00:00 UTC.」
func usageWeek(now time.Time) (from, to time.Time) {
	now = now.UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	from = day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
	return from, from.AddDate(0, 0, 7)
}

// 「[Fable 5.2] systemOf is the system a machine of GitHub's runs, read from what names it: a label of a job, or a」
// 「[Fable 5.2] SKU of the bill. Empty for one GitHub does not bill, a machine of one's own.」
func systemOf(names ...string) string {
	for _, name := range names {
		if strings.EqualFold(name, "self-hosted") {
			return ""
		}
	}
	for _, name := range names {
		plain := strings.ToLower(name)
		switch {
		case strings.Contains(plain, "macos"):
			return "macos"
		case strings.Contains(plain, "windows"):
			return "windows"
		case strings.Contains(plain, "linux"), strings.Contains(plain, "ubuntu"):
			return "linux"
		}
	}
	return ""
}

// 「[Fable 5.2] billOf reads the lines of a bill: the month now is in, and each repository's week.」
func billOf[Item billItem](items []Item, now time.Time) (ownerBill, error) {
	now = now.UTC()
	monday, _ := usageWeek(now)
	bill := ownerBill{repos: map[string]*repoBill{}}
	for _, item := range items {
		if !strings.EqualFold(item.GetProduct(), "actions") {
			continue
		}
		day, err := time.Parse(time.RFC3339, item.GetDate())
		if err != nil {
			return ownerBill{}, errors.Wrapf(err, "a line of the bill is of %q, which is no day", item.GetDate())
		}
		if day.Year() == now.Year() && day.Month() == now.Month() {
			bill.billed += item.GetNetAmount()
			bill.gross += item.GetGrossAmount()
		}
		if item.GetRepositoryName() == "" || day.Before(monday) {
			continue
		}
		repo, known := bill.repos[item.GetRepositoryName()]
		if !known {
			repo = &repoBill{minutes: map[string]minutePrice{}}
			bill.repos[item.GetRepositoryName()] = repo
		}
		repo.week += item.GetNetAmount()
		if !strings.EqualFold(item.GetUnitType(), "minutes") {
			continue
		}
		key := minuteKey(day.Format(time.DateOnly), systemOf(item.GetSku()))
		price := repo.minutes[key]
		price.quantity += item.GetQuantity()
		price.net += item.GetNetAmount()
		price.gross += item.GetGrossAmount()
		repo.minutes[key] = price
	}
	return bill, nil
}

// 「[Fable 5.2] usageMonths is each month whose bill is read: this one, and the one before while the week began in it.」
func usageMonths(now time.Time) []time.Time {
	now = now.UTC()
	this := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	if monday, _ := usageWeek(now); monday.Before(this) {
		return []time.Time{this.AddDate(0, -1, 0), this}
	}
	return []time.Time{this}
}

// 「[Fable 5.2] readBill is what GitHub says one installation's account is billed.」
func readBill(ctx context.Context, gh usageAsker, installation int64, name string, person bool, now time.Time) (ownerBill, error) {
	if person {
		// 「[Fable 5.2] A person's bill is theirs alone to read: it is asked as ROOT's own GitHub, never as the App.」
		items := []*protocol.GitHubGetBillingUsageReportForAUserResponse_UsageItem{}
		for _, month := range usageMonths(now) {
			said, err := gh.GetBillingUsageReportForAUser(ctx, &protocol.GitHubGetBillingUsageReportForAUserRequest{
				Namespace: auth.NamespaceSystem, Username: name, Year: int64(month.Year()), Month: int64(month.Month())})
			if err := saidNo(err, said); err != nil {
				return ownerBill{}, errors.Wrapf(err, "what %s is billed was not read", name)
			}
			items = append(items, said.GetUsageItems()...)
		}
		return billOf(items, now)
	}
	as := services.AsInstallationOf(ctx, installation)
	items := []*protocol.GitHubGetBillingUsageReportForAnOrganizationResponse_UsageItem{}
	for _, month := range usageMonths(now) {
		said, err := gh.GetBillingUsageReportForAnOrganization(as, &protocol.GitHubGetBillingUsageReportForAnOrganizationRequest{
			Org: name, Year: int64(month.Year()), Month: int64(month.Month())})
		if err := saidNo(err, said); err != nil {
			return ownerBill{}, errors.Wrapf(err, "what %s is billed was not read", name)
		}
		items = append(items, said.GetUsageItems()...)
	}
	bill, err := billOf(items, now)
	if err != nil {
		return ownerBill{}, err
	}
	// 「[Fable 5.2] The budget is shown and decides nothing: not read, the bill stands and its ceilings hold.」
	for page := int64(1); ; page++ {
		budgets, err := gh.GetAllBudgetsForAnOrganization(as, &protocol.GitHubGetAllBudgetsForAnOrganizationRequest{Org: name, PerPage: usagePage, Page: page})
		if err := saidNo(err, budgets); err != nil {
			bill.why = errors.Wrapf(err, "the budgets of %s were not read", name).Error()
			return bill, nil
		}
		for _, budget := range budgets.GetBudgets() {
			// 「[Opus 5.5] Two at once stand while one replaces the other: the lower stops Actions first.」
			if isActionsBudget(budget) && (!bill.hasMax || float64(budget.GetBudgetAmount()) < bill.max) {
				bill.max, bill.hasMax = float64(budget.GetBudgetAmount()), true
			}
		}
		if !budgets.GetHasNextPage() {
			return bill, nil
		}
	}
}

// 「[Fable 5.2] saidNo is why GitHubService did not do what it was asked: the call's own error, or GitHub's words.」
func saidNo(err error, said interface {
	GetSuccess() bool
	GetError() string
}) error {
	if err != nil {
		return err
	}
	if !said.GetSuccess() {
		return errors.New(said.GetError())
	}
	return nil
}

// 「[Fable 5.2] switchAnswered is the status GitHub itself answered a switch of a workflow with; 0 where GitHub was not」
// 「[Fable 5.2] asked, or did not answer. The App not being where the repository is says a 404 too, of another question.」
func switchAnswered(said interface{ GetError() string }) int {
	return answeredTo(said, http.MethodPut)
}

// 「[Opus 5.5] answeredTo is the status GitHub itself answered a call of this method with; 0 where it did not answer one.」
func answeredTo(said interface{ GetError() string }, method string) int {
	of, rest, answered := strings.Cut(said.GetError(), " answered ")
	if !answered || !strings.HasPrefix(of, "GitHub "+method+" ") {
		return 0
	}
	number, _, _ := strings.Cut(rest, ":")
	status, err := strconv.Atoi(number)
	if err != nil {
		return 0
	}
	return status
}

// 「[Fable 5.2] usageGitHub is whom the ceilings ask, and whether this node is the one that asks.」
func (s *QNTXServer) usageGitHub() (usageAsker, bool) {
	if s.usageAsks != nil {
		return s.usageAsks, true
	}
	if s.nodeDB == nil || s.authHandler == nil {
		return nil, false
	}
	if _, err := s.authHandler.GitHubAppToken(); err != nil {
		return nil, false
	}
	return s.gitHubService(), true
}

// 「[Fable 5.2] keepUsage reads GitHub's bill as the node starts and every usageReadEvery after, until it stops.」
func (s *QNTXServer) keepUsage() {
	tick := time.NewTicker(usageReadEvery)
	defer tick.Stop()
	// 「[Fable 5.2] One failure is logged once, not every usageReadEvery: the element says it for as long as it stands.」
	stood := ""
	for {
		if gh, asks := s.usageGitHub(); asks && s.ctx.Err() == nil {
			why := ""
			if err := s.readUsage(s.ctx, gh, time.Now()); err != nil && s.ctx.Err() == nil {
				if why = err.Error(); why != stood {
					s.logger.Named("usage").Errorw("What GitHub bills was not all read, or a repository is not held as its ceiling says", "error", err)
				}
			}
			stood = why
		}
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// 「[Fable 5.2] readUsage reads the bill of every account the App is installed at, and holds each repository to it.」
func (s *QNTXServer) readUsage(ctx context.Context, gh usageAsker, now time.Time) error {
	installed := []*protocol.GitHubAppsAppsInstallation{}
	for page := int64(1); ; page++ {
		listed, err := gh.ListInstallationsForTheAuthenticatedApp(ctx, &protocol.GitHubListInstallationsForTheAuthenticatedAppRequest{PerPage: usagePage, Page: page})
		if err := saidNo(err, listed); err != nil {
			return errors.Wrap(err, "where the App is installed was not read, so no bill was")
		}
		installed = append(installed, listed.GetItems()...)
		if len(listed.GetItems()) < usagePage {
			break
		}
	}
	s.usage.mu.Lock()
	before := map[string]ownerBill{}
	for _, owner := range s.usage.owners {
		before[owner.name] = owner
	}
	s.usage.mu.Unlock()
	failed := []string{}
	owners := []ownerBill{}
	for _, one := range installed {
		name := one.GetAccount().GetFields()["login"].GetStringValue()
		if name == "" || one.GetSuspendedAt() != "" {
			continue
		}
		person := one.GetTargetType() == "User"
		bill, err := readBill(ctx, gh, one.GetId(), name, person, now)
		if err != nil {
			failed = append(failed, err.Error())
			bill = before[name]
			bill.why = err.Error()
		} else {
			bill.readAt = now
			if bill.why != "" {
				failed = append(failed, bill.why)
				bill.max, bill.hasMax = before[name].max, before[name].hasMax
			}
		}
		bill.name, bill.person, bill.installation = name, person, one.GetId()
		owners = append(owners, bill)
	}
	s.usage.mu.Lock()
	s.usage.owners = owners
	s.usage.mu.Unlock()
	for _, owner := range owners {
		if err := s.readJobs(ctx, gh, owner, now); err != nil {
			failed = append(failed, err.Error())
		}
	}
	if err := s.settleUsage(ctx, gh, now); err != nil {
		failed = append(failed, err.Error())
	}
	if _, err := s.nodeDB.ExecContext(ctx, `DELETE FROM usage_jobs WHERE ended < ?`, now.Add(-usageJobsKept).UTC().Format(time.RFC3339)); err != nil {
		failed = append(failed, errors.Wrap(err, "the oldest jobs were not taken away").Error())
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}

// 「[Fable 5.2] readJobs asks GitHub for this week's jobs of each billed repository, once since the node started:」
// 「[Fable 5.2] after that each job is brought by the webhook as it ends.」
func (s *QNTXServer) readJobs(ctx context.Context, gh usageAsker, owner ownerBill, now time.Time) error {
	monday, _ := usageWeek(now)
	since := monday
	if day := now.Add(-usageHoursDrawn * time.Hour); day.Before(since) {
		since = day
	}
	for name, bill := range owner.repos {
		repo := owner.name + "/" + name
		s.usage.mu.Lock()
		read := s.usage.jobsRead[repo]
		s.usage.mu.Unlock()
		if read || bill.week <= 0 {
			continue
		}
		as := services.AsInstallation(ctx)
		for page := int64(1); ; page++ {
			runs, err := gh.ListWorkflowRunsForARepository(as, &protocol.GitHubListWorkflowRunsForARepositoryRequest{
				Owner: owner.name, Repo: name, Created: ">=" + since.UTC().Format(time.DateOnly), PerPage: usagePage, Page: page})
			if err := saidNo(err, runs); err != nil {
				return errors.Wrapf(err, "the runs of %s were not listed", repo)
			}
			for _, run := range runs.GetWorkflowRuns() {
				for of := int64(1); ; of++ {
					jobs, err := gh.ListJobsForAWorkflowRun(as, &protocol.GitHubListJobsForAWorkflowRunRequest{
						Owner: owner.name, Repo: name, RunId: run.GetId(), Filter: "all", PerPage: usagePage, Page: of})
					if err := saidNo(err, jobs); err != nil {
						return errors.Wrapf(err, "the jobs of run %d of %s were not listed", run.GetId(), repo)
					}
					for _, job := range jobs.GetJobs() {
						if err := s.keepJob(ctx, repo, job.GetId(), job.GetRunnerId(), job.GetName(), job.GetLabels(), job.GetStartedAt(), job.GetCompletedAt()); err != nil {
							return err
						}
					}
					if len(jobs.GetJobs()) < usagePage {
						break
					}
				}
			}
			if len(runs.GetWorkflowRuns()) < usagePage {
				break
			}
		}
		s.usage.mu.Lock()
		if s.usage.jobsRead == nil {
			s.usage.jobsRead = map[string]bool{}
		}
		s.usage.jobsRead[repo] = true
		s.usage.mu.Unlock()
	}
	return nil
}

// 「[Fable 5.2] gitHubWorkflowJob is the part of a workflow_job event a job is kept by.」
// 「[Fable 5.2] TODO(forge): GitHub's workflow_job payload. A forge whose jobs wait for a machine says so its own way, in its adapter.」
// 「[Fable 5.2] gitHubWorkflowJob is the part of a workflow_job delivery the backlog reads.」
type gitHubWorkflowJob struct {
	Action      string `json:"action"`
	WorkflowJob struct {
		ID           int64    `json:"id"`
		RunnerID     int64    `json:"runner_id"`
		HTMLURL      string   `json:"html_url"`
		Name         string   `json:"name"`
		WorkflowName string   `json:"workflow_name"`
		HeadSHA      string   `json:"head_sha"`
		Labels       []string `json:"labels"`
		Conclusion   string   `json:"conclusion"`
		StartedAt    string   `json:"started_at"`
		CompletedAt  string   `json:"completed_at"`
	} `json:"workflow_job"`
	Repository struct {
		FullName string `json:"full_name"`
		Private  bool   `json:"private"`
	} `json:"repository"`
}

// 「[Fable 5.2] jobRan keeps a job the webhook says is over.」
func (s *QNTXServer) jobRan(ctx context.Context, event string, body []byte) error {
	if event != "workflow_job" {
		return nil
	}
	if _, asks := s.usageGitHub(); !asks {
		return nil
	}
	var said gitHubWorkflowJob
	if err := json.Unmarshal(body, &said); err != nil {
		return errors.Wrap(err, "the workflow_job is not readable JSON")
	}
	// 「[Fable 5.2] GitHub bills no job of a public repository.」
	if said.Action != "completed" || !said.Repository.Private {
		return nil
	}
	job := said.WorkflowJob
	return s.keepJob(ctx, said.Repository.FullName, job.ID, job.RunnerID, job.Name, job.Labels, job.StartedAt, job.CompletedAt)
}

// 「[Fable 5.2] keepJob writes a job down once, in whole minutes as GitHub bills them. One that ran on no machine, on」
// 「[Fable 5.2] one's own, or is not over is none.」
func (s *QNTXServer) keepJob(ctx context.Context, repo string, id, runner int64, name string, labels []string, started, ended string) error {
	system := systemOf(labels...)
	if runner == 0 || system == "" || ended == "" {
		return nil
	}
	from, err := time.Parse(time.RFC3339, started)
	if err != nil {
		return errors.Wrapf(err, "job %d of %s began at %q, which is no time", id, repo, started)
	}
	to, err := time.Parse(time.RFC3339, ended)
	if err != nil {
		return errors.Wrapf(err, "job %d of %s ended at %q, which is no time", id, repo, ended)
	}
	minutes := int(math.Ceil(to.Sub(from).Minutes()))
	if minutes <= 0 {
		return nil
	}
	_, err = s.nodeDB.ExecContext(ctx, `INSERT OR IGNORE INTO usage_jobs (id, repo, name, os, ended, minutes) VALUES (?, ?, ?, ?, ?, ?)`,
		id, repo, name, system, to.UTC().Format(time.RFC3339), minutes)
	return errors.Wrapf(err, "job %d of %s was not kept", id, repo)
}

// "just like the sentry one, i want to be able to edit the 3.00"
// 「[Fable 5.2] usageCeilings is what each repository may be billed a week, in cents: every one the same, one where」
// 「[Fable 5.2] ROOT said its own, and what was given on top this week.」
type usageCeilings struct {
	each       int
	own, given map[string]int
}

// 「[Fable 5.2] base is a repository's ceiling before what was given on top; of is with it.」
func (c usageCeilings) base(repo string) int {
	if cents, said := c.own[repo]; said {
		return cents
	}
	return c.each
}

func (c usageCeilings) of(repo string) int { return c.base(repo) + c.given[repo] }

// 「[Fable 5.2] ceilings reads them as they stand in week. A repository's own has its owner/name for a name.」
func (s *QNTXServer) ceilings(ctx context.Context, week string) (usageCeilings, error) {
	stands := usageCeilings{each: usageEachCents, own: map[string]int{}}
	given, err := s.usageGivenTo(ctx, week)
	if err != nil {
		return stands, err
	}
	stands.given = given
	rows, err := s.nodeDB.QueryContext(ctx, `SELECT name, cents FROM usage_limits`)
	if err != nil {
		return stands, errors.Wrap(err, "the ceilings were not read")
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var cents int
		if err := rows.Scan(&name, &cents); err != nil {
			return stands, errors.Wrap(err, "a ceiling did not read")
		}
		if name == usageEach {
			stands.each = cents
		} else {
			stands.own[name] = cents
		}
	}
	return stands, errors.Wrap(rows.Err(), "not every ceiling was read")
}

// 「[Fable 5.2] usageGivenTo is what each repository was given on top this week, in cents.」
func (s *QNTXServer) usageGivenTo(ctx context.Context, week string) (map[string]int, error) {
	rows, err := s.nodeDB.QueryContext(ctx, `SELECT repo, cents FROM usage_given WHERE week = ?`, week)
	if err != nil {
		return nil, errors.Wrap(err, "what was given this week was not read")
	}
	defer rows.Close()
	given := map[string]int{}
	for rows.Next() {
		var repo string
		var cents int
		if err := rows.Scan(&repo, &cents); err != nil {
			return nil, errors.Wrap(err, "what was given a repository did not read")
		}
		given[repo] = cents
	}
	return given, errors.Wrap(rows.Err(), "not everything given this week was read")
}

// 「[Fable 5.2] atCeiling is whether what was billed, in dollars, reaches a ceiling in cents. A millionth of a dollar」
// 「[Fable 5.2] is as far as a bill is told apart: its lines add up to 2.9999999999999996 and mean 3.」
func atCeiling(billed float64, cents int) bool {
	return math.Round(billed*1e6) >= float64(cents)*1e4
}

// 「[Fable 5.2] usageHeldNow is each workflow the node switched off, by repository.」
func (s *QNTXServer) usageHeldNow(ctx context.Context) (map[string]map[int64]string, error) {
	rows, err := s.nodeDB.QueryContext(ctx, `SELECT repo, workflow, name FROM usage_held`)
	if err != nil {
		return nil, errors.Wrap(err, "what the node holds was not read")
	}
	defer rows.Close()
	held := map[string]map[int64]string{}
	for rows.Next() {
		var repo, name string
		var workflow int64
		if err := rows.Scan(&repo, &workflow, &name); err != nil {
			return nil, errors.Wrap(err, "a workflow the node holds did not read")
		}
		if held[repo] == nil {
			held[repo] = map[int64]string{}
		}
		held[repo][workflow] = name
	}
	return held, errors.Wrap(rows.Err(), "not every workflow the node holds was read")
}

// 「[Fable 5.2] settleUsage holds each repository at its ceiling or paused, and lets go each that is neither. One of an」
// 「[Fable 5.2] account whose bill of this week was not read is let go by none: what it was billed is not known.」
func (s *QNTXServer) settleUsage(ctx context.Context, gh usageAsker, now time.Time) error {
	s.usage.settling.Lock()
	defer s.usage.settling.Unlock()
	monday, _ := usageWeek(now)
	week := monday.Format(time.DateOnly)
	ceilings, err := s.ceilings(ctx, week)
	if err != nil {
		return err
	}
	paused, err := s.usagePaused(ctx, week)
	if err != nil {
		return err
	}
	held, err := s.usageHeldNow(ctx)
	if err != nil {
		return err
	}
	s.usage.mu.Lock()
	owners := slices.Clone(s.usage.owners)
	s.usage.mu.Unlock()
	notDone := map[string]string{}
	for _, owner := range owners {
		ofThisWeek := !owner.readAt.Before(monday)
		stopped := map[string]bool{}
		for repo := range paused {
			if strings.HasPrefix(repo, owner.name+"/") {
				stopped[repo] = true
			}
		}
		for name, bill := range owner.repos {
			repo := owner.name + "/" + name
			if ofThisWeek && !owner.person && atCeiling(bill.week, ceilings.of(repo)) {
				stopped[repo] = true
			}
		}
		for repo := range stopped {
			if err := s.holdRepo(ctx, gh, owner.name, strings.TrimPrefix(repo, owner.name+"/"), week, now); err != nil {
				notDone[repo] = err.Error()
			}
		}
		if !ofThisWeek {
			continue
		}
		for repo, workflows := range held {
			of, name, _ := strings.Cut(repo, "/")
			if of != owner.name || stopped[repo] {
				continue
			}
			if err := s.letRepoGo(ctx, gh, of, name, workflows); err != nil {
				notDone[repo] = err.Error()
			}
		}
		if err := s.forgetHits(ctx, owner.name, week, stopped); err != nil {
			return err
		}
	}
	s.usage.mu.Lock()
	s.usage.notDone = notDone
	s.usage.mu.Unlock()
	if len(notDone) > 0 {
		said := []string{}
		for _, why := range notDone {
			said = append(said, why)
		}
		slices.Sort(said)
		return errors.New(strings.Join(said, "; "))
	}
	return nil
}

// 「[Fable 5.2] forgetHits takes away that a repository of owner was stopped this week where it no longer is: given」
// 「[Fable 5.2] more or resumed, the story starts over.」
func (s *QNTXServer) forgetHits(ctx context.Context, owner, week string, stopped map[string]bool) error {
	rows, err := s.nodeDB.QueryContext(ctx, `SELECT repo FROM usage_hits WHERE week = ?`, week)
	if err != nil {
		return errors.Wrap(err, "which repositories stood at their ceiling was not read")
	}
	defer rows.Close()
	over := []string{}
	for rows.Next() {
		var repo string
		if err := rows.Scan(&repo); err != nil {
			return errors.Wrap(err, "a repository at its ceiling did not read")
		}
		if strings.HasPrefix(repo, owner+"/") && !stopped[repo] {
			over = append(over, repo)
		}
	}
	if err := rows.Err(); err != nil {
		return errors.Wrap(err, "not every repository at its ceiling was read")
	}
	for _, repo := range over {
		if _, err := s.nodeDB.ExecContext(ctx, `DELETE FROM usage_hits WHERE repo = ? AND week = ?`, repo, week); err != nil {
			return errors.Wrapf(err, "that %s is under its ceiling again was not kept", repo)
		}
	}
	return nil
}

// 「[Fable 5.2] holdRepo writes down that a repository is at its ceiling, and switches off each of its workflows that」
// 「[Fable 5.2] is on. Each is written down before it is switched off, so none is off that the node forgot.」
func (s *QNTXServer) holdRepo(ctx context.Context, gh usageAsker, owner, name, week string, now time.Time) error {
	repo, at := owner+"/"+name, now.UTC().Format(time.RFC3339)
	fresh, err := s.nodeDB.ExecContext(ctx, `INSERT OR IGNORE INTO usage_hits (repo, week, at) VALUES (?, ?, ?)`, repo, week, at)
	if err != nil {
		return errors.Wrapf(err, "that %s is at its ceiling was not kept", repo)
	}
	if n, err := fresh.RowsAffected(); err == nil && n > 0 {
		s.logger.Named("usage").Infow("A repository is at its ceiling for the week, and starts no new runs", "repo", repo, "week", week)
	}
	as := services.AsInstallation(ctx)
	for page := int64(1); ; page++ {
		listed, err := gh.ListRepositoryWorkflows(as, &protocol.GitHubListRepositoryWorkflowsRequest{Owner: owner, Repo: name, PerPage: usagePage, Page: page})
		if err := saidNo(err, listed); err != nil {
			return errors.Wrapf(err, "the workflows of %s were not listed, so it is not held", repo)
		}
		for _, one := range listed.GetWorkflows() {
			// 「[Fable 5.2] GitHub's own workflows are at dynamic/, and are no file that can be switched off.」
			if one.GetState() != "active" || !strings.HasPrefix(one.GetPath(), ".github/workflows/") {
				continue
			}
			if _, err := s.nodeDB.ExecContext(ctx, `INSERT OR IGNORE INTO usage_held (repo, workflow, name, at) VALUES (?, ?, ?, ?)`,
				repo, one.GetId(), one.GetPath(), at); err != nil {
				return errors.Wrapf(err, "%s of %s was not written down, so it is not switched off", one.GetPath(), repo)
			}
			off, err := gh.DisableAWorkflow(as, &protocol.GitHubDisableAWorkflowRequest{Owner: owner, Repo: name, WorkflowId: fmt.Sprint(one.GetId())})
			if err := saidNo(err, off); err != nil {
				// 「[Fable 5.2] GitHub said no, so it is not off by the node: switched off by a person later, it stays off.」
				if status := switchAnswered(off); status >= 400 && status < 500 {
					if _, err := s.nodeDB.ExecContext(ctx, `DELETE FROM usage_held WHERE repo = ? AND workflow = ?`, repo, one.GetId()); err != nil {
						return errors.Wrapf(err, "%s of %s was not switched off, and that was not kept", one.GetPath(), repo)
					}
				}
				return errors.Wrapf(err, "%s of %s was not switched off", one.GetPath(), repo)
			}
			s.logger.Named("usage").Infow("A workflow is switched off: its repository starts no new runs", "repo", repo, "workflow", one.GetPath())
		}
		if len(listed.GetWorkflows()) < usagePage {
			return nil
		}
	}
}

// 「[Fable 5.2] letRepoGo switches on again each workflow the node switched off, and no other. One GitHub no longer」
// 「[Fable 5.2] has is forgotten. One that is not switched on stays written down, and is tried at the next reading.」
func (s *QNTXServer) letRepoGo(ctx context.Context, gh usageAsker, owner, name string, workflows map[int64]string) error {
	repo := owner + "/" + name
	as := services.AsInstallation(ctx)
	failed := []string{}
	for id, path := range workflows {
		on, err := gh.EnableAWorkflow(as, &protocol.GitHubEnableAWorkflowRequest{Owner: owner, Repo: name, WorkflowId: fmt.Sprint(id)})
		if err := saidNo(err, on); err != nil && switchAnswered(on) != http.StatusNotFound {
			failed = append(failed, errors.Wrapf(err, "%s of %s was not switched on again", path, repo).Error())
			continue
		}
		if _, err := s.nodeDB.ExecContext(ctx, `DELETE FROM usage_held WHERE repo = ? AND workflow = ?`, repo, id); err != nil {
			failed = append(failed, errors.Wrapf(err, "that %s of %s is on again was not kept", path, repo).Error())
			continue
		}
		s.logger.Named("usage").Infow("A workflow is switched on again: its repository runs again", "repo", repo, "workflow", path)
	}
	if len(failed) > 0 {
		slices.Sort(failed)
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}
