package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
)

// 「[Fable 5.2] billed is a GitHub that bills abcd-nl/garden and abcd-nl/shed, and switches their workflows.」
type billed struct {
	usageAsker
	day     string
	garden  float64
	shed    float64
	refuses string
	states  map[int64]string
	asked   []string
}

func newBilled(day string) *billed {
	return &billed{day: day, states: map[int64]string{1: "active", 2: "disabled_manually", 3: "active"}}
}

func (b *billed) ListInstallationsForTheAuthenticatedApp(context.Context, *protocol.GitHubListInstallationsForTheAuthenticatedAppRequest) (*protocol.GitHubListInstallationsForTheAuthenticatedAppResponse, error) {
	account, err := structpb.NewStruct(map[string]any{"login": "abcd-nl"})
	return &protocol.GitHubListInstallationsForTheAuthenticatedAppResponse{Success: true,
		Items: []*protocol.GitHubAppsAppsInstallation{{Id: 7, Account: account, TargetType: "Organization"}}}, err
}

func (b *billed) GetBillingUsageReportForAnOrganization(context.Context, *protocol.GitHubGetBillingUsageReportForAnOrganizationRequest) (*protocol.GitHubGetBillingUsageReportForAnOrganizationResponse, error) {
	if b.refuses != "" {
		return &protocol.GitHubGetBillingUsageReportForAnOrganizationResponse{Error: b.refuses}, nil
	}
	line := func(repo string, net float64) *protocol.GitHubGetBillingUsageReportForAnOrganizationResponse_UsageItem {
		return &protocol.GitHubGetBillingUsageReportForAnOrganizationResponse_UsageItem{Date: b.day + "T00:00:00Z", Product: "actions", Sku: "Actions Linux",
			Quantity: net / 0.006, UnitType: "Minutes", PricePerUnit: 0.006, GrossAmount: net, NetAmount: net, RepositoryName: repo}
	}
	return &protocol.GitHubGetBillingUsageReportForAnOrganizationResponse{Success: true,
		UsageItems: []*protocol.GitHubGetBillingUsageReportForAnOrganizationResponse_UsageItem{line("garden", b.garden), line("shed", b.shed)}}, nil
}

func (b *billed) GetAllBudgetsForAnOrganization(context.Context, *protocol.GitHubGetAllBudgetsForAnOrganizationRequest) (*protocol.GitHubGetAllBudgetsForAnOrganizationResponse, error) {
	return &protocol.GitHubGetAllBudgetsForAnOrganizationResponse{Success: true, Budgets: []*protocol.GitHubBillingBudgetsBudget{
		{BudgetProductSku: "packages", BudgetScope: "organization"}, {BudgetProductSku: "actions", BudgetScope: "organization", BudgetAmount: 20}}}, nil
}

func (b *billed) ListWorkflowRunsForARepository(context.Context, *protocol.GitHubListWorkflowRunsForARepositoryRequest) (*protocol.GitHubListWorkflowRunsForARepositoryResponse, error) {
	return &protocol.GitHubListWorkflowRunsForARepositoryResponse{Success: true}, nil
}

func (b *billed) ListRepositoryWorkflows(_ context.Context, asked *protocol.GitHubListRepositoryWorkflowsRequest) (*protocol.GitHubListRepositoryWorkflowsResponse, error) {
	listed := &protocol.GitHubListRepositoryWorkflowsResponse{Success: true}
	if asked.Repo == "garden" {
		listed.Workflows = []*protocol.GitHubActionsWorkflowsWorkflow{
			{Id: 1, Path: ".github/workflows/ci.yml", State: b.states[1]},
			{Id: 2, Path: ".github/workflows/old.yml", State: b.states[2]},
			{Id: 3, Path: "dynamic/dependabot/dependabot-updates", State: b.states[3]},
		}
	}
	return listed, nil
}

