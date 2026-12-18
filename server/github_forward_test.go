package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

// 「[Opus 5.5] forwarderOn is a forwarder on a store of its own, posting through client.」
func forwarderOn(t *testing.T, client *http.Client, logger *zap.SugaredLogger) *forwarder {
	t.Helper()
	return &forwarder{db: qntxtest.CreateTestDB(t), client: client, logger: logger, nudged: make(chan struct{}, 1)}
}

func payloadTo(url, guid string) forwardPayload {
	return forwardPayload{URL: url, Event: "push", Delivery: guid, Signature: "sha256=abc", Body: []byte(`{}`)}
}

// 「[Opus 5.5] forwardRow is one forward's state, whether it holds its body, and its tries.」
func forwardRow(t *testing.T, db *sql.DB, guid, url string) (state string, body bool, tries int) {
	t.Helper()
	require.NoError(t, db.QueryRow(`SELECT state, body IS NOT NULL, tries FROM github_forwards WHERE delivery = ? AND target = ?`, guid, url).Scan(&state, &body, &tries))
	return state, body, tries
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

	f := forwarderOn(t, far.Client(), zap.NewNop().Sugar())
	require.NoError(t, f.send(context.Background(), forwardPayload{URL: far.URL, Event: "push", Delivery: "guid-1", Signature: "sha256=abc", Body: body}))

	assert.Equal(t, body, gotBody)
	assert.Equal(t, "push", got.Header.Get("X-GitHub-Event"))
	assert.Equal(t, "guid-1", got.Header.Get("X-GitHub-Delivery"))
	assert.Equal(t, "sha256=abc", got.Header.Get("X-Hub-Signature-256"))
}

// 「[Opus 5.5] A status the far node gave itself is an answer, and sending it again changes」
// 「[Opus 5.5] nothing: it is settled and its body let go. Only silence waits on.」
func TestOnlyAForwardNobodyAnsweredIsSentAgain(t *testing.T) {
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-GitHub-Delivery") == "silent" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer far.Close()
	f := forwarderOn(t, far.Client(), zap.NewNop().Sugar())
	at := time.Now()
	require.NoError(t, f.wait(payloadTo(far.URL, "answered"), at))
	require.NoError(t, f.wait(payloadTo(far.URL, "silent"), at.Add(time.Second)))

	f.pass(context.Background(), []string{far.URL})

	state, body, _ := forwardRow(t, f.db, "answered", far.URL)
	assert.Equal(t, forwardRefused, state)
	assert.False(t, body, "a settled forward lets its body go")
	state, body, tries := forwardRow(t, f.db, "silent", far.URL)
	assert.Equal(t, forwardWaiting, state)
	assert.True(t, body)
	assert.Equal(t, 1, tries)
}

