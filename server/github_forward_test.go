package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	"github.com/teranos/QNTX/pulse/async"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// 「[Opus 5.5] signedDelivery is a delivery as GitHub would hand it to the node.」
func signedDelivery(t *testing.T, secret, event, guid string, body []byte) *http.Request {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	r := httptest.NewRequest(http.MethodPost, githubWebhookPath, bytes.NewReader(body))
	r.Header.Set("X-GitHub-Event", event)
	r.Header.Set("X-GitHub-Delivery", guid)
	r.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	return r
}

func TestAForwardIsTheNewestLineOfItsURLAndOffIsNotAForward(t *testing.T) {
	s := githubKnowingServer(t)
	records := s.nodeRecords()
	require.NoError(t, records.SetForward(rootAccount, GitHubForward{URL: "http://10.88.0.2:8770/github/webhook", Enabled: true}))

	forwards, err := records.Forwards()
	require.NoError(t, err)
	require.Len(t, forwards, 1)
	assert.Equal(t, "http://10.88.0.2:8770/github/webhook", forwards[0].URL)

	require.NoError(t, records.SetForward(rootAccount, GitHubForward{URL: "http://10.88.0.2:8770/github/webhook", Enabled: false}))
	forwards, err = records.Forwards()
	require.NoError(t, err)
	assert.Empty(t, forwards)
}

func TestAForwardNamesAnHTTPURLWithAHost(t *testing.T) {
	for _, url := range []string{"http://10.88.0.2:8770/github/webhook", "https://k.abcd.nl/github/webhook"} {
		assert.NoError(t, forwardURL(url), url)
	}
	for _, url := range []string{"", "10.88.0.2:8770/github/webhook", "ftp://k/github/webhook", "http:///github/webhook"} {
		assert.Error(t, forwardURL(url), url)
	}
}

// 「[Opus 5.5] What the far node verifies is what GitHub signed: the body and the signature」
// 「[Opus 5.5] arrive untouched, so a node holding the App's secret takes the delivery.」
func TestAForwardCarriesTheDeliveryUntouched(t *testing.T) {
	body := []byte(`{"ref":"refs/heads/main"}`)
	var got *http.Request
	var gotBody []byte
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		gotBody, _ = io.ReadAll(r.Body)
	}))
	defer far.Close()

	job, err := forwardJob(far.URL, "push", "guid-1", "sha256=abc", body)
	require.NoError(t, err)
	require.NoError(t, (&forwardHandler{client: far.Client(), logger: zap.NewNop().Sugar()}).Execute(context.Background(), job))

	assert.Equal(t, body, gotBody)
	assert.Equal(t, "push", got.Header.Get("X-GitHub-Event"))
	assert.Equal(t, "guid-1", got.Header.Get("X-GitHub-Delivery"))
	assert.Equal(t, "sha256=abc", got.Header.Get("X-Hub-Signature-256"))
}

// 「[Opus 5.5] A status the far node gave itself is an answer, and sending it again changes」
// 「[Opus 5.5] nothing. Only silence is swept.」
func TestOnlyAForwardNobodyAnsweredIsSentAgain(t *testing.T) {
	status := http.StatusServiceUnavailable
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
	defer far.Close()
	queue := async.NewQueue(qntxtest.CreateTestDB(t))
	handler := &forwardHandler{client: far.Client(), logger: zap.NewNop().Sugar()}

	fail := func(guid string) string {
		job, err := forwardJob(far.URL, "push", guid, "sha256=abc", []byte(`{}`))
		require.NoError(t, err)
		require.NoError(t, queue.Enqueue(job))
		failure := handler.Execute(context.Background(), job)
		require.Error(t, failure)
		require.NoError(t, queue.FailJob(job.ID, failure))
		return job.ID
	}
	silent := fail("silent")
	status = http.StatusNotFound
	answered := fail("answered")

	swept, err := sweepForwards(queue, &handler.silent, zap.NewNop().Sugar())
	require.NoError(t, err)
	assert.Equal(t, 1, swept)

	job, err := queue.GetJob(silent)
	require.NoError(t, err)
	assert.Equal(t, async.JobStatusQueued, job.Status)
	job, err = queue.GetJob(answered)
	require.NoError(t, err)
	assert.Equal(t, async.JobStatusFailed, job.Status)
}

