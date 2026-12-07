package server

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	answering "github.com/teranos/QNTX/internal/answered"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// "and what get's sent to sentry or anything else , is the user experience of an error,"
// "something that makes it easy for us to see and fix, because the experience being bad is immediatly clear and why"
// "so everything goes to QNTX, we make nice errors to send to Sentry"
// 「[Opus 5.5] Nothing goes to Sentry where it is answered. Every answer is counted in errors_kept,」
// 「[Opus 5.5] and what Sentry is offered from there is the Error the person was answered with; a」
// 「[Opus 5.5] refusal is an answer, a warn, and is not offered.」
func TestWhatAPersonWasAnsweredWithIsReportedAsTheySawIt(t *testing.T) {
	transport := &sentry.MockTransport{}
	if err := errors.Report(errors.Reporting{DSN: (&url.URL{Scheme: "https", User: url.User("key"), Host: "sentry.invalid", Path: "/1"}).String(), Transport: transport, PerDay: 100}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sentry.CurrentHub().BindClient(nil) })
	s := keptServer(t, time.Now)
	answering.KeepWith(s.errorsSeen.count)
	t.Cleanup(func() { answering.KeepWith(nil) })

	for _, status := range []int{http.StatusNotFound, http.StatusConflict} {
		writeErrorEnvelope(httptest.NewRecorder(), zap.NewNop().Sugar(), "pulse", errors.New("the store is gone"), status)
	}
	w := httptest.NewRecorder()
	writeErrorEnvelope(w, zap.NewNop().Sugar(), "pulse", errors.New("the store is gone"), http.StatusInternalServerError)
	if got := len(transport.Events()); got != 0 {
		t.Fatalf("answering sent %d reports to Sentry, want 0: the node decides from errors_kept", got)
	}

	taken, _ := s.errorsSeen.take()
	s.offerToSentry(context.Background(), taken, func(made errors.Error) bool { return errors.Shown(made, nil) })
	events := transport.Events()
	if len(events) != 1 {
		t.Fatalf("a failure a person was answered with raised %d reports, want 1", len(events))
	}
	if events[0].Message != "the store is gone" || events[0].Tags["surface"] != "pulse" {
		t.Errorf("the report reads %q at %q, not as the person saw it", events[0].Message, events[0].Tags["surface"])
	}
	if id := w.Header().Get("X-QNTX-Error-Id"); id == "" || events[0].Tags["error_id"] != id {
		t.Errorf("the report is %q, the person was shown %q", events[0].Tags["error_id"], id)
	}
}

// 「[Opus 5.5] Nothing in QNTX raises an issue by Sentry's own hand: sacred-error does.」
func TestNothingInQNTXCallsSentrysCapture(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "target", "vendor", "web":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, capture := range []string{"CaptureException(", "CaptureMessage(", "CaptureEvent("} {
			if strings.Contains(string(body), capture) {
				rel, _ := filepath.Rel(root, path)
				found = append(found, rel+": "+capture)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		t.Errorf("%s: an issue is sacred-error's to raise (errors.Shown)", f)
	}
}

// "sacred-error should be the main owner of what we see as an error, the way an end user would experience it."
// 「[Opus 5.5] What a person is answered with is an Error the layer that asked receives」
// 「[Opus 5.5] whole: its id is the one in the header, a refusal is a warn and a failure an」
// 「[Opus 5.5] error, and what QNTX-Web reads today is still there.」
func TestAnAnswerIsAnErrorReceivedWhole(t *testing.T) {
	asker := errors.From("web")
	for status, severity := range map[int]errors.Severity{http.StatusBadRequest: errors.Warn, http.StatusInternalServerError: errors.Err} {
		w := httptest.NewRecorder()
		writeErrorEnvelope(w, zap.NewNop().Sugar(), "pulse", errors.WithHint(errors.New("the schedule did not save"), "try again"), status)
		body := w.Body.String()
		received := asker.Receive("qntx", body)
		if received.Title() != "the schedule did not save" {
			t.Fatalf("%d: the answer was not received as an Error: %q, %q", status, received.Title(), received.Why())
		}
		if received.ID() != w.Header().Get("X-QNTX-Error-Id") || received.Severity() != severity || received.Context().Surface != "pulse" {
			t.Errorf("%d: received %q %q at %q, want the header's id, %q, at pulse", status, received.ID(), received.Severity(), received.Context().Surface, severity)
		}
		var legacy struct {
			Error     string   `json:"error"`
			Hints     []string `json:"hints"`
			Surface   string   `json:"surface"`
			Timestamp int64    `json:"timestamp"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &legacy); err != nil || legacy.Error != "the schedule did not save" || len(legacy.Hints) != 1 || legacy.Surface != "pulse" || legacy.Timestamp == 0 {
			t.Errorf("%d: what QNTX-Web reads is gone: %s", status, body)
		}
	}
}

// 「[Opus 5.5] A sigil's refusal is answered as the Error it is: its kind of no is its」
// 「[Opus 5.5] code, the param it names its path, what it says its title.」
func TestARefusalIsAnsweredAsTheErrorItIs(t *testing.T) {
	w := httptest.NewRecorder()
	writeRefusal(w, "pulse.schedule", &protocol.Refusal{Why: "missing", Param: "cron", Says: "a schedule needs its cron"}, http.StatusBadRequest)
	received := errors.From("web").Receive("qntx", w.Body.String())
	code, coded := received.Code()
	path, pathed := received.Path()
	if received.Title() != "a schedule needs its cron" || !coded || code != (errors.Code{Domain: "qntx", Reason: "missing"}) || !pathed || path != "/cron" || received.Context().Surface != "pulse.schedule" {
		t.Errorf("the refusal was answered as %s", w.Body.String())
	}
}

// 「[Opus 5.5] On the socket the same Error goes out, with the type the router finds it by.」
func TestTheSocketSendsTheSameError(t *testing.T) {
	envelope := newErrorEnvelope("canvas", errors.New("the glyph did not move"))
	body, err := json.Marshal(socketError{envelope})
	if err != nil {
		t.Fatal(err)
	}
	var typed struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(body, &typed); err != nil || typed.Type != "error" {
		t.Errorf("the socket's type is gone: %s", body)
	}
	if received := errors.From("web").Receive("qntx", string(body)); received.ID() != envelope.ID {
		t.Errorf("the socket sent %s, not the Error %s", body, envelope.ID)
	}
}

// "The error should never claim more than it can know"
// 「[Sonnet 5.5] The reason a refusal was said with is the Error's why on the wire, apart from its title.」
func TestAReasonGivenWithARefusalIsTheErrorsWhy(t *testing.T) {
	w := httptest.NewRecorder()
	writeErrorBecause(w, http.StatusNotFound, "no comet of abcd is kept", "its last build failed: nix exited 1")
	received := errors.From("web").Receive("qntx", w.Body.String())
	if received.Title() != "no comet of abcd is kept" || received.Why() != "its last build failed: nix exited 1" {
		t.Errorf("the refusal was answered as %s", w.Body.String())
	}

	bare := httptest.NewRecorder()
	writeError(bare, http.StatusNotFound, "no comet of abcd is kept")
	if said := errors.From("web").Receive("qntx", bare.Body.String()); said.Why() != "" {
		t.Errorf("a refusal that knew no reason wrote one: %s", bare.Body.String())
	}
}