func (b *billed) DisableAWorkflow(_ context.Context, asked *protocol.GitHubDisableAWorkflowRequest) (*protocol.GitHubDisableAWorkflowResponse, error) {
	b.asked = append(b.asked, "off "+asked.Repo+" "+asked.WorkflowId)
	if asked.WorkflowId == "1" {
		b.states[1] = "disabled_manually"
	}
	return &protocol.GitHubDisableAWorkflowResponse{Success: true}, nil
}

func (b *billed) EnableAWorkflow(_ context.Context, asked *protocol.GitHubEnableAWorkflowRequest) (*protocol.GitHubEnableAWorkflowResponse, error) {
	b.asked = append(b.asked, "on "+asked.Repo+" "+asked.WorkflowId)
	if asked.WorkflowId == "1" {
		b.states[1] = "active"
	}
	return &protocol.GitHubEnableAWorkflowResponse{Success: true}, nil
}

func (b *billed) took() []string {
	asked := b.asked
	b.asked = nil
	return asked
}

func usageServer(t *testing.T, gh *billed) *QNTXServer {
	s := keptServer(t, time.Now)
	s.usageAsks = gh
	return s
}

func repoNow(t *testing.T, s *QNTXServer, name string, now time.Time) usageRepo {
	said, err := s.usageGitHubNow(context.Background(), now)
	require.NoError(t, err)
	require.Len(t, said.Owners, 1)
	at := slices.IndexFunc(said.Owners[0].Repos, func(r usageRepo) bool { return r.Name == name })
	require.GreaterOrEqual(t, at, 0)
	return said.Owners[0].Repos[at]
}

func pressUsage(t *testing.T, handle http.HandlerFunc, path, body string) (int, usageGitHubSaid) {
	w := httptest.NewRecorder()
	handle(w, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body)))
	var said usageGitHubSaid
	if w.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &said))
	}
	return w.Code, said
}

// "we hit one of those ceilings"
// "and when you press pause, it stays yellow until its limit reset."
// "and when i press +0.50, that project limit for that week becomes 3.50, and it becomes the normal operational color and when it's ceiling hit's again, the story starts over"
func TestARepositoryIsHeldAtItsCeilingUntilItIsGivenMore(t *testing.T) {
	now, ctx := time.Now().UTC(), context.Background()
	gh := newBilled(now.Format(time.DateOnly))
	gh.garden, gh.shed = 2.99, 0.45
	s := usageServer(t, gh)

	require.NoError(t, s.readUsage(ctx, gh, now))
	assert.Empty(t, gh.took(), "under its ceiling nothing is switched")
	assert.False(t, repoNow(t, s, "garden", now).Hit)

	gh.garden = 3.00
	require.NoError(t, s.readUsage(ctx, gh, now))
	assert.Equal(t, []string{"off garden 1"}, gh.took(), "what was off, and GitHub's own, is left alone")
	garden := repoNow(t, s, "garden", now)
	assert.True(t, garden.Hit)
	assert.False(t, garden.Paused)
	assert.Equal(t, 3.0, garden.Ceiling)
	assert.False(t, repoNow(t, s, "shed", now).Hit)

	code, said := pressUsage(t, s.HandleUsageRepo, usageRepoPath, `{"repo":"abcd-nl/garden","paused":true}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "garden", said.Owners[0].Repos[0].Name, "the one running out first on top")
	assert.True(t, said.Owners[0].Repos[0].Paused)
	assert.Empty(t, gh.took(), "a pause switches nothing: it was held already")

	code, said = pressUsage(t, s.HandleUsageRepo, usageRepoPath, `{"repo":"abcd-nl/garden","give":true}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"on garden 1"}, gh.took(), "only what the node switched off is switched on")
	garden = said.Owners[0].Repos[0]
	assert.Equal(t, 3.5, garden.Ceiling)
	assert.False(t, garden.Hit)
	assert.False(t, garden.Paused)
	assert.Equal(t, 3.0, repoNow(t, s, "shed", now).Ceiling, "another repository is given nothing")

	gh.garden = 3.62
	require.NoError(t, s.readUsage(ctx, gh, now))
	assert.Equal(t, []string{"off garden 1"}, gh.took(), "the story starts over")
	garden = repoNow(t, s, "garden", now)
	assert.True(t, garden.Hit)
	assert.False(t, garden.Paused, "red again, not yellow")
}