// 「[Opus 5.5] The forward is written before the delivery is handled, so the far node gets」
// 「[Opus 5.5] what this node goes on to be slow over.」
func TestTheWebhookForwardsWhatItVerifiedAndNothingElse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, _ := artifactServingServer(t, nil, nil)
	secret, err := s.authHandler.NewGitHubWebhook(rootAccount)
	require.NoError(t, err)
	require.NoError(t, s.nodeRecords().SetForward(rootAccount, GitHubForward{URL: "http://10.88.0.2:8770/github/webhook", Enabled: true}))
	body := []byte(`{"action":"completed","workflow_run":{"id":9,"conclusion":"failure","created_at":"2026-10-12T10:00:00Z"},"repository":{"full_name":"teranos/pyre"}}`)

	w := httptest.NewRecorder()
	s.HandleGitHubWebhook(w, signedDelivery(t, "not the secret", "workflow_run", "forged", body))
	require.Equal(t, http.StatusUnauthorized, w.Code)
	jobs, err := s.daemon.GetQueue().ListEveryJob(10)
	require.NoError(t, err)
	assert.Empty(t, jobs, "a delivery the node refused went on to another node")

	w = httptest.NewRecorder()
	s.HandleGitHubWebhook(w, signedDelivery(t, secret, "workflow_run", "guid-2", body))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	jobs, err = s.daemon.GetQueue().ListEveryJob(10)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	assert.Equal(t, forwardHandlerName, jobs[0].HandlerName)
	assert.Equal(t, async.JobStatusQueued, jobs[0].Status)
}

// 「[Opus 5.5] A node the App's webhook does not point at holds the secret of the node it does.」
func TestANodeTakesTheSecretOfTheNodeThatForwardsToIt(t *testing.T) {
	s := githubKnowingServer(t)
	require.NoError(t, s.authHandler.SetGitHubWebhook(rootAccount, "the secret q holds"))
	secret, active, err := s.authHandler.GitHubWebhook()
	require.NoError(t, err)
	assert.True(t, active)
	assert.Equal(t, "the secret q holds", secret)
}

// "another FUCK is how we abuse the sentry error budget, i dont think all 1900 of them are truly separate ones if you get me"
// 「[Opus 5.5] A node that does not answer is said once, not once a delivery, and its」
// 「[Opus 5.5] answering again is said once, with how many it missed.」
func TestAForwardNodeThatStoppedAnsweringIsSaidOnceAndItsReturnOnce(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer far.Close()
	core, said := observer.New(zap.DebugLevel)
	handler := &forwardHandler{client: far.Client(), logger: zap.New(core).Sugar()}
	deliver := func(guid string) error {
		job, err := forwardJob(far.URL, "push", guid, "sha256=abc", []byte(`{}`))
		require.NoError(t, err)
		return handler.Execute(context.Background(), job)
	}

	for _, guid := range []string{"a", "b", "c"} {
		require.Error(t, deliver(guid))
	}
	down.Store(false)
	require.NoError(t, deliver("d"))
	require.NoError(t, deliver("e"))

	assert.Equal(t, 1, said.FilterLevelExact(zap.WarnLevel).Len(), "the node's silence is said once")
	assert.Equal(t, 2, said.FilterLevelExact(zap.DebugLevel).Len(), "each delivery after the first is said at debug")
	assert.Zero(t, said.FilterLevelExact(zap.ErrorLevel).Len(), "a node that is down is no error of this node's")
	back := said.FilterLevelExact(zap.InfoLevel).All()
	if assert.Len(t, back, 1, "the node's return is said once") {
		assert.EqualValues(t, 3, back[0].ContextMap()["missed"])
	}
}

// 「[Opus 5.5] A delivery the node took that arrives again is answered and not handled twice: it is not」
// 「[Opus 5.5] forwarded again, and no false error says it was not queued. That it arrived again is said」
// 「[Opus 5.5] once for its sender, with who sent it.」
func TestADeliveryArrivingAgainIsNotHandledTwiceAndIsSaidOnceForItsSender(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, _ := artifactServingServer(t, nil, nil)
	core, said := observer.New(zap.DebugLevel)
	s.logger = zap.New(core).Sugar()
	secret, err := s.authHandler.NewGitHubWebhook(rootAccount)
	require.NoError(t, err)
	require.NoError(t, s.nodeRecords().SetForward(rootAccount, GitHubForward{URL: "http://10.88.0.2:8770/github/webhook", Enabled: true}))
	body := []byte(`{"action":"completed","workflow_run":{"id":9,"conclusion":"failure","created_at":"2026-10-12T10:00:00Z"},"repository":{"full_name":"teranos/pyre"}}`)

	first := httptest.NewRecorder()
	s.HandleGitHubWebhook(first, signedDelivery(t, secret, "workflow_run", "guid-once", body))
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())

	for range 2 {
		again := httptest.NewRecorder()
		s.HandleGitHubWebhook(again, signedDelivery(t, secret, "workflow_run", "guid-once", body))
		require.Equal(t, http.StatusOK, again.Code, again.Body.String())
		assert.JSONEq(t, `{"already":"guid-once"}`, again.Body.String())
	}

	jobs, err := s.daemon.GetQueue().ListEveryJob(10)
	require.NoError(t, err)
	assert.Len(t, jobs, 1, "the delivery was forwarded once")
	arrived := said.FilterMessage("A delivery this node already took arrived again; it is not handled twice")
	if assert.Equal(t, 1, arrived.FilterLevelExact(zap.WarnLevel).Len(), "said once for its sender") {
		assert.Contains(t, arrived.FilterLevelExact(zap.WarnLevel).All()[0].ContextMap()["from"], " at 192.0.2.1")
	}
	assert.Equal(t, 1, arrived.FilterLevelExact(zap.DebugLevel).Len(), "and at debug after")
	assert.Zero(t, said.FilterMessage("A delivery was not queued for the node it is forwarded to").Len())
}

