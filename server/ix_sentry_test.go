package server

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

// "so what if that dsn is our own node, and it forwards?"

// 「[Opus 5.5] nodeAsDSN is a node answering ix/sentry, and the DSN a sender is given for it.」
func nodeAsDSN(t *testing.T, sender string) (*QNTXServer, string) {
	t.Helper()
	s := keptServer(t, time.Now)
	node := httptest.NewServer(http.HandlerFunc(s.HandleIxSentry))
	t.Cleanup(node.Close)
	return s, "http://" + sender + "@" + strings.TrimPrefix(node.URL, "http://") + "/ix/sentry/1"
}

// 「[Opus 5.5] The only error taken since the last write, of the one sender there is.」
func onlyErrorKept(t *testing.T, s *QNTXServer) *errorSeen {
	t.Helper()
	taken, missed := s.errorsSeen.take()
	require.Zero(t, missed)
	require.Len(t, taken, 1, "the node kept %d different errors", len(taken))
	for _, seen := range taken {
		return seen
	}
	return nil
}

// 「[Opus 5.5] Any Sentry SDK pointed at the node: what it captures is an Error of the DSN's key.」
func TestASentryClientPointedAtTheNodeIsKeptAsItsSender(t *testing.T) {
	s, dsn := nodeAsDSN(t, "laye")
	client, err := sentry.NewClient(sentry.ClientOptions{Dsn: dsn, Transport: sentry.NewHTTPSyncTransport()})
	require.NoError(t, err)
	sentry.NewHub(client, sentry.NewScope()).CaptureException(stderrors.New("etcd did not answer"))

	seen := onlyErrorKept(t, s)
	assert.Equal(t, "laye", seen.made.Source())
	assert.Contains(t, seen.made.Title(), "etcd did not answer")
	assert.Equal(t, errors.Err, seen.made.Severity())
	assert.Equal(t, 1, seen.count)
}

// 「[Opus 5.5] A sender named in capitals, as a plugin is (cleanAPI), is kept under its name in lower」
// 「[Opus 5.5] case: the one [sentry.projects] in am.toml can hold, since its reader lowers every key.」
func TestASenderInCapitalsIsKeptAsAmTomlCanNameIt(t *testing.T) {
	s, dsn := nodeAsDSN(t, "cleanAPI")
	client, err := sentry.NewClient(sentry.ClientOptions{Dsn: dsn, Transport: sentry.NewHTTPSyncTransport()})
	require.NoError(t, err)
	sentry.NewHub(client, sentry.NewScope()).CaptureException(stderrors.New("the store is down"))

	assert.Equal(t, "cleanapi", onlyErrorKept(t, s).made.Source())
}

// 「[Opus 5.5] sacred-error's Shown, with the node as its DSN: the Error a person was shown」
// 「[Opus 5.5] arrives with its title, its why and where on the surface.」
func TestWhatSacredErrorShowsArrivesAtTheNodeAsItWasShown(t *testing.T) {
	s, dsn := nodeAsDSN(t, "ag")
	require.NoError(t, errors.Report(errors.Reporting{DSN: dsn, PerDay: 10, Transport: sentry.NewHTTPSyncTransport()}))
	shown := errors.From("ag").Make(errors.What{
		Severity: errors.Err,
		Context:  errors.Context{Surface: "hooks"},
		Title:    "the hook did not register",
		Why:      "mycelia did not answer",
	})
	require.True(t, errors.Shown(shown, nil), "sacred-error did not send what was shown")

	seen := onlyErrorKept(t, s)
	assert.Equal(t, "ag", seen.made.Source())
	assert.Equal(t, "the hook did not register", seen.made.Title())
	assert.Equal(t, "mycelia did not answer", seen.made.Why())
	assert.Equal(t, "hooks", seen.made.Context().Surface)
}

// "right, so another issue is that the island actually took down observability for the rest"
// 「[Opus 5.5] One sender past its share is missed; another sender's error is still held.」
func TestOneSenderCannotTakeTheRestDown(t *testing.T) {
	ledger := newErrorLedger(time.Now)
	island := errors.From("island")
	for i := 0; i <= errorsHeldBySender; i++ {
		made := island.Make(errors.What{Severity: errors.Err, Context: errors.Context{Surface: "island"}, Title: "drawn wrong"})
		ledger.count(made, "IslandWidget.swift:"+strings.Repeat("9", i+1))
	}
	ledger.count(errors.From("laye").Make(errors.What{Severity: errors.Err, Context: errors.Context{Surface: "front"}, Title: "no peer"}), "front.rs:1")

	taken, missed := ledger.take()
	assert.Equal(t, 1, missed, "the island's one past its share is missed")
	assert.Len(t, taken, errorsHeldBySender+1, "the island's share and laye's one")
	var layeHeld bool
	for _, seen := range taken {
		layeHeld = layeHeld || seen.made.Source() == "laye"
	}
	assert.True(t, layeHeld, "laye's error was not held behind the island's")
}

// 「[Opus 5.5] A request that names no sender keeps nothing.」
func TestAnEnvelopeWithNoSenderIsRefused(t *testing.T) {
	s := keptServer(t, time.Now)
	r := httptest.NewRequest(http.MethodPost, ixSentryPrefix+"api/1/envelope/",
		strings.NewReader("{}\n{\"type\":\"event\"}\n{\"message\":\"x\"}\n"))
	w := httptest.NewRecorder()
	s.HandleIxSentry(w, r)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	taken, _ := s.errorsSeen.take()
	assert.Empty(t, taken)
}

