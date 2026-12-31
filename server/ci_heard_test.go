package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// 「[Opus 5.6] hearing is a ci.watch waiting on the commit c0ffee: each wait tells it the next of told, and each」
// 「[Opus 5.6] read answers the next of listed, the last one again once they are through.」
type hearing struct {
	told   [][]ciRun
	listed [][]ciRun
	fails  map[int]error // 「[Opus 5.6] by which read it is, from 1」
	reads  int
	waited int
}

func (s *hearing) watch(since time.Time) (*ciWatchHandler, awaited) {
	heard := &runsHeard{}
	l, _ := heard.listen(ofCommit("teranos/ground", "c0ffee"))
	h := &ciWatchHandler{
		heard:  heard,
		logger: zap.NewNop().Sugar(),
		sleep:  func(context.Context, time.Duration) error { return nil },
		wait: func(context.Context, <-chan struct{}, time.Duration) error {
			s.waited++
			if len(s.told) == 0 {
				return errors.New("nothing more is told")
			}
			for _, run := range s.told[0] {
				heard.tell("teranos/ground", run)
			}
			s.told = s.told[1:]
			return nil
		},
	}
	return h, awaited{
		what: "c0ffee", since: since, heard: l,
		read: func(context.Context) ([]ciRun, error) {
			s.reads++
			if err := s.fails[s.reads]; err != nil {
				return nil, err
			}
			if len(s.listed) == 0 {
				return nil, nil
			}
			listed := s.listed[0]
			if len(s.listed) > 1 {
				s.listed = s.listed[1:]
			}
			return listed, nil
		},
		going: func([]ciRun) {},
		quota: func(time.Time) {},
	}
}

func ran(id int64, name, status, conclusion string, at int) ciRun {
	return ciRun{ID: id, Name: name, Status: status, Conclusion: conclusion, HeadSha: "c0ffeec0ffee",
		UpdatedAt: time.Date(2026, 12, 30, 17, 0, at, 0, time.UTC)}
}

func conclusions(runs []ciRun) []string {
	said := []string{}
	for _, r := range runs {
		said = append(said, r.Name+" "+r.Conclusion)
	}
	return said
}