// 「[Opus 5.5] A delivery whose handling did not answer 2xx is handled when it is sent again.」
func TestADeliveryThatWasNotHandledIsHandledWhenSentAgain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, _ := artifactServingServer(t, nil, nil)
	secret, err := s.authHandler.NewGitHubWebhook(rootAccount)
	require.NoError(t, err)

	broken := httptest.NewRecorder()
	s.HandleGitHubWebhook(broken, signedDelivery(t, secret, "workflow_run", "guid-retry", []byte(`{"workflow_run":`)))
	require.Equal(t, http.StatusBadRequest, broken.Code, broken.Body.String())

	again := httptest.NewRecorder()
	s.HandleGitHubWebhook(again, signedDelivery(t, secret, "workflow_run", "guid-retry", []byte(`{"workflow_run":`)))
	assert.Equal(t, http.StatusBadRequest, again.Code, "handled again, not answered as already taken: %s", again.Body.String())
}

// 「[Opus 5.5] A forward whose job stands already is the delivery queued for that node: said at debug, as」
// 「[Opus 5.5] what it is, and not as a delivery that was not queued.」
func TestAForwardQueuedAlreadyIsSaidAsQueuedAndIsNoError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, _ := artifactServingServer(t, nil, nil)
	core, said := observer.New(zap.DebugLevel)
	s.logger = zap.New(core).Sugar()
	require.NoError(t, s.nodeRecords().SetForward(rootAccount, GitHubForward{URL: "http://10.88.0.2:8770/github/webhook", Enabled: true}))

	job, err := forwardJob("http://10.88.0.2:8770/github/webhook", "push", "guid-held", "sha256=abc", []byte(`{}`))
	require.NoError(t, err)
	require.NoError(t, s.enqueueForward(job))
	again, err := forwardJob("http://10.88.0.2:8770/github/webhook", "push", "guid-held", "sha256=abc", []byte(`{}`))
	require.NoError(t, err)
	assert.ErrorIs(t, s.enqueueForward(again), errForwardQueued)

	s.gh().forward("push", "guid-held", "sha256=abc", []byte(`{}`))
	assert.Zero(t, said.FilterLevelExact(zap.ErrorLevel).Len())
	assert.Equal(t, 1, said.FilterMessage("A delivery was already queued for the node it is forwarded to").FilterLevelExact(zap.DebugLevel).Len())
}

// "yo, more PERFotunities ?"
//
// 「[Opus 5.5] A node still silent is sent one forward a pass; once it takes that one, the」
// 「[Opus 5.5] next pass sends it the rest.」
func TestASilentNodeIsSentOneForwardUntilItTakesOne(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer far.Close()
	queue := async.NewQueue(qntxtest.CreateTestDB(t))
	handler := &forwardHandler{client: far.Client(), logger: zap.NewNop().Sugar()}
	for _, guid := range []string{"a", "b", "c"} {
		job, err := forwardJob(far.URL, "push", guid, "sha256=abc", []byte(`{}`))
		require.NoError(t, err)
		require.NoError(t, queue.Enqueue(job))
		failure := handler.Execute(context.Background(), job)
		require.Error(t, failure)
		require.NoError(t, queue.FailJob(job.ID, failure))
	}
	queued := func() []*async.Job {
		jobs, err := queue.ListJobs(async.JobStatusQueued, 10)
		require.NoError(t, err)
		return jobs
	}

	swept, err := sweepForwards(queue, &handler.silent, zap.NewNop().Sugar())
	require.NoError(t, err)
	assert.Equal(t, 1, swept, "the node is silent: one forward goes")
	swept, err = sweepForwards(queue, &handler.silent, zap.NewNop().Sugar())
	require.NoError(t, err)
	assert.Zero(t, swept, "the one sent is queued still: none more")

	down.Store(false)
	probe := queued()
	require.Len(t, probe, 1)
	require.NoError(t, handler.Execute(context.Background(), probe[0]))
	require.NoError(t, queue.CompleteJob(probe[0].ID))

	swept, err = sweepForwards(queue, &handler.silent, zap.NewNop().Sugar())
	require.NoError(t, err)
	assert.Equal(t, 2, swept, "the node took one: the rest go")
}
