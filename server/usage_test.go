package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	noMax   string
	noOff   string
	noOn    string
	states  map[int64]string
	asked   []string
	budgets []*protocol.GitHubBillingBudgetsBudget
	// 「[Opus 5.5] noChange, noMake and noTake are what GitHub answers a change, a new budget and a removal with.」
	noChange, noMake, noTake string
	// 「[Opus 5.5] makeOnly is the one amount a new budget is still made at where noMake refuses the rest.」
	makeOnly int64
}

func newBilled(day string) *billed {
	alerts := &protocol.GitHubBillingBudgetsBudget_BudgetAlerting{WillAlert: true, AlertRecipients: []string{"someone"}}
	return &billed{day: day, states: map[int64]string{1: "active", 2: "disabled_manually", 3: "active"}, budgets: []*protocol.GitHubBillingBudgetsBudget{
		{Id: "p", BudgetProductSku: "packages", BudgetScope: "organization"},
		{Id: "a", BudgetProductSku: "actions", BudgetScope: "organization", BudgetAmount: 20, PreventFurtherUsage: true,
			BudgetType: "ProductPricing", BudgetEntityName: "abcd-nl", BudgetAlerting: alerts}}}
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
	if b.noMax != "" {
		return &protocol.GitHubGetAllBudgetsForAnOrganizationResponse{Error: b.noMax}, nil
	}
	return &protocol.GitHubGetAllBudgetsForAnOrganizationResponse{Success: true, Budgets: b.budgets}, nil
}

func (b *billed) UpdateABudgetForAnOrganization(_ context.Context, asked *protocol.GitHubUpdateABudgetForAnOrganizationRequest) (*protocol.GitHubCreateABudgetForAnOrganizationResponse, error) {
	b.asked = append(b.asked, fmt.Sprintf("change %s %d", asked.BudgetId, asked.BudgetAmount))
	if b.noChange != "" {
		return &protocol.GitHubCreateABudgetForAnOrganizationResponse{Error: b.noChange}, nil
	}
	for _, one := range b.budgets {
		if one.Id == asked.BudgetId {
			one.BudgetAmount = asked.BudgetAmount
		}
	}
	return &protocol.GitHubCreateABudgetForAnOrganizationResponse{Success: true}, nil
}

func (b *billed) CreateABudgetForAnOrganization(_ context.Context, asked *protocol.GitHubCreateABudgetForAnOrganizationRequest) (*protocol.GitHubCreateABudgetForAnOrganizationResponse, error) {
	b.asked = append(b.asked, fmt.Sprintf("make %s %s %d stops=%v alerts=%v", asked.BudgetProductSku, asked.BudgetScope, asked.BudgetAmount, asked.GetPreventFurtherUsage(), asked.GetBudgetAlerting().GetAlertRecipients()))
	if b.noMake != "" && asked.BudgetAmount != b.makeOnly {
		return &protocol.GitHubCreateABudgetForAnOrganizationResponse{Error: b.noMake}, nil
	}
	if slices.ContainsFunc(b.budgets, isActionsBudget) {
		return &protocol.GitHubCreateABudgetForAnOrganizationResponse{Error: "GitHub POST /organizations/abcd-nl/settings/billing/budgets answered 409: A budget with the same scope and entity already exists."}, nil
	}
	made := &protocol.GitHubBillingBudgetsBudget{Id: "new", BudgetProductSku: asked.BudgetProductSku, BudgetScope: asked.BudgetScope, BudgetAmount: asked.BudgetAmount}
	b.budgets = append(b.budgets, made)
	return &protocol.GitHubCreateABudgetForAnOrganizationResponse{Success: true, Budget: made}, nil
}

func (b *billed) DeleteABudgetForAnOrganization(_ context.Context, asked *protocol.GitHubDeleteABudgetForAnOrganizationRequest) (*protocol.GitHubDeleteABudgetForAnOrganizationResponse, error) {
	b.asked = append(b.asked, "take "+asked.BudgetId)
	if b.noTake != "" {
		return &protocol.GitHubDeleteABudgetForAnOrganizationResponse{Error: b.noTake}, nil
	}
	b.budgets = slices.DeleteFunc(b.budgets, func(one *protocol.GitHubBillingBudgetsBudget) bool { return one.Id == asked.BudgetId })
	return &protocol.GitHubDeleteABudgetForAnOrganizationResponse{Success: true}, nil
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
	if b.noOff != "" {
		return &protocol.GitHubDisableAWorkflowResponse{Error: b.noOff}, nil
	}
	if asked.WorkflowId == "1" {
		b.states[1] = "disabled_manually"
	}
	return &protocol.GitHubDisableAWorkflowResponse{Success: true}, nil
}

