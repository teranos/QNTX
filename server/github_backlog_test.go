package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] backlogHeld is the keys work waits at, held in a map: what etcd would hold.」
type backlogHeld struct {
	held    map[string]string
	refuses error
}

func (b *backlogHeld) Place(key string, item []byte) (bool, error) {
	if b.refuses != nil {
		return false, b.refuses
	}
	if _, stands := b.held[key]; stands {
		return false, nil
	}
	b.held[key] = string(item)
	return true, nil
}

func (b *backlogHeld) Take(key string) error {
	if b.refuses != nil {
		return b.refuses
	}
	delete(b.held, key)
	return nil
}

// 「[Fable 5.2] A workflow_job delivery, with the fields GitHub's job carries that the backlog reads.」
func workflowJob(action string, id int64, labels ...string) []byte {
	body, _ := json.Marshal(map[string]any{
		"action": action,
		"workflow_job": map[string]any{
			"id":            id,
			"run_id":        9,
			"html_url":      "https://github.com/teranos/pyre/actions/runs/9/job/" + jsonNumber(id),
			"name":          "qntx",
			"workflow_name": "build",
			"head_sha":      "0123456789abcdef0123456789abcdef01234567",
			"labels":        labels,
		},
		"repository": map[string]any{"full_name": "teranos/pyre"},
	})
	return body
}

func jsonNumber(n int64) string {
	out, _ := json.Marshal(n)
	return string(out)
}

// 「[Fable 5.2] A node whose webhook is open, with a stand-in for etcd, and what a delivery of」
// 「[Fable 5.2] event and body is answered.」
func backlogNode(t *testing.T) (*gitHub, *backlogHeld, func(event string, body []byte) (int, map[string]any)) {
	t.Helper()
	s := githubKnowingServer(t)
	secret, err := s.authHandler.NewGitHubWebhook(rootAccount)
	require.NoError(t, err)
	keys := &backlogHeld{held: map[string]string{}}
	s.backlogKept = keys
	g := &gitHub{host: commentsHost{QNTXServer: s}}
	deliver := func(event string, body []byte) (int, map[string]any) {
		w := httptest.NewRecorder()
		g.HandleGitHubWebhook(w, signedDelivery(t, secret, event, "delivery", body))
		var answered map[string]any
		if w.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answered), w.Body.String())
		}
		return w.Code, answered
	}
	return g, keys, deliver
}

func backlogOn(t *testing.T, g *gitHub, on string) {
	t.Helper()
	said, refused := g.signum().Answers["backlog"](asRoot(), sigil.Sent{"enabled": on})
	require.Nil(t, refused, refused.GetSays())
	assert.Equal(t, on == "true", said.(*protocol.GitHubBacklog).Enabled)
}

// "--> work get's placed into etcd"
// "so it's no longer unconditional K"
func TestAJobThatWaitsForAMachineIsPlacedInEtcd(t *testing.T) {
	g, keys, deliver := backlogNode(t)
	backlogOn(t, g, "true")

	code, answered := deliver("workflow_job", workflowJob("queued", 7001, "self-hosted", "linux"))
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "placed /backlog/github-job/7001", answered["backlog"])

	item, placed := keys.held["/backlog/github-job/7001"]
	require.True(t, placed, "the job is at no key: %v", keys.held)
	var job waitingJob
	require.NoError(t, json.Unmarshal([]byte(item), &job))
	assert.Equal(t, waitingJob{
		HTMLURL:      "https://github.com/teranos/pyre/actions/runs/9/job/7001",
		Labels:       []string{"self-hosted", "linux"},
		WorkflowName: "build",
		Name:         "qntx",
		HeadSHA:      "0123456789abcdef0123456789abcdef01234567",
	}, job)
	// 「[Fable 5.2] One line, as mycelia takes an item (its itemOf).」
	assert.NotContains(t, item, "\n")
	assert.LessOrEqual(t, len(item), backlogItemBytes)
}

// 「[Fable 5.2] GitHub sends a delivery again, and another node may be forwarded the same one:」
// 「[Fable 5.2] the key that stands is left as it is.」
func TestAJobPlacedOnceIsNotWrittenOver(t *testing.T) {
	g, keys, deliver := backlogNode(t)
	backlogOn(t, g, "true")
	keys.held["/backlog/github-job/7"] = "as it was placed"

	code, answered := deliver("workflow_job", workflowJob("queued", 7, "self-hosted"))
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "stands /backlog/github-job/7", answered["backlog"])
	assert.Equal(t, "as it was placed", keys.held["/backlog/github-job/7"])
}

// 「[Fable 5.2] In progress, a machine has it; completed, nobody will: it waits no more.」
func TestAJobThatNoLongerWaitsIsTakenOut(t *testing.T) {
	for _, action := range []string{"in_progress", "completed"} {
		g, keys, deliver := backlogNode(t)
		backlogOn(t, g, "true")
		code, _ := deliver("workflow_job", workflowJob("queued", 7, "self-hosted", "linux"))
		require.Equal(t, http.StatusOK, code)
		require.Len(t, keys.held, 1)

		code, answered := deliver("workflow_job", workflowJob(action, 7, "self-hosted", "linux"))
		require.Equal(t, http.StatusOK, code)
		assert.Equal(t, "taken out /backlog/github-job/7", answered["backlog"], action)
		assert.Empty(t, keys.held, action)
	}
}

