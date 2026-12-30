package server

import (
	"context"
	"strings"
	"sync"
	"time"

	errors "github.com/teranos/sacred-error"
)

// "Why would you have a node that gets like webhooks pushed to? And then have like other nodes continuously pull and ask for it?"
// "they should just like sit there and like receive the webhook"
//
// 「[Opus 5.6] GitHub says in a workflow_run delivery that a run was requested, began and completed. The node」
// 「[Opus 5.6] the App's webhook points at takes it, and forwards it to the others (github_forward.go), so each」
// 「[Opus 5.6] node hears of a run itself. ci.watch waits to be told, and asks GitHub only for what it could not」
// 「[Opus 5.6] have heard: what was so before it listened, and whether what it heard is all there is.」

// 「[Opus 5.6] runsHeard hands each run a delivery tells of to every ci.watch listening for it.」
type runsHeard struct {
	mu        sync.Mutex
	listening map[*runListener]struct{}
}

// 「[Opus 5.6] runListener keeps the runs one ci.watch was told of until it takes them. None is dropped, and」
// 「[Opus 5.6] a delivery never waits on it.」
type runListener struct {
	is   func(repo string, run ciRun) bool
	told chan struct{}

	mu   sync.Mutex
	runs []ciRun
}

// 「[Opus 5.6] listen hears every run that is, from now until stop.」
func (r *runsHeard) listen(is func(repo string, run ciRun) bool) (l *runListener, stop func()) {
	l = &runListener{is: is, told: make(chan struct{}, 1)}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listening == nil {
		r.listening = map[*runListener]struct{}{}
	}
	r.listening[l] = struct{}{}
	return l, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.listening, l)
	}
}

// 「[Opus 5.6] tell hands run, of repo, to whoever listens for it.」
func (r *runsHeard) tell(repo string, run ciRun) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for l := range r.listening {
		if l.is(repo, run) {
			l.hear(run)
		}
	}
}

func (l *runListener) hear(run ciRun) {
	l.mu.Lock()
	l.runs = append(l.runs, run)
	l.mu.Unlock()
	select {
	case l.told <- struct{}{}:
	default:
	}
}

// 「[Opus 5.6] take is what was heard since the last take.」
func (l *runListener) take() []ciRun {
	l.mu.Lock()
	defer l.mu.Unlock()
	taken := l.runs
	l.runs = nil
	return taken
}

// 「[Opus 5.6] runHeard hands a workflow_run delivery to the ci.watch waiting on it.」
func (s *QNTXServer) runHeard(run gitHubWorkflowRun) {
	s.runsHeard.tell(run.Repository.FullName, ciRun{
		ID:           run.WorkflowRun.ID,
		Status:       run.WorkflowRun.Status,
		Conclusion:   run.WorkflowRun.Conclusion,
		Name:         run.WorkflowRun.Name,
		DisplayTitle: run.WorkflowRun.DisplayTitle,
		HeadSha:      run.WorkflowRun.HeadSha,
		URL:          run.WorkflowRun.HTMLURL,
		RunStartedAt: run.WorkflowRun.RunStartedAt,
		UpdatedAt:    run.WorkflowRun.UpdatedAt,
	})
}

// 「[Opus 5.6] knownRuns is each run by its id, as it was last said to be: a listing and a delivery can」
// 「[Opus 5.6] arrive in either order.」
type knownRuns struct {
	order []int64
	byID  map[int64]ciRun
}

func (k *knownRuns) learn(runs []ciRun) {
	if k.byID == nil {
		k.byID = map[int64]ciRun{}
	}
	for _, said := range runs {
		held, known := k.byID[said.ID]
		if !known {
			k.order = append(k.order, said.ID)
		}
		// 「[Opus 5.6] GitHub's times are whole seconds: of two in the same one, completed is the later.」
		if !known || said.UpdatedAt.After(held.UpdatedAt) || (said.UpdatedAt.Equal(held.UpdatedAt) && held.Status != "completed") {
			k.byID[said.ID] = said
		}
	}
}

func (k *knownRuns) all() []ciRun {
	runs := make([]ciRun, 0, len(k.order))
	for _, id := range k.order {
		runs = append(runs, k.byID[id])
	}
	return runs
}

// 「[Opus 5.6] awaited is one wait for runs to conclude.」
type awaited struct {
	what  string       // 「[Opus 5.6] what is waited on, as an error says it」
	since time.Time    // 「[Opus 5.6] when it was pushed or sent」
	heard *runListener // 「[Opus 5.6] listening since before read is first asked」
	read  func(ctx context.Context) ([]ciRun, error)
	going func(runs []ciRun)    // 「[Opus 5.6] said on the row before each wait」
	quota func(until time.Time) // 「[Opus 5.6] said on the row while GitHub's quota is spent」
}