// "but you need to realise L is my laptop, so its expected to go down sometimes"
//
// 「[Opus 5.5] A far node that is silent is asked with one forward a pass; once it」
// 「[Opus 5.5] answers, what it missed goes. A forward past forwardKeptFor is dropped, and a」
// 「[Opus 5.5] forward to a node not passed over is not touched.」
func TestASilentFarNodeIsAskedWithOneForwardAndGetsTheRestOnceItAnswers(t *testing.T) {
	var down atomic.Bool
	var asked atomic.Int32
	down.Store(true)
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if down.Load() {
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer far.Close()
	f := forwarderOn(t, far.Client(), zap.NewNop().Sugar())
	at := time.Now()
	for i := range 4 {
		require.NoError(t, f.wait(payloadTo(far.URL, fmt.Sprintf("missed-%d", i)), at.Add(time.Duration(i)*time.Second)))
	}
	require.NoError(t, f.wait(payloadTo(far.URL, "stale"), at.Add(-forwardKeptFor-time.Hour)))
	const elsewhere = "https://k.example/github/webhook"
	require.NoError(t, f.wait(payloadTo(elsewhere, "elsewhere"), at))

	f.pass(context.Background(), []string{far.URL})
	assert.EqualValues(t, 1, asked.Load(), "a node that does not answer is asked once and no more")
	state, _, _ := forwardRow(t, f.db, "stale", far.URL)
	assert.Equal(t, forwardDroppedState, state, "past forwardKeptFor it is dropped")

	f.pass(context.Background(), []string{far.URL})
	assert.EqualValues(t, 2, asked.Load(), "a silent node is asked with one forward a pass")

	down.Store(false)
	f.pass(context.Background(), []string{far.URL})
	assert.EqualValues(t, 3, asked.Load(), "the one it is asked with goes first")
	f.pass(context.Background(), []string{far.URL})
	assert.EqualValues(t, 6, asked.Load(), "once it answers, the rest go")
	for i := range 4 {
		state, body, _ := forwardRow(t, f.db, fmt.Sprintf("missed-%d", i), far.URL)
		assert.Equal(t, forwardDelivered, state)
		assert.False(t, body)
	}
	state, _, tries := forwardRow(t, f.db, "elsewhere", elsewhere)
	assert.Equal(t, forwardWaiting, state)
	assert.Zero(t, tries)
}

// 「[Opus 5.5] A 429 is the far node saying later: the forward was not taken, and waits on.」
func TestAForwardRefusedWith429IsSentAgain(t *testing.T) {
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer far.Close()
	f := forwarderOn(t, far.Client(), zap.NewNop().Sugar())
	assert.ErrorIs(t, f.send(context.Background(), payloadTo(far.URL, "later")), errNotTaken)
}

// 「[Opus 5.5] Forwards go to one far node no faster than forwardsPerSecond.」
func TestForwardsGoToAFarNodeAtTheirPace(t *testing.T) {
	var took atomic.Int32
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { took.Add(1) }))
	defer far.Close()
	f := forwarderOn(t, far.Client(), zap.NewNop().Sugar())
	began := time.Now()
	for i := range forwardsPerSecond + 1 {
		require.NoError(t, f.send(context.Background(), payloadTo(far.URL, fmt.Sprintf("paced-%d", i))))
	}
	assert.EqualValues(t, forwardsPerSecond+1, took.Load())
	assert.GreaterOrEqual(t, time.Since(began), time.Second-50*time.Millisecond, "%d forwards went faster than %d a second", forwardsPerSecond+1, forwardsPerSecond)
}

// "but we dont need ot keep them forever"
//
// 「[Opus 5.5] A settled forward's row goes after forwardRemembered; one that waits stays.」
func TestASettledForwardIsLetGoAfterItIsRemembered(t *testing.T) {
	f := forwarderOn(t, http.DefaultClient, zap.NewNop().Sugar())
	at := time.Now()
	require.NoError(t, f.wait(payloadTo("https://l.example/github/webhook", "settled"), at))
	require.NoError(t, f.settle(context.Background(), payloadTo("https://l.example/github/webhook", "settled"), forwardDelivered, ""))
	require.NoError(t, f.wait(payloadTo("https://l.example/github/webhook", "waits"), at))

	_, gone, err := f.tidy(context.Background(), at.Add(forwardRemembered-time.Minute))
	require.NoError(t, err)
	assert.Zero(t, gone, "remembered until forwardRemembered")
	_, gone, err = f.tidy(context.Background(), at.Add(forwardRemembered+time.Minute))
	require.NoError(t, err)
	assert.EqualValues(t, 1, gone)
	var left int
	require.NoError(t, f.db.QueryRow(`SELECT COUNT(*) FROM github_forwards`).Scan(&left))
	assert.Equal(t, 1, left)
}