func (b *billed) EnableAWorkflow(_ context.Context, asked *protocol.GitHubEnableAWorkflowRequest) (*protocol.GitHubEnableAWorkflowResponse, error) {
	b.asked = append(b.asked, "on "+asked.Repo+" "+asked.WorkflowId)
	if b.noOn != "" {
		return &protocol.GitHubEnableAWorkflowResponse{Error: b.noOn}, nil
	}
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

// 「[Fable 5.2] aThursday is when a test is that asks for no other time.」
var aThursday = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

func usageServer(t *testing.T, gh *billed) *QNTXServer {
	s := keptServer(t, time.Now)
	s.usageAsks = gh
	s.usage.clock = func() time.Time { return aThursday }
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
	now, ctx := aThursday, context.Background()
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
	now := aThursday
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
		`{"repo":"abcd-nl/shed","each":0}`, `{"repo":"abcd-nl/shed","each":1001}`, `{"repo":"abcd-nl/garden","give":true,"paused":true}`} {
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

// "i want the pause to be there as well"
// 「[Fable 5.2] Far from its ceiling a repository is paused too: it starts no new runs until it is resumed, given more,」
// 「[Fable 5.2] or it is Monday.」
func TestARepositoryIsPausedWheneverROOTSays(t *testing.T) {
	ctx := context.Background()
	for _, on := range []string{`{"repo":"abcd-nl/garden","paused":false}`, `{"repo":"abcd-nl/garden","give":true}`, "monday"} {
		gh := newBilled("2026-12-17")
		gh.garden = 0.40
		s := usageServer(t, gh)
		require.NoError(t, s.readUsage(ctx, gh, aThursday))
		code, said := pressUsage(t, s.HandleUsageRepo, usageRepoPath, `{"repo":"abcd-nl/garden","paused":true}`)
		require.Equal(t, http.StatusOK, code)
		assert.Equal(t, []string{"off garden 1"}, gh.took())
		assert.True(t, said.Owners[0].Repos[0].Paused)
		assert.False(t, said.Owners[0].Repos[0].Hit)
		require.NoError(t, s.readUsage(ctx, gh, aThursday.Add(time.Hour)))
		assert.Empty(t, gh.took())
		assert.True(t, repoNow(t, s, "garden", aThursday).Paused, "a reading leaves it paused")
		if on == "monday" {
			require.NoError(t, s.readUsage(ctx, gh, time.Date(2026, 12, 21, 0, 1, 0, 0, time.UTC)))
		} else {
			code, said = pressUsage(t, s.HandleUsageRepo, usageRepoPath, on)
			require.Equal(t, http.StatusOK, code)
			assert.False(t, said.Owners[0].Repos[0].Paused)
		}
		assert.Equal(t, []string{"on garden 1"}, gh.took(), on)
	}
}

// 「[Fable 5.2] Resumed at its ceiling it is held still, and red again.」
func TestResumedAtItsCeilingARepositoryIsHeldStill(t *testing.T) {
	gh := newBilled("2026-12-17")
	gh.garden = 3.40
	s := usageServer(t, gh)
	require.NoError(t, s.readUsage(context.Background(), gh, aThursday))
	gh.took()
	for _, paused := range []bool{true, false} {
		code, said := pressUsage(t, s.HandleUsageRepo, usageRepoPath, fmt.Sprintf(`{"repo":"abcd-nl/garden","paused":%t}`, paused))
		require.Equal(t, http.StatusOK, code)
		assert.True(t, said.Owners[0].Repos[0].Hit)
		assert.Equal(t, paused, said.Owners[0].Repos[0].Paused)
	}
	assert.Empty(t, gh.took())
}

// "just like the sentry one, i want to be able to edit the 3.00"
// 「[Fable 5.2] A repository's own ceiling is its alone, stands week after week, and what is given comes on top of it.」
func TestARepositoryHasACeilingOfItsOwn(t *testing.T) {
	ctx := context.Background()
	gh := newBilled("2026-12-17")
	gh.garden, gh.shed = 3.40, 0.45
	s := usageServer(t, gh)
	require.NoError(t, s.readUsage(ctx, gh, aThursday))
	assert.Equal(t, []string{"off garden 1"}, gh.took())

	code, _ := pressUsage(t, s.HandleUsageRepo, usageRepoPath, `{"repo":"abcd-nl/garden","each":5}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"on garden 1"}, gh.took())
	code, _ = pressUsage(t, s.HandleUsageRepo, usageRepoPath, `{"repo":"abcd-nl/garden","give":true}`)
	require.Equal(t, http.StatusOK, code)
	code, _ = pressUsage(t, s.HandleUsageLimit, usageLimitPath, `{"each":2}`)
	require.Equal(t, http.StatusOK, code)
	garden, shed := repoNow(t, s, "garden", aThursday), repoNow(t, s, "shed", aThursday)
	assert.Equal(t, []float64{5, 5.5}, []float64{garden.Each, garden.Ceiling})
	assert.Equal(t, []float64{2, 2}, []float64{shed.Each, shed.Ceiling})

	gh.day, gh.garden = "2026-12-21", 0.10
	monday := time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC)
	require.NoError(t, s.readUsage(ctx, gh, monday))
	assert.Equal(t, 5.0, repoNow(t, s, "garden", monday).Ceiling)
	assert.Empty(t, gh.took())
}

// 「[Fable 5.2] The budget is shown and decides nothing: not read, a repository is held all the same.」
func TestABudgetNotReadHoldsARepositoryAllTheSame(t *testing.T) {
	ctx := context.Background()
	gh := newBilled("2026-12-17")
	gh.garden, gh.noMax = 3.10, "GitHub GET /organizations/abcd-nl/settings/billing/budgets answered 403: no"
	s := usageServer(t, gh)
	require.ErrorContains(t, s.readUsage(ctx, gh, aThursday), gh.noMax)
	assert.Equal(t, []string{"off garden 1"}, gh.took())
	said, err := s.usageGitHubNow(ctx, aThursday)
	require.NoError(t, err)
	assert.Contains(t, said.Owners[0].Why, gh.noMax)
	assert.Nil(t, said.Owners[0].Max)
}

// 「[Fable 5.2] What GitHub would not switch off is not the node's to switch on; where it is not known, it is.」
func TestOnlyWhatTheNodeSwitchedOffIsSwitchedOn(t *testing.T) {
	for noOff, on := range map[string][]string{
		"GitHub PUT /repos/abcd-nl/garden/actions/workflows/1/disable answered 403: no":  nil,
		"GitHub PUT /repos/abcd-nl/garden/actions/workflows/1/disable answered 502: bad": {"on garden 1"},
	} {
		ctx := context.Background()
		gh := newBilled("2026-12-17")
		gh.garden, gh.noOff = 3.10, noOff
		s := usageServer(t, gh)
		require.ErrorContains(t, s.readUsage(ctx, gh, aThursday), noOff)
		assert.Contains(t, repoNow(t, s, "garden", aThursday).NotDone, noOff)
		gh.took()
		code, _ := pressUsage(t, s.HandleUsageRepo, usageRepoPath, `{"repo":"abcd-nl/garden","give":true}`)
		require.Equal(t, http.StatusOK, code)
		assert.Equal(t, on, gh.took(), noOff)
	}
}

// 「[Fable 5.2] The App away from a repository for a while is no workflow gone: it is switched on once the App is back,」
// 「[Fable 5.2] and until then the repository is there to be seen, though this week it is billed nothing.」
func TestAWorkflowNotSwitchedOnIsSeenAndTriedAgain(t *testing.T) {
	ctx, monday := context.Background(), time.Date(2026, 12, 21, 0, 10, 0, 0, time.UTC)
	gh := newBilled("2026-12-17")
	gh.garden = 3.10
	s := usageServer(t, gh)
	require.NoError(t, s.readUsage(ctx, gh, aThursday))
	assert.Equal(t, []string{"off garden 1"}, gh.took())

	said, err := s.usageGitHubNow(ctx, monday)
	require.NoError(t, err)
	assert.Empty(t, said.Owners[0].Repos, "last week's bill puts nothing at this week's ceiling")
	assert.Contains(t, said.Owners[0].Why, "of this week is not read yet")
	s.usage.clock = func() time.Time { return monday }
	code, _ := pressUsage(t, s.HandleUsageRepo, usageRepoPath, `{"repo":"abcd-nl/garden","paused":true}`)
	assert.Equal(t, http.StatusBadRequest, code)

	gh.noOn = "no installation of the App was found for abcd-nl/garden: GitHub GET /repos/abcd-nl/garden/installation answered 404: Not Found"
	require.ErrorContains(t, s.readUsage(ctx, gh, monday), gh.noOn)
	assert.Contains(t, repoNow(t, s, "garden", monday).NotDone, gh.noOn)
	gh.took()
	gh.noOn = ""
	require.NoError(t, s.readUsage(ctx, gh, monday))
	assert.Equal(t, []string{"on garden 1"}, gh.took())

	_, err = s.nodeDB.Exec(`INSERT INTO usage_held (repo, workflow, name, at) VALUES ('abcd-nl/garden', 1, '.github/workflows/ci.yml', '')`)
	require.NoError(t, err)
	gh.noOn = "GitHub PUT /repos/abcd-nl/garden/actions/workflows/1/enable answered 404: Not Found"
	require.NoError(t, s.readUsage(ctx, gh, monday), "one GitHub no longer has is forgotten")
	held, err := s.usageHeldNow(ctx)
	require.NoError(t, err)
	assert.Empty(t, held)
}

// 「[Fable 5.2] Given more and no longer paused are kept together or not at all, so pressed again it is given once.」
func TestAPressNotKeptGivesNothing(t *testing.T) {
	ctx := context.Background()
	gh := newBilled("2026-12-17")
	gh.garden = 3.10
	s := usageServer(t, gh)
	require.NoError(t, s.readUsage(ctx, gh, aThursday))
	_, err := s.nodeDB.Exec(`CREATE TRIGGER no_press BEFORE UPDATE ON usage_hits BEGIN SELECT RAISE(ABORT, 'not now'); END`)
	require.NoError(t, err)
	code, _ := pressUsage(t, s.HandleUsageRepo, usageRepoPath, `{"repo":"abcd-nl/garden","give":true}`)
	assert.Equal(t, http.StatusInternalServerError, code)
	assert.Equal(t, 3.0, repoNow(t, s, "garden", aThursday).Ceiling)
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

// "The $20.00 is shown, but you can't change it there. lame"
func TestAnOrganizationsMonthIsChangedWhereItStands(t *testing.T) {
	gh := newBilled("2026-12-17")
	s := usageServer(t, gh)
	ctx := context.Background()
	require.NoError(t, s.readUsage(ctx, gh, aThursday))
	gh.took()

	code, said := pressUsage(t, s.HandleUsageLimit, usageLimitPath, `{"owner": "abcd-nl", "max": 25}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"change a 25"}, gh.took())
	assert.Equal(t, 25.0, *said.Owners[0].Max)
}

// 「[Opus 5.5] Refused a change as the App, the old budget goes and one is made anew with its settings.」
func TestAMonthTheAppMayNotChangeIsMadeAnew(t *testing.T) {
	gh := newBilled("2026-12-17")
	s := usageServer(t, gh)
	ctx := context.Background()
	require.NoError(t, s.readUsage(ctx, gh, aThursday))
	gh.took()
	gh.noChange = "GitHub PATCH /organizations/abcd-nl/settings/billing/budgets/a answered 403: Resource not accessible by integration"

	code, said := pressUsage(t, s.HandleUsageLimit, usageLimitPath, `{"owner": "abcd-nl", "max": 25}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"change a 25", "take a", "make actions organization 25 stops=true alerts=[someone]"}, gh.took())
	assert.Equal(t, 25.0, *said.Owners[0].Max)
	require.NoError(t, s.readUsage(ctx, gh, aThursday))
	said, err := s.usageGitHubNow(ctx, aThursday)
	require.NoError(t, err)
	assert.Equal(t, 25.0, *said.Owners[0].Max)
}

// 「[Opus 5.5] Taken away and not made anew, the old budget is made again, and why is said.」
func TestAMonthNotMadeAnewKeepsTheOldOne(t *testing.T) {
	gh := newBilled("2026-12-17")
	s := usageServer(t, gh)
	ctx := context.Background()
	require.NoError(t, s.readUsage(ctx, gh, aThursday))
	gh.took()
	gh.noChange = "GitHub PATCH /organizations/abcd-nl/settings/billing/budgets/a answered 403: Resource not accessible by integration"
	gh.noMake, gh.makeOnly = "GitHub POST /organizations/abcd-nl/settings/billing/budgets answered 400: Bad request", 20

	w := httptest.NewRecorder()
	s.HandleUsageLimit(w, httptest.NewRequest(http.MethodPost, usageLimitPath, bytes.NewBufferString(`{"owner": "abcd-nl", "max": 25}`)))
	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.Contains(t, w.Body.String(), "Bad request")
	assert.Contains(t, w.Body.String(), "the one of $20 is made again")
	assert.Equal(t, []string{"change a 25", "take a", "make actions organization 25 stops=true alerts=[someone]", "make actions organization 20 stops=true alerts=[someone]"}, gh.took())
	require.NoError(t, s.readUsage(ctx, gh, aThursday))
	said, err := s.usageGitHubNow(ctx, aThursday)
	require.NoError(t, err)
	assert.Equal(t, 20.0, *said.Owners[0].Max)
}

// 「[Opus 5.5] Taken away and made neither anew nor again, it is said that the organization has no budget now.」
func TestAMonthMadeNeitherAnewNorAgainSaysSo(t *testing.T) {
	gh := newBilled("2026-12-17")
	s := usageServer(t, gh)
	require.NoError(t, s.readUsage(context.Background(), gh, aThursday))
	gh.took()
	gh.noChange = "GitHub PATCH /organizations/abcd-nl/settings/billing/budgets/a answered 404: Not found."
	gh.noMake = "GitHub POST /organizations/abcd-nl/settings/billing/budgets answered 500: Server Error"

	w := httptest.NewRecorder()
	s.HandleUsageLimit(w, httptest.NewRequest(http.MethodPost, usageLimitPath, bytes.NewBufferString(`{"owner": "abcd-nl", "max": 25}`)))
	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.Contains(t, w.Body.String(), "abcd-nl HAS NO ACTIONS BUDGET ON GITHUB NOW")
}

// 「[Opus 5.5] Not let to take the old one away, nothing is made.」
func TestAMonthNotTakenAwayIsNotMadeAnew(t *testing.T) {
	gh := newBilled("2026-12-17")
	s := usageServer(t, gh)
	require.NoError(t, s.readUsage(context.Background(), gh, aThursday))
	gh.took()
	gh.noChange = "GitHub PATCH /organizations/abcd-nl/settings/billing/budgets/a answered 404: Not found."
	gh.noTake = "GitHub DELETE /organizations/abcd-nl/settings/billing/budgets/a answered 404: Not found."

	w := httptest.NewRecorder()
	s.HandleUsageLimit(w, httptest.NewRequest(http.MethodPost, usageLimitPath, bytes.NewBufferString(`{"owner": "abcd-nl", "max": 25}`)))
	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.Contains(t, w.Body.String(), "the one of $20 stands")
	assert.Equal(t, []string{"change a 25", "take a"}, gh.took())
}

// 「[Opus 5.5] A change refused for anything but the App makes nothing anew.」
func TestAMonthGitHubRefusesIsNotMadeAnew(t *testing.T) {
	gh := newBilled("2026-12-17")
	s := usageServer(t, gh)
	ctx := context.Background()
	require.NoError(t, s.readUsage(ctx, gh, aThursday))
	gh.took()
	gh.noChange = "GitHub PATCH /organizations/abcd-nl/settings/billing/budgets/a answered 400: Bad request"

	w := httptest.NewRecorder()
	s.HandleUsageLimit(w, httptest.NewRequest(http.MethodPost, usageLimitPath, bytes.NewBufferString(`{"owner": "abcd-nl", "max": 25}`)))
	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.Equal(t, []string{"change a 25"}, gh.took())
}

// 「[Opus 5.5] GitHub keeps a budget in whole dollars: anything else is refused before GitHub is asked.」
func TestAMonthIsWholeDollars(t *testing.T) {
	gh := newBilled("2026-12-17")
	s := usageServer(t, gh)
	require.NoError(t, s.readUsage(context.Background(), gh, aThursday))
	gh.took()
	for _, body := range []string{`{"owner": "abcd-nl", "max": 25.5}`, `{"owner": "abcd-nl", "max": 0}`, `{"owner": "abcd-nl", "max": 25, "each": 3}`} {
		code, _ := pressUsage(t, s.HandleUsageLimit, usageLimitPath, body)
		assert.Equal(t, http.StatusBadRequest, code, body)
	}
	assert.Empty(t, gh.took())
}

// 「[Opus 5.5] GitHub answers the App's change of a budget it just listed with 404: that, too, makes it anew.」
func TestAMonthGitHubSaysIsNotFoundIsMadeAnew(t *testing.T) {
	gh := newBilled("2026-12-17")
	s := usageServer(t, gh)
	ctx := context.Background()
	require.NoError(t, s.readUsage(ctx, gh, aThursday))
	gh.took()
	gh.noChange = "GitHub PATCH /organizations/abcd-nl/settings/billing/budgets/a answered 404: Not found."

	code, said := pressUsage(t, s.HandleUsageLimit, usageLimitPath, `{"owner": "abcd-nl", "max": 21}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"change a 21", "take a", "make actions organization 21 stops=true alerts=[someone]"}, gh.took())
	assert.Equal(t, 21.0, *said.Owners[0].Max)
}