// "they should just like sit there and like receive the webhook"
//
// 「[Opus 5.6] However much is told while a run goes on, GitHub is read twice: as it begins, and when it is over.」
func TestCIWatchIsToldAndDoesNotAsk(t *testing.T) {
	s := &hearing{listed: [][]ciRun{{ran(1, "Go", "queued", "", 0)}}}
	for i := range 200 {
		s.told = append(s.told, []ciRun{ran(1, "Go", "in_progress", "", 1+i/10)})
	}
	s.told = append(s.told, []ciRun{ran(1, "Go", "completed", "failure", 40)})
	h, a := s.watch(time.Now())
	runs, err := h.concluded(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	if got := conclusions(runs); !slices.Equal(got, []string{"Go failure"}) {
		t.Fatalf("concluded %v", got)
	}
	if s.reads != 2 || s.waited != 201 {
		t.Fatalf("GitHub was read %d times over %d waits; wanted 2 over 201", s.reads, s.waited)
	}
}

// 「[Opus 5.6] A skipped workflow is over before the next is told of. What is known has concluded, and the push」
// 「[Opus 5.6] has not: the read made then says so.」
func TestCIWatchASkippedWorkflowIsNotThePushesVerdict(t *testing.T) {
	s := &hearing{
		listed: [][]ciRun{nil, {ran(1, "claude", "completed", "skipped", 2), ran(2, "Go", "in_progress", "", 2)}},
		told:   [][]ciRun{{ran(1, "claude", "completed", "skipped", 2)}, {ran(2, "Go", "completed", "failure", 9)}},
	}
	h, a := s.watch(time.Now())
	runs, err := h.concluded(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	if got := conclusions(runs); !slices.Equal(got, []string{"claude skipped", "Go failure"}) {
		t.Fatalf("concluded %v", got)
	}
}

// 「[Opus 5.6] GitHub's listing can lag what it told, and a run started again is no longer concluded.」
func TestCIWatchGoesByWhatWasSaidLastOfARun(t *testing.T) {
	var known knownRuns
	known.learn([]ciRun{ran(1, "Go", "completed", "failure", 5)})
	known.learn([]ciRun{ran(1, "Go", "in_progress", "", 5), ran(1, "Go", "queued", "", 1)})
	if !allConcluded(known.all()) {
		t.Fatalf("a listing behind the delivery took the conclusion back: %+v", known.all())
	}
	known.learn([]ciRun{ran(1, "Go", "queued", "", 6)})
	if allConcluded(known.all()) {
		t.Fatalf("a run started again still stands concluded: %+v", known.all())
	}
}

// 「[Opus 5.6] Told that it concluded, and GitHub not read to confirm it: what it was told stands.」
func TestCIWatchToldAVerdictKeepsItWhenGitHubIsNotRead(t *testing.T) {
	s := &hearing{
		listed: [][]ciRun{{ran(1, "Go", "in_progress", "", 1)}},
		told:   [][]ciRun{{ran(1, "Go", "completed", "success", 5)}},
		fails:  map[int]error{2: errors.New("github answered 502")},
	}
	h, a := s.watch(time.Now())
	runs, err := h.concluded(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	if got := conclusions(runs); !slices.Equal(got, []string{"Go success"}) {
		t.Fatalf("concluded %v", got)
	}
}

// 「[Opus 5.6] A delivery can be late: that no run began is said after GitHub is read once more, a minute on.」
func TestCIWatchReadsOnceMoreBeforeItSaysNoRunBegan(t *testing.T) {
	s := &hearing{listed: [][]ciRun{nil, {ran(1, "Go", "completed", "success", 5)}}}
	h, a := s.watch(time.Now().Add(-dispatchAppear + 50*time.Millisecond))
	h.wait = waitTold
	runs, err := h.concluded(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || s.reads != 2 {
		t.Fatalf("%d runs after %d reads; wanted the one that began, on the second", len(runs), s.reads)
	}

	none := &hearing{}
	h, a = none.watch(time.Now().Add(-dispatchAppear + 50*time.Millisecond))
	h.wait = waitTold
	if runs, err := h.concluded(context.Background(), a); err != nil || len(runs) != 0 || none.reads != 2 {
		t.Fatalf("no run began, and it said %v, %v after %d reads", runs, err, none.reads)
	}
}

// 「[Opus 5.6] A node nothing is told to says so at once, rather than wait two hours in silence.」
func TestCIWatchWithNoWebhookSaysSo(t *testing.T) {
	s := &hearing{listed: [][]ciRun{{ran(1, "Go", "in_progress", "", 1)}}}
	h, a := s.watch(time.Now())
	h.hears = func() bool { return false }
	if _, err := h.concluded(context.Background(), a); err == nil || s.waited != 0 {
		t.Fatalf("it waited %d times, and said %v", s.waited, err)
	}

	over := &hearing{listed: [][]ciRun{{ran(1, "Go", "completed", "success", 1)}}}
	h, a = over.watch(time.Now())
	h.hears = func() bool { return false }
	if runs, err := h.concluded(context.Background(), a); err != nil || len(runs) != 1 {
		t.Fatalf("a run that was over already needs nobody to tell of it: %v, %v", runs, err)
	}
}

// 「[Opus 5.6] A run is heard by the watch on its commit or its name, and by no other, until that watch ends.」
func TestARunIsHeardByWhoWaitsOnIt(t *testing.T) {
	var heard runsHeard
	commit, stop := heard.listen(ofCommit("teranos/ground", "c0ffee"))
	named, _ := heard.listen(ofName("teranos/ground", "q-deploy-1790:TARGET"))
	other, _ := heard.listen(ofCommit("teranos/QNTX", "c0ffee"))

	heard.tell("Teranos/ground", ran(1, "Go", "completed", "success", 1))
	heard.tell("teranos/ground", ciRun{ID: 2, Name: "deploy", DisplayTitle: "deploy q-deploy-1790:TARGET", HeadSha: "beef"})
	if got := commit.take(); len(got) != 1 || got[0].ID != 1 {
		t.Errorf("the commit's watch heard %+v", got)
	}
	if got := named.take(); len(got) != 1 || got[0].ID != 2 {
		t.Errorf("the dispatch's watch heard %+v", got)
	}
	if got := other.take(); len(got) != 0 {
		t.Errorf("another repository's watch heard %+v", got)
	}
	stop()
	heard.tell("teranos/ground", ran(1, "Go", "completed", "success", 2))
	if got := commit.take(); len(got) != 0 {
		t.Errorf("a watch that ended heard %+v", got)
	}
}

// 「[Opus 5.6] What GitHub signs, or a node forwards untouched, is what ci.watch is told: the run, how it stands and」
// 「[Opus 5.6] when that was. A delivery nobody signed tells it nothing.」
func TestTheWebhookTellsCIWatchOfARun(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, _ := artifactServingServer(t, nil, nil)
	secret, err := s.authHandler.NewGitHubWebhook(rootAccount)
	if err != nil {
		t.Fatal(err)
	}
	l, stop := s.runsHeard.listen(ofCommit("teranos/ground", "c0ffee"))
	defer stop()
	body := []byte(`{"action":"in_progress","workflow_run":{"id":9,"name":"Go","display_title":"a push","head_sha":"c0ffeec0ffee","status":"in_progress","conclusion":null,` +
		`"html_url":"https://github.com/teranos/ground/actions/runs/9","created_at":"2026-12-30T17:00:00Z","run_started_at":"2026-12-30T17:00:00Z","updated_at":"2026-12-30T17:00:05Z"},` +
		`"repository":{"full_name":"teranos/ground"}}`)

	s.HandleGitHubWebhook(httptest.NewRecorder(), signedDelivery(t, "not the secret", "workflow_run", "forged", body))
	if got := l.take(); len(got) != 0 {
		t.Fatalf("a forged delivery told of %+v", got)
	}
	w := httptest.NewRecorder()
	s.HandleGitHubWebhook(w, signedDelivery(t, secret, "workflow_run", "guid-heard", body))
	if w.Code != http.StatusOK {
		t.Fatalf("the delivery was answered %d: %s", w.Code, w.Body.String())
	}
	got := l.take()
	want := ciRun{ID: 9, Status: "in_progress", Name: "Go", DisplayTitle: "a push", HeadSha: "c0ffeec0ffee",
		URL:          "https://github.com/teranos/ground/actions/runs/9",
		RunStartedAt: time.Date(2026, 12, 30, 17, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 12, 30, 17, 0, 5, 0, time.UTC)}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("told of %+v; wanted %+v", got, want)
	}
}