// 「[Opus 5.5] A forward queued as a job before github_forwards is moved into it, made when」
// 「[Opus 5.5] its job was.」
func TestAForwardQueuedAsAJobMovesIntoTheTable(t *testing.T) {
	f := forwarderOn(t, http.DefaultClient, zap.NewNop().Sugar())
	payload, err := json.Marshal(payloadTo("https://l.example/github/webhook", "from-a-job"))
	require.NoError(t, err)
	made := time.Date(2026, 12, 13, 21, 39, 15, 0, time.UTC)
	require.NoError(t, legacyForwards{f}.Execute(context.Background(), &async.Job{HandlerName: forwardHandlerName, Payload: payload, CreatedAt: made}))

	var state, created string
	require.NoError(t, f.db.QueryRow(`SELECT state, created_at FROM github_forwards WHERE delivery = 'from-a-job'`).Scan(&state, &created))
	assert.Equal(t, forwardWaiting, state)
	assert.Equal(t, made.Format(keptTime), created)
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
	assert.Zero(t, forwardsWritten(t, s), "a delivery the node refused went on to another node")

	w = httptest.NewRecorder()
	s.HandleGitHubWebhook(w, signedDelivery(t, secret, "workflow_run", "guid-2", body))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, 1, forwardsWritten(t, s))
	state, held, _ := forwardRow(t, s.nodeDB, "guid-2", "http://10.88.0.2:8770/github/webhook")
	assert.Equal(t, forwardWaiting, state)
	assert.True(t, held, "a forward that waits holds its body")
}

func forwardsWritten(t *testing.T, s *QNTXServer) int {
	t.Helper()
	var n int
	require.NoError(t, s.nodeDB.QueryRow(`SELECT COUNT(*) FROM github_forwards`).Scan(&n))
	return n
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
	f := forwarderOn(t, far.Client(), zap.New(core).Sugar())
	deliver := func(guid string) error {
		return f.send(context.Background(), payloadTo(far.URL, guid))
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

	assert.Equal(t, 1, forwardsWritten(t, s), "the delivery was forwarded once")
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

// 「[Opus 5.5] A forward that waits already is the delivery queued for that node: said at debug, as」
// 「[Opus 5.5] what it is, and not as a delivery that was not queued.」
func TestAForwardQueuedAlreadyIsSaidAsQueuedAndIsNoError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, _ := artifactServingServer(t, nil, nil)
	core, said := observer.New(zap.DebugLevel)
	s.logger = zap.New(core).Sugar()
	require.NoError(t, s.nodeRecords().SetForward(rootAccount, GitHubForward{URL: "http://10.88.0.2:8770/github/webhook", Enabled: true}))

	require.NoError(t, s.waitForward(payloadTo("http://10.88.0.2:8770/github/webhook", "guid-held")))
	assert.ErrorIs(t, s.waitForward(payloadTo("http://10.88.0.2:8770/github/webhook", "guid-held")), errForwardQueued)

	s.gh().forward("push", "guid-held", "sha256=abc", []byte(`{}`))
	assert.Zero(t, said.FilterLevelExact(zap.ErrorLevel).Len())
	assert.Equal(t, 1, said.FilterMessage("A delivery was already queued for the node it is forwarded to").FilterLevelExact(zap.DebugLevel).Len())
}

// 「[Opus 5.5] Each read the forwarder makes is held by its partial index, so a store」
// 「[Opus 5.5] holding three days of settled forwards is not read through for one pass.」
func TestTheForwardersReadsAreHeldByTheirIndexes(t *testing.T) {
	f := forwarderOn(t, http.DefaultClient, zap.NewNop().Sugar())
	for query, index := range map[string]string{
		forwardsWaitingSQL: "idx_github_forwards_waiting",
		forwardsDropSQL:    "idx_github_forwards_waiting",
		forwardsLetGoSQL:   "idx_github_forwards_settled",
	} {
		args := make([]any, strings.Count(query, "?"))
		for i := range args {
			args[i] = "x"
		}
		rows, err := f.db.Query("EXPLAIN QUERY PLAN "+query, args...)
		require.NoError(t, err)
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
			plan = append(plan, detail)
		}
		require.NoError(t, rows.Close())
		assert.Contains(t, strings.Join(plan, "; "), index, "%s is read as %v", query, plan)
	}
}