// 「[Fable 5.2] A job GitHub runs on its own machines waits for none of ours.」
func TestAJobForGitHubsOwnMachinesIsNotPlaced(t *testing.T) {
	g, keys, deliver := backlogNode(t)
	backlogOn(t, g, "true")
	code, answered := deliver("workflow_job", workflowJob("queued", 7, "ubuntu-latest"))
	require.Equal(t, http.StatusOK, code)
	assert.NotContains(t, answered, "backlog")
	assert.Empty(t, keys.held)
}

// 「[Fable 5.2] Off until ROOT turns it on, and off again when ROOT says so: nothing is placed,」
// 「[Fable 5.2] and status says which it is.」
func TestTheBacklogIsROOTsToTurnOn(t *testing.T) {
	g, keys, deliver := backlogNode(t)
	status := func() *protocol.GitHubStatus {
		said, refused := g.signum().Answers["status"](asRoot(), sigil.Sent{})
		require.Nil(t, refused, refused.GetSays())
		return said.(*protocol.GitHubStatus)
	}
	assert.False(t, status().Backlog)
	code, answered := deliver("workflow_job", workflowJob("queued", 7, "self-hosted"))
	require.Equal(t, http.StatusOK, code)
	assert.NotContains(t, answered, "backlog")
	assert.Empty(t, keys.held)

	backlogOn(t, g, "true")
	assert.True(t, status().Backlog)
	backlogOn(t, g, "false")
	assert.False(t, status().Backlog)
	code, _ = deliver("workflow_job", workflowJob("queued", 7, "self-hosted"))
	require.Equal(t, http.StatusOK, code)
	assert.Empty(t, keys.held)

	_, refused := g.signum().Answers["backlog"](asRoot(), sigil.Sent{"enabled": "perhaps"})
	require.NotNil(t, refused)
	assert.Equal(t, "enabled", refused.Param)
}

// 「[Fable 5.2] A node that names no etcd has nowhere to place work, and is not turned on.」
func TestTheBacklogIsNotTurnedOnWhereThereIsNoEtcd(t *testing.T) {
	s := githubKnowingServer(t)
	g := &gitHub{host: commentsHost{QNTXServer: s}}
	if s.backlogKeys() != nil {
		t.Skip("this machine's am.toml names an etcd")
	}
	_, refused := g.signum().Answers["backlog"](asRoot(), sigil.Sent{"enabled": "true"})
	require.NotNil(t, refused)
	assert.Contains(t, refused.Says, "names no etcd")
	settings, err := s.nodeRecords().GitHub()
	require.NoError(t, err)
	assert.False(t, settings.Backlog)
}

// 「[Fable 5.2] What etcd did not take is answered 503: GitHub keeps it as a delivery the node」
// 「[Fable 5.2] never answered, which the node asks for again (github_deliveries.go, unanswered).」
func TestAJobEtcdDidNotTakeIsADeliveryNotAnswered(t *testing.T) {
	g, keys, deliver := backlogNode(t)
	backlogOn(t, g, "true")
	keys.refuses = errors.New("etcd is down")
	for _, action := range []string{"queued", "completed"} {
		code, _ := deliver("workflow_job", workflowJob(action, 7, "self-hosted"))
		assert.Equal(t, http.StatusServiceUnavailable, code, action)
		assert.True(t, unanswered(int64(code)), action)
	}
}

// 「[Fable 5.2] A job longer than an item holds is not cut to fit: it is said, and the」
// 「[Fable 5.2] delivery is taken, as sent again it would read the same.」
func TestAJobThatIsNoItemIsSaidAndNotPlaced(t *testing.T) {
	g, keys, deliver := backlogNode(t)
	backlogOn(t, g, "true")
	long := append([]string{"self-hosted"}, strings.Repeat("l", backlogItemBytes))
	code, answered := deliver("workflow_job", workflowJob("queued", 7, long...))
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, answered["backlog"], "error: job 7 is")
	assert.Empty(t, keys.held)

	_, err := backlogItem(gitHubWorkflowJob{})
	assert.Error(t, err, "a delivery naming no job made an item")
}

// 「[Fable 5.2] Any other event leaves the backlog alone, on or off.」
func TestOnlyAWorkflowJobReachesTheBacklog(t *testing.T) {
	g, keys, deliver := backlogNode(t)
	backlogOn(t, g, "true")
	code, answered := deliver("check_run", workflowJob("queued", 7, "self-hosted"))
	require.Equal(t, http.StatusOK, code)
	assert.NotContains(t, answered, "backlog")
	assert.Empty(t, keys.held)
}