// 「[Opus 5.5] An event that names no line of code is not said to come from the node's own.」
func TestAnEventWithNoLineIsNotSaidToComeFromTheNode(t *testing.T) {
	s := keptServer(t, time.Now)
	r := httptest.NewRequest(http.MethodPost, ixSentryPrefix+"api/1/envelope/",
		strings.NewReader("{}\n{\"type\":\"event\"}\n{\"message\":\"no peer answered\"}\n"))
	r.Header.Set("X-Sentry-Auth", "Sentry sentry_version=7, sentry_key=laye")
	w := httptest.NewRecorder()
	s.HandleIxSentry(w, r)
	require.Equal(t, http.StatusOK, w.Code)

	seen := onlyErrorKept(t, s)
	assert.Equal(t, "the sender named no line of code", seen.made.Location())
}

// 「[Opus 5.5] An Error sacred-error's TypeScript or Rust sends whole is kept as its maker made it.」
func TestAnErrorSentWholeIsKeptAsItWasMade(t *testing.T) {
	made := errors.From("ag").Make(errors.What{Severity: errors.Err, Context: errors.Context{Surface: "hooks"}, Title: "the hook did not register", Why: "mycelia did not answer"})
	whole, err := json.Marshal(made)
	require.NoError(t, err)
	for _, under := range []string{"contexts", "extra"} {
		s := keptServer(t, time.Now)
		r := httptest.NewRequest(http.MethodPost, ixSentryPrefix+"api/1/envelope/",
			strings.NewReader("{}\n{\"type\":\"event\"}\n{\"message\":\"the hook did not register\",\""+under+"\":{\"sacred_error\":"+string(whole)+"}}\n"))
		r.Header.Set("X-Sentry-Auth", "Sentry sentry_version=7, sentry_key=ag")
		w := httptest.NewRecorder()
		s.HandleIxSentry(w, r)
		require.Equal(t, http.StatusOK, w.Code, under)

		seen := onlyErrorKept(t, s)
		assert.Equal(t, made.ID(), seen.made.ID(), under)
		assert.Equal(t, "mycelia did not answer", seen.made.Why(), under)
	}
}

// "so everything goes to QNTX, we make nice errors to send to Sentry"
// 「[Claude] laye's Error goes on to Sentry under laye's environment and release, at laye's line: Sentry」
// 「[Claude] showed every Error Q handed on as Q's production, at sacred-error's report.go:344.」
func TestAnErrorHandedOnReachesSentryAsItsSender(t *testing.T) {
	transport := &sentry.MockTransport{}
	require.NoError(t, errors.Report(errors.Reporting{DSN: "https://key@sentry.invalid/1", Environment: "production", Release: "qntx@49d40876",
		Transport: transport, PerDay: 100}))
	t.Cleanup(func() { sentry.CurrentHub().BindClient(nil) })
	s := keptServer(t, time.Now)
	ctx := context.Background()

	made := errors.From("laye").Make(errors.What{Severity: errors.Err, Context: errors.Context{Surface: "n"}, Title: "laye answered 502 Bad Gateway",
		Why: "POST /n/K/api/attestations", Location: "crates/laye-front/src/lib.rs:2366:39"})
	whole, err := json.Marshal(made)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, ixSentryPrefix+"api/1/envelope/", strings.NewReader("{}\n{\"type\":\"event\"}\n"+
		`{"message":"laye answered 502 Bad Gateway","environment":"laye-front","release":"laye@06f035d","server_name":"q","contexts":{"sacred_error":`+string(whole)+"}}\n"))
	r.Header.Set("X-Sentry-Auth", "Sentry sentry_version=7, sentry_key=laye")
	w := httptest.NewRecorder()
	s.HandleIxSentry(w, r)
	require.Equal(t, http.StatusOK, w.Code)

	laye := errors.Sender{Environment: "laye-front", Release: "laye@06f035d", ServerName: "q"}
	taken, _ := s.errorsSeen.take()
	require.Len(t, taken, 1)
	for _, seen := range taken {
		assert.Equal(t, laye, seen.by)
	}
	require.NoError(t, writeErrors(ctx, s.nodeDB, taken))
	s.offerToSentry(ctx, taken, shownBy)

	events := transport.Events()
	require.Len(t, events, 1)
	assert.Equal(t, "laye-front", events[0].Environment, "the sender's, not the node's production")
	assert.Equal(t, "laye@06f035d", events[0].Release)
	assert.Equal(t, "q", events[0].ServerName)
	require.Len(t, events[0].Exception, 1)
	require.NotNil(t, events[0].Exception[0].Stacktrace)
	assert.Equal(t, "crates/laye-front/src/lib.rs", events[0].Exception[0].Stacktrace.Frames[0].Filename, "laye's line, not report.go")

	// 「[Claude] What is sent later from errors_kept, the refusal's ask and +10, is told the same.」
	var asked errors.Sender
	s.askSentry(ctx, func(_ errors.Error, by errors.Sender) bool { asked = by; return true })
	assert.Equal(t, laye, asked)
}