// "it stays yellow until its limit reset"
// 「[Fable 5.2] On Monday the bill of the week is empty: the repository runs again, at its own ceiling.」
func TestOnMondayARepositoryRunsAgainAtItsOwnCeiling(t *testing.T) {
	ctx, thursday := context.Background(), time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	gh := newBilled("2026-12-17")
	gh.garden = 3.60
	s := usageServer(t, gh)
	_, err := s.nodeDB.Exec(`INSERT INTO usage_given (repo, week, cents) VALUES ('abcd-nl/garden', '2026-12-14', 50)`)
	require.NoError(t, err)
	require.NoError(t, s.readUsage(ctx, gh, thursday))
	assert.Equal(t, []string{"off garden 1"}, gh.took())

	sunday := time.Date(2026, 12, 20, 23, 59, 0, 0, time.UTC)
	require.NoError(t, s.readUsage(ctx, gh, sunday))
	assert.Empty(t, gh.took())

	monday := sunday.Add(time.Minute)
	require.NoError(t, s.settleUsage(ctx, gh, monday))
	assert.Empty(t, gh.took(), "the bill read last week says nothing of this one")
	require.NoError(t, s.readUsage(ctx, gh, monday))
	assert.Equal(t, []string{"on garden 1"}, gh.took())

	gh.day, gh.garden = "2026-12-21", 0.10
	require.NoError(t, s.readUsage(ctx, gh, monday.Add(time.Hour)))
	garden := repoNow(t, s, "garden", monday.Add(time.Hour))
	assert.Equal(t, 3.0, garden.Ceiling)
	assert.False(t, garden.Hit)
}

// 「[Fable 5.2] GitHub not saying what it bills changes nothing, and the element says GitHub's words.」
func TestABillNotReadSwitchesNothing(t *testing.T) {
	now, ctx := time.Now().UTC(), context.Background()
	gh := newBilled(now.Format(time.DateOnly))
	gh.garden = 3.10
	s := usageServer(t, gh)
	require.NoError(t, s.readUsage(ctx, gh, now))
	assert.Equal(t, []string{"off garden 1"}, gh.took())

	gh.refuses = "GitHub GET /organizations/abcd-nl/settings/billing/usage answered 403: Resource not accessible by integration"
	require.Error(t, s.readUsage(ctx, gh, now))
	assert.Empty(t, gh.took())
	said, err := s.usageGitHubNow(ctx, now)
	require.NoError(t, err)
	assert.Contains(t, said.Owners[0].Why, gh.refuses)
	assert.True(t, said.Owners[0].Repos[0].Hit, "what was read before stands")
}

