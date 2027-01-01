package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

// "that's like where errors end up. No matter what like node you address."

// 「[Opus 5.6] sendsAnError posts one event to ix/sentry of the node at origin, as the sender laye.」
func sendsAnError(t *testing.T, origin, event string) int {
	t.Helper()
	resp, err := http.Post(origin+"/ix/sentry/api/1/envelope/?sentry_key=laye", "application/x-sentry-envelope",
		strings.NewReader("{}\n{\"type\":\"event\"}\n"+event+"\n"))
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return resp.StatusCode
}

func errorsReadAt(t *testing.T, s *QNTXServer) map[string]errorKept {
	t.Helper()
	listed := httptest.NewRecorder()
	s.HandleErrors(listed, httptest.NewRequest(http.MethodGet, errorsPath, nil))
	require.Equal(t, http.StatusOK, listed.Code, listed.Body.String())
	var read struct {
		Errors []errorKept `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(listed.Body.Bytes(), &read))
	byTitle := map[string]errorKept{}
	for _, row := range read.Errors {
		var made errors.Error
		require.NoError(t, json.Unmarshal(row.Error, &made))
		byTitle[made.Title()] = row
	}
	return byTitle
}

func errorsThatWait(t *testing.T, s *QNTXServer) (waits int) {
	t.Helper()
	require.NoError(t, s.nodeDB.QueryRow(`SELECT COUNT(*) FROM errors_kept WHERE count > passed_on`).Scan(&waits))
	return waits
}

// 「[Opus 5.6] errorsCluster is a node whose am.toml says where errors go, and a peer of it that says nothing.」
func errorsCluster(t *testing.T) (keeper, other *clusterNode) {
	t.Helper()
	keeper, peers := clusterOf(t, "Harbour")
	other = peers["Harbour"]
	keeper.sentryConfig = keptSentryConfig()
	keeper.errorsSeen, other.errorsSeen = newErrorLedger(time.Now), newErrorLedger(time.Now)
	other.nodeName = "harbour.example.com"
	keeper.sentryCall = func(context.Context, string, map[string]any) (json.RawMessage, error) {
		return nil, errors.New("Sentry is not asked in a test")
	}
	return keeper, other
}

// "No matter what like node you address."
// 「[Opus 5.6] An error sent to either node is one row at the one that keeps them, counted as often as it was」
// 「[Opus 5.6] seen at both, and a node's own errors stand there under that node's name.」
func TestAnErrorEndsUpAtTheNodeThatKeepsErrorsWhicheverNodeItWasSentTo(t *testing.T) {
	keeper, other := errorsCluster(t)
	const event = `{"event_id":"1","level":"error","message":"etcd did not answer","environment":"edge","server_name":"laye-1"}`
	for range 3 {
		require.Equal(t, http.StatusOK, sendsAnError(t, other.url, event))
	}
	require.Equal(t, http.StatusOK, sendsAnError(t, keeper.url, event))
	other.errorsSeen.count(madeHere("no session", errors.Code{}), "auth.reject:892")

	other.writeErrorsOnce(t.Context())
	other.passErrorsOn(t.Context())
	keeper.writeErrorsOnce(t.Context())
	kept := errorsReadAt(t, keeper.QNTXServer)
	require.Len(t, kept, 2)
	assert.Equal(t, 4, kept["etcd did not answer"].Count)
	assert.Equal(t, "laye-1", kept["etcd did not answer"].Server)
	assert.Equal(t, "qntx-go", kept["etcd did not answer"].Project)
	assert.Equal(t, 1, kept["no session"].Count)
	assert.Equal(t, "harbour.example.com", kept["no session"].Server)
	assert.Zero(t, errorsThatWait(t, other.QNTXServer))

	asked := len(keeper.asked)
	other.passErrorsOn(t.Context())
	assert.Len(t, keeper.asked, asked, "what was passed on was passed on again")

	require.Equal(t, http.StatusOK, sendsAnError(t, other.url, event))
	other.writeErrorsOnce(t.Context())
	other.passErrorsOn(t.Context())
	keeper.writeErrorsOnce(t.Context())
	assert.Equal(t, 5, errorsReadAt(t, keeper.QNTXServer)["etcd did not answer"].Count)
}

// "No matter what like node you address."
// "so it could be an id we later look up in QNTX Errors and sentry."
func TestEveryIDIsFoundAtTheNodeThatKeepsErrors(t *testing.T) {
	keeper, other := errorsCluster(t)
	var shown []string
	for range 3 {
		made := madeHere("no session", errors.Code{})
		shown = append(shown, made.ID())
		other.errorsSeen.count(made, "auth.reject:892")
	}
	other.writeErrorsOnce(t.Context())
	other.passErrorsOn(t.Context())
	late := madeHere("no session", errors.Code{})
	other.errorsSeen.count(late, "auth.reject:892")
	other.writeErrorsOnce(t.Context())
	other.passErrorsOn(t.Context())
	for _, id := range append(shown, late.ID()) {
		for _, at := range []*clusterNode{keeper, other} {
			status, row := found(t, at.QNTXServer, id)
			require.Equal(t, http.StatusOK, status)
			assert.Equal(t, 4, row.Count)
		}
	}
	status, _ := found(t, other.QNTXServer, "nobody-was-shown-this")
	assert.Equal(t, http.StatusMisdirectedRequest, status, "the node that keeps errors may know it")
}

// 「[Opus 5.6] passingTo is a node whose primary answers as answers says, and how often it was asked.」
func passingTo(t *testing.T, answers func(body string) int) *QNTXServer {
	t.Helper()
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		w.WriteHeader(answers(string(body)))
	}))
	t.Cleanup(primary.Close)
	s := keptServer(t, time.Now)
	s.sentryConfig.Projects = nil
	s.authHandler = rootKnowingServer(t).authHandler
	require.NoError(t, s.authHandler.SetPrimary(primary.URL))
	return s
}

// "We don't want to send to Sentry directly if Q is down."
// 「[Opus 5.6] While the node that keeps errors is away they wait here, with every time they were seen, and go」
// 「[Opus 5.6] when it is back.」
func TestAnErrorWaitsWhileTheNodeThatKeepsThemIsAway(t *testing.T) {
	status, took := http.StatusServiceUnavailable, ""
	s := passingTo(t, func(body string) int {
		if status == http.StatusOK {
			took += body
		}
		return status
	})
	for range 2 {
		s.errorsSeen.count(madeHere("no session", errors.Code{}), "auth.reject:892")
		s.writeErrorsOnce(t.Context())
		s.passErrorsOn(t.Context())
		assert.Equal(t, 1, errorsThatWait(t, s))
	}
	assert.True(t, s.errorsWait)

	// 「[Opus 5.6] The one that was on its way goes as it was, and the one seen since after it.」
	status = http.StatusOK
	s.passErrorsOn(t.Context())
	assert.False(t, s.errorsWait)
	s.passErrorsOn(t.Context())
	assert.Zero(t, errorsThatWait(t, s))
	assert.Equal(t, 2, strings.Count(took, `"passed_on":{"count":1,`), took)
}

// 「[Opus 5.6] Taken and not answered, an error goes again as the same event, also where it was seen since,」
// 「[Opus 5.6] and is counted once. What was seen since goes after.」
func TestAnErrorTakenAndNotAnsweredIsCountedOnce(t *testing.T) {
	keeper := keptServer(t, time.Now)
	answered := http.StatusServiceUnavailable
	s := passingTo(t, func(body string) int {
		w := httptest.NewRecorder()
		keeper.HandleIxSentry(w, httptest.NewRequest(http.MethodPost, "/ix/sentry/api/1/envelope/?sentry_key=qntx", strings.NewReader(body)))
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return answered
	})
	seen := func(times int) {
		for range times {
			s.errorsSeen.count(madeHere("no session", errors.Code{}), "auth.reject:892")
		}
		s.writeErrorsOnce(t.Context())
		s.passErrorsOn(t.Context())
	}
	seen(2)
	seen(3)
	assert.Equal(t, 2, errorsReadAt(t, keeper)["no session"].Count)
	answered = http.StatusOK
	seen(0)
	assert.Equal(t, 1, errorsThatWait(t, s), "three were seen since")
	seen(0)
	assert.Zero(t, errorsThatWait(t, s))
	assert.Equal(t, 5, errorsReadAt(t, keeper)["no session"].Count)
}

// 「[Opus 5.6] Two errors said by two lines are two rows where they are kept, as they are where they were seen;」
// 「[Opus 5.6] and a row is told by its latest, whichever arrives last.」
func TestARowIsTheSameAtBothNodes(t *testing.T) {
	keeper := keptServer(t, time.Now)
	s := passingTo(t, func(body string) int {
		w := httptest.NewRecorder()
		keeper.HandleIxSentry(w, httptest.NewRequest(http.MethodPost, "/ix/sentry/api/1/envelope/?sentry_key=qntx", strings.NewReader(body)))
		return w.Code
	})
	s.errorsSeen.count(madeHere("no session", errors.Code{}), "auth.reject:892")
	s.errorsSeen.count(madeHere("no session", errors.Code{}), "auth.reject:901")
	s.writeErrorsOnce(t.Context())
	s.passErrorsOn(t.Context())
	keys := func(of *QNTXServer) (keys string) {
		require.NoError(t, of.nodeDB.QueryRow(`SELECT group_concat(key) FROM (SELECT key FROM errors_kept ORDER BY key)`).Scan(&keys))
		return keys
	}
	assert.Equal(t, keys(s), keys(keeper))

	now := time.Now()
	later := func(title, server string, at time.Time) map[string]*errorSeen {
		return map[string]*errorSeen{"one": {made: madeHere(title, errors.Code{}), count: 1, first: at, last: at, by: errors.Sender{ServerName: server}}}
	}
	require.NoError(t, writeErrors(t.Context(), keeper.nodeDB, later("new", "n", now)))
	require.NoError(t, writeErrors(t.Context(), keeper.nodeDB, later("old", "o", now.Add(-time.Hour))))
	assert.Equal(t, "n", errorsReadAt(t, keeper)["new"].Server)
}

// 「[Opus 5.6] One error the keeper cannot read does not hold up the rest, and stays kept where it was seen.」
func TestAnErrorThatCannotBeReadHoldsUpNoOther(t *testing.T) {
	var taken []string
	s := passingTo(t, func(body string) int {
		if strings.Contains(body, "the bad one") {
			return http.StatusBadRequest
		}
		taken = append(taken, body)
		return http.StatusOK
	})
	for _, title := range []string{"a", "b", "the bad one", "c", "d"} {
		s.errorsSeen.count(madeHere(title, errors.Code{}), title)
	}
	s.writeErrorsOnce(t.Context())
	s.passErrorsOn(t.Context())
	assert.Zero(t, errorsThatWait(t, s))
	assert.Equal(t, 4, strings.Count(strings.Join(taken, ""), `{"type":"event"}`))
	var kept int
	require.NoError(t, s.nodeDB.QueryRow(`SELECT COUNT(*) FROM errors_kept`).Scan(&kept))
	assert.Equal(t, 5, kept)
}

// 「[Opus 5.6] On 2027-01-01 errors of 25 to 30 December stood as that day's. One that waited is of the day it」
// 「[Opus 5.6] was seen on, and none is of a day to come.」
func TestAnErrorPassedOnIsOfTheDayItWasSeen(t *testing.T) {
	now := time.Date(2027, 1, 1, 16, 40, 0, 0, time.UTC)
	s := keptServer(t, func() time.Time { return now })
	node := httptest.NewServer(http.HandlerFunc(s.HandleIxSentry))
	t.Cleanup(node.Close)
	event := func(title, last string) string {
		return fmt.Sprintf(`{"event_id":%q,"message":%q,"extra":{"passed_on":{"count":7,"first":%q,"last":%q}}}`, title, title, last, last)
	}
	require.Equal(t, http.StatusOK, sendsAnError(t, node.URL, event("waited", "2026-12-30T09:00:00Z")))
	require.Equal(t, http.StatusOK, sendsAnError(t, node.URL, event("to come", "2027-03-01T09:00:00Z")))
	s.writeErrorsOnce(t.Context())

	rows, err := s.nodeDB.Query(`SELECT day, count FROM errors_kept_days ORDER BY day`)
	require.NoError(t, err)
	defer rows.Close()
	days := map[string]int{}
	for rows.Next() {
		var day string
		var count int
		require.NoError(t, rows.Scan(&day, &count))
		days[day] = count
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[string]int{"2026-12-30": 7, "2027-01-01": 7}, days)
}

// 「[Opus 5.6] A node that would hand it on to its primary takes no error passed on to it: two such nodes」
// 「[Opus 5.6] would hand it around for ever.」
func TestANodeThatKeepsNoErrorsTakesNonePassedOn(t *testing.T) {
	_, other := errorsCluster(t)
	assert.Equal(t, http.StatusMisdirectedRequest, sendsAnError(t, other.url, `{"message":"x","extra":{"passed_on":{"count":1}}}`))
	taken, _ := other.errorsSeen.take()
	assert.Empty(t, taken)
}

// 「[Opus 5.6] What a node keeps of errors is changed there alone: a primary goes by nobody's word of who asks.」
func TestErrorsAreChangedOnlyWhereTheyAreKept(t *testing.T) {
	keeper, other := errorsCluster(t)
	for _, asked := range []struct {
		method, path string
		handle       http.HandlerFunc
	}{
		{http.MethodDelete, errorsPath, other.HandleErrors},
		{http.MethodPost, sentryRaisePath, other.HandleSentryRaise},
		{http.MethodPost, sentryProjectPath, other.HandleSentryProject},
	} {
		w := httptest.NewRecorder()
		asked.handle(w, httptest.NewRequest(asked.method, asked.path, strings.NewReader(`{"project":"island","paused":true}`)))
		assert.Equal(t, http.StatusMisdirectedRequest, w.Code, asked.path)
		assert.Contains(t, w.Body.String(), keeper.url)
	}
}

// 「[Opus 5.6] A peer is answered the two reads, and nothing else of this node.」
func TestAPeerReadsTheErrorsAndTheDay(t *testing.T) {
	keeper, other := errorsCluster(t)
	keeper.errorsSeen.count(madeHere("no session", errors.Code{}), "auth.reject:892")
	keeper.writeErrorsOnce(t.Context())
	for path, status := range map[string]int{errorsPath: http.StatusOK, sentryDayPath: http.StatusOK, "/api/usage": http.StatusNotFound} {
		w := httptest.NewRecorder()
		keeper.errorsForPeer(w, httptest.NewRequest(http.MethodPost, "/auth/errors", nil), path)
		assert.Equal(t, status, w.Code, path)
	}
	w := httptest.NewRecorder()
	other.errorsForPeer(w, httptest.NewRequest(http.MethodPost, "/auth/errors", nil), errorsPath)
	assert.Equal(t, http.StatusMisdirectedRequest, w.Code)
}

// 「[Opus 5.6] The node whose am.toml says where errors go says so on its card, and no other does. One whose」
// 「[Opus 5.6] DSN is another node's ix/sentry sends them there itself.」
func TestWhoKeepsErrorsSaysSo(t *testing.T) {
	keeper, other := errorsCluster(t)
	assert.Contains(t, keeper.keeps(), keepsErrors)
	assert.NotContains(t, other.keeps(), keepsErrors)
	assert.False(t, keeper.passesErrorsOn())
	assert.True(t, other.passesErrorsOn())
	other.sentryConfig.DSN = "https://f42d@api.example.com/ix/sentry/1"
	assert.False(t, other.passesErrorsOn())
}