// 「[Opus 5.6] concluded is every run waited on, once all of them have concluded; none when none began within」
// 「[Opus 5.6] dispatchAppear.」
//
// 「[Opus 5.6] GitHub is read as it begins, once more when all that is known has concluded, since a workflow」
// 「[Opus 5.6] that is skipped is over before the next is told of, and once more before absence or the ceiling」
// 「[Opus 5.6] is said. Between those it is told.」
func (h *ciWatchHandler) concluded(ctx context.Context, a awaited) ([]ciRun, error) {
	appearBy, deadline := a.since.Add(dispatchAppear), time.Now().Add(ciWatchCeiling)
	var known knownRuns
	readAt := time.Now()
	runs, err := h.readPastQuota(ctx, a)
	if err != nil {
		return nil, err
	}
	known.learn(runs)
	// 「[Opus 5.6] whole is whether what is known includes a read made since anything was last heard.」
	whole := true
	for {
		if told := a.heard.take(); len(told) > 0 {
			known.learn(told)
			whole = false
		}
		runs := known.all()
		now := time.Now()
		over := len(runs) > 0 && allConcluded(runs)
		late := (len(runs) == 0 && !now.Before(appearBy)) || !now.Before(deadline)
		if (over && !whole) || (!over && late && readAt.Before(lastLook(len(runs) == 0, appearBy, deadline))) {
			readAt, whole = now, true
			said, err := h.readPastQuota(ctx, a)
			switch {
			case err == nil:
				known.learn(said)
				continue
			case !over || ctx.Err() != nil:
				return nil, err
			}
			// 「[Opus 5.6] It was told they concluded: that stands without the read.」
			h.logger.Warnw("ci.watch goes by what it was told; GitHub was not read to confirm it", "waiting_on", a.what, "error", err)
		}
		switch {
		case over:
			return runs, nil
		case len(runs) == 0 && late:
			return nil, nil
		case late:
			return nil, errors.Newf("ci.watch: %s did not conclude within %s", a.what, ciWatchCeiling)
		case h.hears != nil && !h.hears():
			return nil, errors.Newf("ci.watch: %s has not concluded, and this node takes no GitHub webhook to be told when it does: have the node that takes the App's forward it here", a.what)
		}
		a.going(runs)
		until := deadline
		if len(runs) == 0 && appearBy.Before(until) {
			until = appearBy
		}
		if err := h.wait(ctx, a.heard.told, until.Sub(now)); err != nil {
			return nil, errors.Wrapf(err, "ci.watch: stopped waiting on %s", a.what)
		}
	}
}

// 「[Opus 5.6] lastLook is the moment GitHub is read at once more before absence, or the ceiling, is said.」
func lastLook(none bool, appearBy, deadline time.Time) time.Time {
	if none && appearBy.Before(deadline) {
		return appearBy
	}
	return deadline
}

// 「[Opus 5.6] readPastQuota is one read of GitHub, made again once a spent quota comes back.」
func (h *ciWatchHandler) readPastQuota(ctx context.Context, a awaited) ([]ciRun, error) {
	for {
		runs, err := a.read(ctx)
		var spent rateLimited
		if !errors.As(err, &spent) {
			return runs, err
		}
		// The quota is the person's, and it comes back. A push is not
		// unreported because the hour's asks were used up.
		h.logger.Warnw("ci.watch waits for github's rate limit to reset",
			"waiting_on", a.what, "reset", spent.reset.UTC().Format(time.RFC3339))
		a.quota(spent.reset)
		if err := h.sleep(ctx, max(time.Until(spent.reset)+time.Second, time.Second)); err != nil {
			return nil, errors.Wrapf(err, "ci.watch: stopped waiting on %s", a.what)
		}
	}
}

// 「[Opus 5.6] waitTold waits until told, or as long as d, or until the context stops.」
func waitTold(ctx context.Context, told <-chan struct{}, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-told:
	case <-t.C:
	}
	return nil
}

// 「[Opus 5.6] ofCommit is a run of repo on the commit sha names, whole or as git's push line printed it.」
func ofCommit(repo, sha string) func(string, ciRun) bool {
	return func(of string, run ciRun) bool {
		return strings.EqualFold(of, repo) && sha != "" && strings.HasPrefix(run.HeadSha, sha)
	}
}

// 「[Opus 5.6] ofName is a run of repo carrying the name ground gave it.」
func ofName(repo, name string) func(string, ciRun) bool {
	return func(of string, run ciRun) bool { return strings.EqualFold(of, repo) && run.carries(name) }
}

// 「[Opus 5.6] carries is whether the run's name, or the title GitHub shows it by, ends with the name ground」
// 「[Opus 5.6] gave it.」
func (r ciRun) carries(name string) bool {
	return strings.HasSuffix(r.Name, name) || strings.HasSuffix(r.DisplayTitle, name)
}