// "like 3.00 per week ?"
// 「[Fable 5.2] The ceiling of every repository is said in one place, and holds what is over it from then on.」
func TestTheCeilingOfEveryRepositoryIsSaid(t *testing.T) {
	now := time.Now().UTC()
	gh := newBilled(now.Format(time.DateOnly))
	gh.garden = 2.00
	s := usageServer(t, gh)
	require.NoError(t, s.readUsage(context.Background(), gh, now))

	code, said := pressUsage(t, s.HandleUsageLimit, usageLimitPath, `{"each":1.5}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, 1.5, said.Each)
	assert.True(t, said.Owners[0].Repos[0].Hit)
	assert.Equal(t, []string{"off garden 1"}, gh.took())

	for _, body := range []string{`{}`, `{"each":0}`, `{"each":-3}`, `{"each":100000}`, `nonsense`} {
		code, _ := pressUsage(t, s.HandleUsageLimit, usageLimitPath, body)
		assert.Equal(t, http.StatusBadRequest, code, body)
	}
	for _, body := range []string{`{"repo":"abcd-nl/garden"}`, `{"repo":"abcd-nl/nowhere","give":true}`,
		`{"repo":"abcd-nl/shed","paused":true}`, `{"repo":"abcd-nl/garden","give":true,"paused":true}`} {
		code, _ := pressUsage(t, s.HandleUsageRepo, usageRepoPath, body)
		assert.Equal(t, http.StatusBadRequest, code, body)
	}
	assert.Empty(t, gh.took())
}

// 「[Fable 5.2] A job that is over says what drove the bill, in the minutes GitHub bills: whole ones, of its」
// 「[Fable 5.2] machines, of a private repository, once however often it is brought.」
func TestWhatDrivesTheBillIsKeptAsEachJobEnds(t *testing.T) {
	now, ctx := time.Date(2026, 12, 17, 12, 30, 0, 0, time.UTC), context.Background()
	gh := newBilled("2026-12-17")
	gh.garden = 1.20
	s := usageServer(t, gh)
	require.NoError(t, s.readUsage(ctx, gh, now))

	ended := now.Add(-time.Minute)
	job := func(id, runner int64, label, action string, private bool) []byte {
		raw, err := json.Marshal(map[string]any{"action": action, "repository": map[string]any{"full_name": "abcd-nl/garden", "private": private},
			"workflow_job": map[string]any{"id": id, "runner_id": runner, "name": "build", "labels": []string{label},
				"started_at": ended.Add(-9*time.Minute - time.Second).Format(time.RFC3339), "completed_at": ended.Format(time.RFC3339)}})
		require.NoError(t, err)
		return raw
	}
	for _, body := range [][]byte{
		job(1, 4, "ubuntu-latest", "completed", true), job(1, 4, "ubuntu-latest", "completed", true), job(2, 4, "ubuntu-latest", "completed", true),
		job(3, 4, "self-hosted", "completed", true), job(4, 0, "ubuntu-latest", "completed", true),
		job(5, 4, "ubuntu-latest", "in_progress", true), job(6, 4, "ubuntu-latest", "completed", false),
	} {
		require.NoError(t, s.jobRan(ctx, "workflow_job", body))
	}
	require.NoError(t, s.jobRan(ctx, "check_run", []byte(`{}`)))

	garden := repoNow(t, s, "garden", now)
	require.Len(t, garden.Jobs, 1)
	assert.Equal(t, 2, garden.Jobs[0].Runs)
	assert.Equal(t, 10, garden.Jobs[0].Longest)
	assert.InDelta(t, 0.12, garden.Jobs[0].Billed, 1e-9)
	assert.InDelta(t, 0.12, garden.PerDay, 1e-9)
	assert.Equal(t, 20, garden.Hours[usageHoursDrawn-1])
}

func TestAWeekBeginsOnMonday(t *testing.T) {
	for day, monday := range map[string]string{"2026-12-14": "2026-12-14", "2026-12-17": "2026-12-14", "2026-12-20": "2026-12-14",
		"2026-12-21": "2026-12-21", "2027-01-01": "2026-12-28"} {
		at, err := time.Parse(time.DateOnly, day)
		require.NoError(t, err)
		from, to := usageWeek(at.Add(13 * time.Hour))
		assert.Equal(t, monday, from.Format(time.DateOnly), day)
		assert.Equal(t, from.AddDate(0, 0, 7), to)
	}
	assert.Len(t, usageMonths(time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)), 2, "the week began in December")
	assert.Len(t, usageMonths(time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)), 1)
}

// 「[Fable 5.2] A node that does not sign as the App reads no bill and says so; it holds nothing.」
func TestANodeThatIsNotTheAppHoldsNothing(t *testing.T) {
	s := keptServer(t, time.Now)
	said, err := s.usageGitHubNow(context.Background(), time.Now())
	require.NoError(t, err)
	assert.Contains(t, said.Why, "does not sign as the GitHub App")
	code, _ := pressUsage(t, s.HandleUsageLimit, usageLimitPath, `{"each":1}`)
	assert.Equal(t, http.StatusBadRequest, code)
}
