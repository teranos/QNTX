package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/ats/watcher"
	"github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/sacred"
	"github.com/teranos/QNTX/internal/secretref"
	"github.com/teranos/QNTX/internal/sqlclose"
	"github.com/teranos/QNTX/pulse/async"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/namespaces"
	"github.com/teranos/QNTX/server/statusline"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
	"golang.org/x/time/rate"
)

// ci.watch is the built-in the standing CI watcher reaches. ground's hook
// attests a push to a branch with CI; sky streams that row here; this waits on
// the run and leaves what it concluded on the row, for the token that attested
// it. The laptop cannot be reached from this node, and the row is what it
// already polls.

// ciWatchCeiling is how long a run is waited on before it is given up as news
// that never came. A run that long is its own failure.
const ciWatchCeiling = 2 * time.Hour

// TODO(forge): This file is a GitHub REST client beside GitHubService, with its own token, pacing and URLs. Every request below (runs of a branch, a commit's full sha, dispatched runs, runs of a sha) is a Forge method (Reader), so the CI watch is the same for any forge.
// GitHub is asked directly. "eliminate gh dependency": the box runs no gh,
// its service has no PATH to find one on, and the node already holds a token
// for github.com — the one that fetches private plugin repos.
const githubAPI = "https://api.github.com"

// TODO(forge): The host of the repository being watched, not a constant.
// githubHost is the forge the plugin access token is configured for, and the
// one CI runs are asked of.
const githubHost = "github.com"

// githubToken is the credential configured for github.com under
// [[plugin.access_token]], resolved the way a plugin fetch resolves it. None
// configured is no token: a public repository answers without one.
func githubToken(ctx context.Context) (string, error) {
	ref, err := config.PluginAccessToken(githubHost)
	if err != nil {
		return "", errors.Wrapf(err, "reading the access token configured for %s", githubHost)
	}
	if ref == "" {
		return "", nil
	}
	token, err := secretref.Resolve(ctx, ref)
	if err != nil {
		return "", errors.Wrapf(err, "resolving the access token configured for %s", githubHost)
	}
	return token, nil
}

// githubForPeers is one GET of GitHub's API with this node's own token, for
// the peers that ask through it (server/auth/github_for_peers.go).
func githubForPeers(ctx context.Context, url string) ([]byte, error) {
	token, err := githubToken(ctx)
	if err != nil {
		return nil, err
	}
	return githubGet(ctx, token, url)
}

// githubLocationForPeers is where GitHub points one GET of its API, asked with
// this node's own token, for the peers that ask through it.
func githubLocationForPeers(ctx context.Context, url string) (string, error) {
	token, err := githubToken(ctx)
	if err != nil {
		return "", err
	}
	return githubLocate(ctx, token, url)
}

// githubLocate is the Location GitHub's redirect for url names, at the shared
// pace: an archive's signed URL, which whoever is handed it fetches.
func githubLocate(ctx context.Context, token, url string) (string, error) {
	if err := githubPace.Wait(ctx); err != nil {
		return "", errors.Wrap(err, "waiting for a turn to ask github")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", errors.Wrapf(err, "building the request for %s", url)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.Wrapf(err, "asking %s", url)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusFound {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if readErr != nil {
			return "", errors.Wrapf(readErr, "github answered %d for %s, and what it said did not read", resp.StatusCode, url)
		}
		return "", errors.Newf("github answered %d for %s, not where it points: %s", resp.StatusCode, url, strings.TrimSpace(string(body)))
	}
	location := resp.Header.Get("Location")
	if location == "" {
		return "", errors.Newf("github answered %d for %s and named no Location", resp.StatusCode, url)
	}
	return location, nil
}

// "can k make use of the github integration setup on q ?"
// githubThroughThePrimary is a peer's ask of GitHub: through its primary,
// which holds the token, so the peer carries none.
func githubThroughThePrimary(through auth.GitHubGet) func(ctx context.Context, token, url string) ([]byte, error) {
	return func(ctx context.Context, _ string, url string) ([]byte, error) { return through(ctx, url) }
}

// locatesThroughThePrimary is where GitHub points, as a peer's primary asks it.
func locatesThroughThePrimary(locate auth.GitHubLocate) func(ctx context.Context, token, url string) (string, error) {
	return func(ctx context.Context, _ string, url string) (string, error) { return locate(ctx, url) }
}

// noGitHubToken is the credential of a node that asks through its primary: none.
func noGitHubToken(context.Context) (string, error) { return "", nil }

// rateLimited is GitHub refusing until a moment: the hour's quota is spent.
// The quota is the user's, shared with every tool of theirs, so the ask is
// not failed — it waits.
type rateLimited struct {
	reset time.Time
}

func (r rateLimited) Error() string {
	return "github's rate limit is spent until " + r.reset.UTC().Format(time.RFC3339)
}

// githubPace is how often this process asks GitHub, all pushes together. The
// quota is 5000 an hour for the user and the laptop spends it too; the first
// hour ci.watch ran on the node it spent all of it, ten pushes each asking
// every two seconds. Twenty a minute across every push leaves most of the
// hour to the person.
var githubPace = rate.NewLimiter(rate.Every(3*time.Second), 1)

// githubGet is one GET of the API, the body whole, at the shared pace. A
// status other than 200 is GitHub's own answer and is returned in its words;
// a spent quota is returned as the moment it comes back.
func githubGet(ctx context.Context, token, url string) ([]byte, error) {
	if err := githubPace.Wait(ctx); err != nil {
		return nil, errors.Wrap(err, "waiting for a turn to ask github")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.Wrapf(err, "building the request for %s", url)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, errors.Wrapf(err, "asking %s", url)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, errors.Wrapf(err, "reading github's answer for %s", url)
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		if reset, ok := rateLimitReset(resp.Header); ok {
			return nil, rateLimited{reset: reset}
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.Newf("github answered %d for %s: %s", resp.StatusCode, url, strings.TrimSpace(string(body)))
	}
	return body, nil
}

// rateLimitReset is when a spent quota comes back, from GitHub's headers: the
// primary limit's reset when remaining is zero, or a Retry-After for the
// secondary one. False is a refusal that is not about the quota.
func rateLimitReset(h http.Header) (time.Time, bool) {
	if h.Get("X-RateLimit-Remaining") == "0" {
		if unix, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			return time.Unix(unix, 0), true
		}
	}
	if secs, err := strconv.Atoi(h.Get("Retry-After")); err == nil && secs > 0 {
		return time.Now().Add(time.Duration(secs) * time.Second), true
	}
	return time.Time{}, false
}

// pickAdaptiveSleep is ground's, ported as-is: quiet before the median,
// looking in the likely window, urgent past the ninetieth.
func pickAdaptiveSleep(elapsed, p50, p90 int64) int64 {
	if p50 <= 0 {
		return 2
	}
	if elapsed < p50 {
		return 30
	}
	if p90 <= 0 || elapsed < p90 {
		return 5
	}
	return 2
}

// sleepUnder waits, or stops when the context does.
func sleepUnder(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type ciWatchHandler struct {
	// get is one GET of GitHub's API with the token given; token is the
	// credential for github.com, resolved once per push.
	get   func(ctx context.Context, token, url string) ([]byte, error)
	token func(ctx context.Context) (string, error)
	// locate is where GitHub points an artifact's archive: a signed URL.
	locate func(ctx context.Context, token, url string) (string, error)
	// store is the namespace a push row landed in, for the bench it carried.
	store func(namespace string) (ats.AttestationStore, error)
	sleep func(ctx context.Context, d time.Duration) error
	news  *statusline.NewsLog
	// Who the token that attested the push speaks for. The row is asked as a
	// person — their session or their own token — and the ground token that
	// streamed the push cannot read the row at all; the news is filed under
	// the person so it is found. Nil files it under the DID.
	mintedBy func(did string) (string, bool)
	logger   *zap.SugaredLogger
	// booted is when this process began. A push re-armed at boot whose runs
	// all concluded before it was answered by the process before this one.
	booted time.Time
}

// rearmSource is the Source of a job setupCIWatch re-arms at boot.
const rearmSource = "boot"

// concludedBefore is whether every run concluded before at.
func concludedBefore(runs []ciRun, at time.Time) bool {
	for _, r := range runs {
		if r.Status != "completed" || !r.UpdatedAt.Before(at) {
			return false
		}
	}
	return true
}

func (h *ciWatchHandler) Name() string { return watcher.CIWatchHandlerName }

// ciRun is what is read of a workflow run, in GitHub's own field names.
type ciRun struct {
	ID           int64     `json:"id"`
	Status       string    `json:"status"`
	Conclusion   string    `json:"conclusion"`
	Name         string    `json:"name"`
	URL          string    `json:"html_url"`
	RunStartedAt time.Time `json:"run_started_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// ciRuns is the shape GitHub lists runs in.
type ciRuns struct {
	WorkflowRuns []ciRun `json:"workflow_runs"`
}

func (h *ciWatchHandler) Execute(ctx context.Context, job *async.Job) error {
	var as types.As
	if err := json.Unmarshal(job.Payload, &as); err != nil {
		return errors.Wrap(err, "ci.watch payload is not an attestation")
	}

	repo := attrString(as.Attributes, "repo")
	if len(as.Actors) == 0 || as.Actors[0] == "" {
		return errors.Newf("ci.watch: attestation %s has no actor to address the result to", as.ID)
	}
	caller := as.Actors[0]
	addressee := h.addressee(caller)
	rearmed := job.Source == rearmSource

	// A rite's dispatch names its run and nothing else: no branch, no sha.
	if token := attrString(as.Attributes, "token"); token != "" {
		if repo == "" {
			return errors.Newf("ci.watch: attestation %s names a dispatched run and no repo", as.ID)
		}
		return h.watchDispatch(ctx, as, addressee, caller, repo, token, rearmed)
	}

	branch := attrString(as.Attributes, "branch")
	sha := attrString(as.Attributes, "sha")
	if repo == "" || branch == "" || sha == "" {
		return errors.Newf("ci.watch: attestation %s names no push: repo=%q branch=%q sha=%q", as.ID, repo, branch, sha)
	}
	shortSha := sha
	if len(shortSha) > 7 {
		shortSha = shortSha[:7]
	}
	watchingID := as.ID + ":" + shortSha + ":watching"

	pushedAt := as.Timestamp
	if pushedAt.IsZero() {
		pushedAt = time.Now()
	}

	// On the row from the first moment, so a wait and a push nobody watched
	// do not look the same from the laptop. Quiet: nothing is written down
	// for it and no session is woken by it.
	if !rearmed {
		h.watching(watchingID, addressee, "watching "+branch+" "+shortSha)
	}
	defer h.news.Drop(watchingID)

	token, err := h.token(ctx)
	if err != nil {
		return errors.Wrap(err, "ci.watch")
	}

	p50, p90 := h.percentiles(ctx, token, repo, branch)

	// ground's row carries the sha as git's push line printed it, short. The
	// runs endpoint filters on the whole sha and a short one matches nothing:
	// "watching main 162d82f 0 runs", on every push, until the ceiling.
	fullSha, err := h.fullSha(ctx, token, repo, sha)
	if err != nil {
		return err
	}

	deadline := time.Now().Add(ciWatchCeiling)
	for {
		runs, err := h.runsFor(ctx, token, repo, fullSha)
		var spent rateLimited
		if errors.As(err, &spent) {
			// The quota is the person's, and it comes back. A push is not
			// unreported because the hour's asks were used up.
			wait := time.Until(spent.reset) + time.Second
			if wait < time.Second {
				wait = time.Second
			}
			h.logger.Warnw("ci.watch waits for github's rate limit to reset",
				"repo", repo, "sha", sha, "reset", spent.reset.UTC().Format(time.RFC3339))
			h.watching(watchingID, addressee, "quota until "+spent.reset.UTC().Format("15:04")+" "+branch+" "+shortSha)
			if err := h.sleep(ctx, wait); err != nil {
				return errors.Wrapf(err, "ci.watch: stopped waiting on %s@%s", branch, sha)
			}
			continue
		}
		if err != nil {
			return err
		}
		if len(runs) > 0 && allConcluded(runs) {
			// "too much green ci success that dont really give us signal"
			// Every restart re-armed every push of the last hours and said
			// each verdict again.
			if rearmed && concludedBefore(runs, h.booted) {
				h.logger.Infow("ci.watch: a re-armed push concluded before this process began; said once already",
					"repo", repo, "branch", branch, "sha", shortSha, "for", addressee)
				return nil
			}
			h.leave(as, addressee, caller, repo, branch, sha, runs, pushedAt)
			return h.takeBenches(ctx, token, repo, fullSha, namespaces.NamespaceOf(ctx), runs)
		}
		// A push no workflow runs on lists no run, and waiting on it was two
		// hours and then a failure. Not there a minute on is not coming.
		if len(runs) == 0 && time.Since(pushedAt) >= dispatchAppear {
			h.leaveNoRun(as, addressee, repo, branch, shortSha)
			return nil
		}
		if time.Now().After(deadline) {
			return errors.Newf("ci.watch: %s@%s on %s did not conclude within %s", branch, sha, repo, ciWatchCeiling)
		}
		elapsed := int64(time.Since(pushedAt).Seconds())
		wait := time.Duration(pickAdaptiveSleep(elapsed, p50, p90)) * time.Second
		h.watching(watchingID, addressee, "watching "+branch+" "+shortSha+" "+strconv.Itoa(len(runs))+" runs")
		if err := h.sleep(ctx, wait); err != nil {
			return errors.Wrapf(err, "ci.watch: stopped waiting on %s@%s", branch, sha)
		}
	}
}

// addressee is who the news is for: the person the attesting token speaks
// for, or the DID itself when nothing says.
func (h *ciWatchHandler) addressee(caller string) string {
	if h.mintedBy != nil {
		if who, ok := h.mintedBy(caller); ok {
			return who
		}
	}
	return caller
}

// watching puts what this push is at on the row, quietly, held for as long
// as one poll interval can be plus the hold — refreshed on every turn of the
// loop, so a wait that ended without a verdict expires off the row on its own.
func (h *ciWatchHandler) watching(id, addressee, note string) {
	h.news.Leave(statusline.News{
		ID:      id,
		For:     addressee,
		Item:    statusline.StatusItem{Name: "ci", Note: note, Symbol: statusline.SymbolWell},
		UntilMs: time.Now().Add(ciWatchCeiling + statusline.NewsHold).UnixMilli(),
		Quiet:   true,
	})
}

// percentiles is how long this branch's runs have been taking: the median and
// ninetieth percentile of the last twenty completed, in seconds, as ground
// computed them. Unknown is 0 0, which pickAdaptiveSleep reads as no history.
func (h *ciWatchHandler) percentiles(ctx context.Context, token, repo, branch string) (int64, int64) {
	// TODO(forge): Forge: the pipeline runs of a branch.
	url := githubAPI + "/repos/" + repo + "/actions/runs?branch=" + branch + "&status=completed&per_page=20"
	out, err := h.get(ctx, token, url)
	if err != nil {
		h.logger.Warnw("ci.watch could not read the branch's run history; waiting without it",
			"repo", repo, "branch", branch, "error", err)
		return 0, 0
	}
	var listed ciRuns
	if err := json.Unmarshal(out, &listed); err != nil {
		return 0, 0
	}
	return percentilesOf(listed.WorkflowRuns)
}

// percentilesOf is ground's arithmetic over the durations: sorted, the
// element at half and the element at nine tenths.
func percentilesOf(runs []ciRun) (int64, int64) {
	durations := make([]int64, 0, len(runs))
	for _, r := range runs {
		if r.RunStartedAt.IsZero() || r.UpdatedAt.Before(r.RunStartedAt) {
			continue
		}
		durations = append(durations, int64(r.UpdatedAt.Sub(r.RunStartedAt).Seconds()))
	}
	if len(durations) == 0 {
		return 0, 0
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	n := len(durations)
	return durations[n*5/10], durations[n*9/10]
}

// fullSha is the whole sha of a commit named by a prefix, from the commits
// endpoint, which takes either. A whole sha is handed back as it is.
func (h *ciWatchHandler) fullSha(ctx context.Context, token, repo, sha string) (string, error) {
	if len(sha) >= 40 {
		return sha, nil
	}
	// TODO(forge): Forge: the full commit of an abbreviated sha.
	out, err := h.get(ctx, token, githubAPI+"/repos/"+repo+"/commits/"+sha)
	if err != nil {
		return "", errors.Wrapf(err, "ci.watch: resolving %s on %s to a whole sha", sha, repo)
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	if err := json.Unmarshal(out, &commit); err != nil || commit.SHA == "" {
		return "", errors.Newf("ci.watch: github answered for %s on %s with no sha: %q", sha, repo, statusline.FirstN(string(out), 200))
	}
	return commit.SHA, nil
}

// A push starts one run per workflow file. Thirty covers a dozen workflows.
const ciRunsPage = "30"

// dispatchAppear is how long a dispatched run may take to be listed before
// its absence is the answer. ground's number, kept.
const dispatchAppear = 60 * time.Second

// dispatchPoll is how long a listed run that is still going is left before it
// is asked after again. One number: no history is read to pick it.
const dispatchPoll = 5 * time.Second

// watchDispatch waits on a run a rite sent. A workflow_dispatch run lands on
// the default branch, not on any commit ground knows, so it is found among the
// dispatched by the name ground gave it. The walk on the laptop moved on the
// instant the dispatch was accepted; the row is the only record an outcome is
// owed, and this is where it is answered.
func (h *ciWatchHandler) watchDispatch(ctx context.Context, as types.As, addressee, caller, repo, token string, rearmed bool) error {
	sentAt := as.Timestamp
	if sentAt.IsZero() {
		sentAt = time.Now()
	}
	watchingID := as.ID + ":watching"
	if !rearmed {
		h.watching(watchingID, addressee, "watching "+token)
	}
	defer h.news.Drop(watchingID)

	ghToken, err := h.token(ctx)
	if err != nil {
		return errors.Wrap(err, "ci.watch")
	}

	deadline := time.Now().Add(ciWatchCeiling)
	for {
		runs, err := h.runsDispatched(ctx, ghToken, repo, token)
		var spent rateLimited
		if errors.As(err, &spent) {
			wait := time.Until(spent.reset) + time.Second
			if wait < time.Second {
				wait = time.Second
			}
			h.watching(watchingID, addressee, "quota until "+spent.reset.UTC().Format("15:04")+" "+token)
			if err := h.sleep(ctx, wait); err != nil {
				return errors.Wrapf(err, "ci.watch: stopped waiting on %s", token)
			}
			continue
		}
		if err != nil {
			return err
		}
		if len(runs) == 0 {
			// Not there yet is not not coming, for a minute.
			if time.Since(sentAt) < dispatchAppear {
				if err := h.sleep(ctx, 2*time.Second); err != nil {
					return errors.Wrapf(err, "ci.watch: stopped waiting on %s", token)
				}
				continue
			}
			h.leaveDispatch(as, addressee, caller, repo, token, nil)
			return nil
		}
		if allConcluded(runs) {
			if rearmed && concludedBefore(runs, h.booted) {
				h.logger.Infow("ci.watch: a re-armed dispatch concluded before this process began; said once already",
					"repo", repo, "token", token, "for", addressee)
				return nil
			}
			h.leaveDispatch(as, addressee, caller, repo, token, runs)
			return nil
		}
		if rearmed {
			h.watching(watchingID, addressee, "watching "+token)
		}
		if time.Now().After(deadline) {
			return errors.Newf("ci.watch: %s still running after %s", token, ciWatchCeiling)
		}
		if err := h.sleep(ctx, dispatchPoll); err != nil {
			return errors.Wrapf(err, "ci.watch: stopped waiting on %s", token)
		}
	}
}

// runsDispatched is every dispatched run whose name ends with the name ground
// gave it. The listing is the repo's recent dispatches; the match is ground's.
func (h *ciWatchHandler) runsDispatched(ctx context.Context, ghToken, repo, name string) ([]ciRun, error) {
	// TODO(forge): Forge: the pipeline runs a dispatch started.
	url := githubAPI + "/repos/" + repo + "/actions/runs?event=workflow_dispatch&per_page=40"
	out, err := h.get(ctx, ghToken, url)
	if err != nil {
		return nil, errors.Wrapf(err, "ci.watch: asking github for the dispatched runs of %s", repo)
	}
	var listed ciRuns
	if err := json.Unmarshal(out, &listed); err != nil {
		return nil, errors.Wrapf(err, "ci.watch: github answered for %s with something other than runs: %q", repo, statusline.FirstN(string(out), 200))
	}
	ours := make([]ciRun, 0, 1)
	for _, r := range listed.WorkflowRuns {
		if strings.HasSuffix(r.Name, name) {
			ours = append(ours, r)
		}
	}
	return ours, nil
}

// leaveDispatch puts the run's conclusion on the row, or the fact that no run
// ever carried the name, in ground's own words for it.
func (h *ciWatchHandler) leaveDispatch(as types.As, addressee, caller, repo, token string, runs []ciRun) {
	note := "no run carries the name ground gave it: " + token
	symbol := statusline.SymbolUnwell
	conclusion := "absent"
	url := ""
	if len(runs) > 0 {
		var failed []ciRun
		conclusion, failed = verdict(runs)
		if conclusion == "success" {
			symbol = statusline.SymbolWell
		}
		note = conclusion + " " + token
		url = runs[0].URL
		if len(failed) > 0 {
			url = failed[0].URL
		}
	}
	session := ""
	for _, c := range as.Contexts {
		if strings.HasPrefix(c, "session:") {
			session = strings.TrimPrefix(c, "session:")
		}
	}
	h.news.Leave(statusline.News{
		// One row per dispatch already: the id carries the run's name.
		ID:  as.ID,
		For: addressee,
		Item: statusline.StatusItem{
			Name:   "run",
			Note:   note,
			Symbol: symbol,
		},
		Detail: map[string]any{
			"repo":       repo,
			"token":      token,
			"conclusion": conclusion,
			"url":        url,
			"session":    session,
			"caller":     caller,
		},
		UntilMs: time.Now().Add(statusline.NewsHold).UnixMilli(),
	})
}

// leaveNoRun says on the row that the push started no run. Quiet: it is not a
// verdict, and no session is woken for it.
func (h *ciWatchHandler) leaveNoRun(as types.As, addressee, repo, branch, shortSha string) {
	h.news.Leave(statusline.News{
		ID:      as.ID + ":" + shortSha + ":no-run",
		For:     addressee,
		Item:    statusline.StatusItem{Name: "ci", Note: "no CI run for " + branch + " " + shortSha, Symbol: statusline.SymbolWell},
		UntilMs: time.Now().Add(statusline.NewsHold).UnixMilli(),
		Quiet:   true,
	})
	h.logger.Infow("ci.watch: the push started no run",
		"repo", repo, "branch", branch, "sha", shortSha, "for", addressee)
}

// runsFor is every run github has for this commit, none yet included.
func (h *ciWatchHandler) runsFor(ctx context.Context, token, repo, sha string) ([]ciRun, error) {
	// TODO(forge): Forge: the pipeline runs of a commit.
	url := githubAPI + "/repos/" + repo + "/actions/runs?head_sha=" + sha + "&per_page=" + ciRunsPage
	out, err := h.get(ctx, token, url)
	if err != nil {
		return nil, errors.Wrapf(err, "ci.watch: asking github for %s@%s", repo, sha)
	}
	var listed ciRuns
	if err := json.Unmarshal(out, &listed); err != nil {
		return nil, errors.Wrapf(err, "ci.watch: github answered for %s@%s with something other than runs: %q", repo, sha, statusline.FirstN(string(out), 200))
	}
	return listed.WorkflowRuns, nil
}

// The push is concluded when every workflow it started has. Reading one run
// read whichever finished first, so a red lint beside a green deploy was
// never seen and the row said green.
func allConcluded(runs []ciRun) bool {
	for _, r := range runs {
		if r.Status != "completed" {
			return false
		}
	}
	return true
}

// verdict is the worst conclusion among the runs and every run that did not
// succeed, by name. Naming only the first would keep the rest hidden.
func verdict(runs []ciRun) (conclusion string, failed []ciRun) {
	conclusion = "success"
	for _, r := range runs {
		if r.Conclusion == "success" || r.Conclusion == "skipped" {
			continue
		}
		failed = append(failed, r)
		if conclusion == "success" || r.Conclusion == "failure" {
			conclusion = r.Conclusion
		}
	}
	return conclusion, failed
}

// "im more intersted in fails"

// successHold is how long a green push stays on the row: long enough for the
// laptop's one-second poll to write it down, and no longer.
const successHold = 5 * time.Second

// holdFor is how long a push's conclusion stays on the row.
func holdFor(conclusion string) time.Duration {
	if conclusion == "success" {
		return successHold
	}
	return statusline.NewsHold
}

// leave puts the conclusion on the row for the caller.
func (h *ciWatchHandler) leave(as types.As, addressee, caller, repo, branch, sha string, runs []ciRun, pushedAt time.Time) {
	conclusion, failed := verdict(runs)
	symbol := statusline.SymbolUnwell
	if conclusion == "success" {
		symbol = statusline.SymbolWell
	}
	shortSha := sha
	if len(shortSha) > 7 {
		shortSha = shortSha[:7]
	}
	note := conclusion + " " + branch + " " + shortSha
	if len(failed) > 0 {
		note += " " + strconv.Itoa(len(failed)) + "/" + strconv.Itoa(len(runs))
	}
	workflows := make([]map[string]string, 0, len(runs))
	for _, r := range runs {
		workflows = append(workflows, map[string]string{"name": r.Name, "conclusion": r.Conclusion, "url": r.URL})
	}
	url := ""
	if len(failed) > 0 {
		url = failed[0].URL
	} else if len(runs) > 0 {
		url = runs[0].URL
	}
	now := time.Now()
	// The row's id is per session — ground writes one ci-status row per
	// session and replaces it on every push — so the id here carries the
	// commit as well, or the laptop would take a second push's result for the
	// first's and write nothing.
	h.news.Leave(statusline.News{
		ID:  as.ID + ":" + shortSha,
		For: addressee,
		Item: statusline.StatusItem{
			Name:   "ci",
			Note:   note,
			Symbol: symbol,
		},
		Detail: map[string]any{
			"repo":       repo,
			"branch":     branch,
			"sha":        sha,
			"conclusion": conclusion,
			"workflows":  workflows,
			"url":        url,
			"pushed_at":  pushedAt.UTC().Format(time.RFC3339),
			"took_s":     int64(now.Sub(pushedAt).Seconds()),
			"session":    statusline.SessionOf(as.Contexts),
		},
		UntilMs: now.Add(holdFor(conclusion)).UnixMilli(),
	})
	h.logger.Infow("ci.watch left news on the row",
		"repo", repo, "branch", branch, "sha", shortSha, "conclusion", conclusion,
		"workflows", len(runs), "failed", len(failed), "for", addressee, "attested_by", caller)
}

// "can we use a github runner, hosted public one, to do ci benchmarking of the
// CTFE, and make sure those results end up in QNTX"

// A hosted runner cannot reach the node the bench belongs on; the node reads
// the run instead, the way it reads the verdict.

// benchArtifact is the artifact ground's bench workflow uploads, holding one
// file: a row shaped as POST /api/attestations takes one.
const (
	benchArtifact = "bench-ctfe"
	benchFile     = "bench-ctfe.json"
	benchSource   = "ground-ci"
)

// ciArtifact is what is read of a run's artifact, in GitHub's own field names.
type ciArtifact struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	ArchiveURL string `json:"archive_download_url"`
}

// benchRow is the row a bench artifact holds.
type benchRow struct {
	Subjects   []string       `json:"subjects"`
	Predicates []string       `json:"predicates"`
	Contexts   []string       `json:"contexts"`
	Actors     []string       `json:"actors"`
	Attributes map[string]any `json:"attributes"`
}

// takeBenches writes the bench of every green run that uploaded one into the
// namespace the push row landed in. Most runs upload none.
func (h *ciWatchHandler) takeBenches(ctx context.Context, token, repo, sha, namespace string, runs []ciRun) error {
	for _, r := range runs {
		if r.Conclusion != "success" {
			continue
		}
		// TODO(forge): Forge: the artifacts of a pipeline run.
		url := githubAPI + "/repos/" + repo + "/actions/runs/" + strconv.FormatInt(r.ID, 10) + "/artifacts?per_page=100"
		out, err := h.get(ctx, token, url)
		if err != nil {
			return errors.Wrapf(err, "ci.watch: asking github for the artifacts of %s", r.URL)
		}
		var listed struct {
			Artifacts []ciArtifact `json:"artifacts"`
		}
		if err := json.Unmarshal(out, &listed); err != nil {
			return errors.Wrapf(err, "ci.watch: github answered for the artifacts of %s with something other than artifacts: %q", r.URL, statusline.FirstN(string(out), 200))
		}
		for _, a := range listed.Artifacts {
			if a.Name != benchArtifact {
				continue
			}
			if err := h.takeBench(ctx, token, sha, namespace, r, a); err != nil {
				return err
			}
		}
	}
	return nil
}

// takeBench writes one run's bench as the attestation it holds, dated when the
// run concluded, under an id of the commit and the artifact.
func (h *ciWatchHandler) takeBench(ctx context.Context, token, sha, namespace string, r ciRun, a ciArtifact) error {
	if namespace == "" {
		return errors.Newf("ci.watch: %s uploaded %s and the push reached ci.watch from no namespace to write it in", r.URL, a.Name)
	}
	store, err := h.store(namespace)
	if err != nil {
		return errors.Wrapf(err, "ci.watch: the bench of %s has no store in %s", r.URL, namespace)
	}
	// A push re-armed at boot, or streamed twice, reads the same artifact again.
	id := "ci.watch:" + a.Name + ":" + sha + ":" + strconv.FormatInt(a.ID, 10)
	if store.AttestationExists(id) {
		return nil
	}
	location, err := h.locate(ctx, token, a.ArchiveURL)
	if err != nil {
		return errors.Wrapf(err, "ci.watch: where github keeps artifact %s of %s", a.Name, r.URL)
	}
	zipped, err := fetchSigned(ctx, location)
	if err != nil {
		return errors.Wrapf(err, "ci.watch: artifact %s of %s", a.Name, r.URL)
	}
	row, err := benchOf(zipped)
	if err != nil {
		return errors.Wrapf(err, "ci.watch: artifact %s of %s", a.Name, r.URL)
	}
	if err := store.CreateAttestation(&types.As{
		ID:         id,
		Subjects:   row.Subjects,
		Predicates: row.Predicates,
		Contexts:   row.Contexts,
		Actors:     row.Actors,
		Attributes: row.Attributes,
		Source:     benchSource,
		Timestamp:  r.UpdatedAt,
	}); err != nil {
		return errors.Wrapf(err, "ci.watch: writing the bench of %s in %s", r.URL, namespace)
	}
	h.logger.Infow("ci.watch wrote a run's bench", "run", r.URL, "id", id, "namespace", namespace)
	return nil
}

// fetchSigned is what a signed URL GitHub pointed at holds. The URL carries
// its own authority, so no token goes with it.
func fetchSigned(ctx context.Context, location string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, errors.Wrap(err, "where github keeps the archive is no request")
	}
	resp, err := (&http.Client{Timeout: 2 * time.Minute}).Do(req)
	if err != nil {
		return nil, errors.Wrap(err, "the archive did not come")
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, errors.Wrapf(err, "the archive stopped after %d bytes", len(body))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.Newf("the archive answered %d: %s", resp.StatusCode, statusline.FirstN(string(body), 200))
	}
	return body, nil
}

// benchOf is the row the artifact's one file holds. A zip without it, or a
// file that is not a row naming all four, is not a bench.
func benchOf(zipped []byte) (benchRow, error) {
	read, err := zip.NewReader(bytes.NewReader(zipped), int64(len(zipped)))
	if err != nil {
		return benchRow{}, errors.Wrap(err, "the artifact is not a zip")
	}
	for _, file := range read.File {
		if file.Name != benchFile {
			continue
		}
		opened, err := file.Open()
		if err != nil {
			return benchRow{}, errors.Wrapf(err, "failed to open %s in the artifact", benchFile)
		}
		held, err := io.ReadAll(opened)
		if err != nil {
			err = errors.Wrapf(err, "failed to read %s out of the artifact after %d bytes", benchFile, len(held))
		}
		if err := sqlclose.With(err, opened.Close(), benchFile+" in the artifact"); err != nil {
			return benchRow{}, err
		}
		var row benchRow
		if err := json.Unmarshal(held, &row); err != nil {
			return benchRow{}, errors.Wrapf(err, "%s is not a row: %q", benchFile, statusline.FirstN(string(held), 200))
		}
		if len(row.Subjects) == 0 || len(row.Predicates) == 0 || len(row.Contexts) == 0 || len(row.Actors) == 0 {
			return benchRow{}, errors.Newf("%s names no subjects, predicates, contexts or actors: %q", benchFile, statusline.FirstN(string(held), 200))
		}
		return row, nil
	}
	return benchRow{}, errors.Newf("the artifact holds no %s", benchFile)
}

// ciWatchRearmWindow is how far back the store is read at boot. A restart
// loses the goroutine that was waiting on a run and the news log with it, and
// every push to QNTX itself restarts this node before its own CI concludes —
// so without the read-back no push to QNTX would ever be reported. Three
// hours is past the ceiling, so nothing a live process would still be
// waiting on is left behind.
const ciWatchRearmWindow = 3 * time.Hour

// ciStatusSince is every push attested since the moment given, oldest first.
// A store that will not answer is an error, not an empty namespace: the two
// read the same, and one of them is a push nobody will ever be told about.
func ciStatusSince(store namespaces.Reading, since time.Time) ([]*types.As, error) {
	if store == nil {
		return nil, errors.New("no store to read pushes from")
	}
	found, err := store.GetAttestations(ats.AttestationFilter{
		Predicates: []string{watcher.CIPushedPredicate},
		TimeStart:  types.BoundAt(since),
		TimeEnd:    types.Unbounded(),
		Limit:      100,
	})
	if err != nil {
		return nil, errors.Wrap(err, "reading the pushes to re-arm on")
	}
	// The window is checked here as well: not every backend honours
	// TimeStart, and a push is dated by push_time, ground's own stamp, before
	// the row's timestamp.
	recent := make([]*types.As, 0, len(found))
	for _, as := range found {
		at := as.Timestamp
		if v, ok := as.Attributes["push_time"].(float64); ok && v > 0 {
			at = time.Unix(int64(v), 0)
		}
		if at.Before(since) {
			continue
		}
		recent = append(recent, as)
	}
	return recent, nil
}

// rearmFailed puts a re-arm that could not read on the row, where a failing
// handler goes. A log line is not enough: the log is ROOT's, and the row is
// what the person whose push went unreported is looking at.
func (s *QNTXServer) rearmFailed(namespace string, err error) {
	s.logger.Errorw("ci.watch could not re-arm", "namespace", namespace, "error", err)
	s.noteHandlerFailure(statusline.HandlerFailure{
		Handler:     watcher.CIWatchHandlerName,
		ExecutionID: "rearm:" + namespace,
		Error:       "re-arm in " + namespace + ": " + err.Error(),
		Details:     errors.GetAllDetails(err),
	})
}

// setupCIWatch registers the built-in. No schedule: the standing watcher
// reaches it on arrival. The pushes of the last hours are waited on again,
// because whatever was waiting on them before this process is gone.
func (s *QNTXServer) setupCIWatch() {
	h := &ciWatchHandler{
		// A node with a primary was handed its primary's way to GitHub (sub_auth.go).
		get:      s.ciGitHubGet,
		token:    s.ciGitHubToken,
		locate:   s.ciGitHubLocate,
		store:    s.held.OfStandingRow,
		sleep:    sleepUnder,
		news:     s.news,
		mintedBy: s.authHandler.MintedBy,
		logger:   s.logger.Named("ci.watch"),
		booted:   time.Now(),
	}
	s.daemon.Registry().Register(h)
	s.logger.Debugw("Registered ci.watch built-in")

	// "make sure QNTX can boot under a minute"
	//
	// 「[Opus 5.5] Re-arming opens every namespace the node knows and reads each one. On q」
	// 「[Opus 5.5] that was five namespaces, 12:03:22 to 12:03:50, inside a boot the operational」
	// 「[Opus 5.5] watchdog ended at a minute. Nothing in boot waits on a re-arm, so it runs after.」
	s.wg.Go("ci.watch.rearm", func() { s.rearmCIWatch(h) })
}

// 「[Opus 5.5] rearmCIWatch re-arms ci.watch on the pushes of the last hours, in every」
// 「[Opus 5.5] namespace the node knows: the ground token attests in its own, and a push is」
// 「[Opus 5.5] wherever its token acts.」
//
// "that one namespace can take down all other namespaces and QNXT itself"
//
// 「[Opus 5.5] Each namespace is opened and read on its own goroutine, so one that does not」
// 「[Opus 5.5] open holds no other.」
func (s *QNTXServer) rearmCIWatch(h *ciWatchHandler) {
	if s.held == nil {
		return
	}
	since := time.Now().Add(-ciWatchRearmWindow)
	s.rearmIn(h, auth.NamespaceDefault(), since, func() (namespaces.Reading, error) { return s.held.Served(), nil })
	known := s.held.Known()
	if known == nil {
		s.logger.Infow("ci.watch re-arms on the served namespace only; this backend keeps one")
		return
	}
	listed, err := known.List()
	if err != nil {
		s.rearmFailed("*", errors.Wrap(err, "listing the namespaces"))
	}
	for _, ns := range listed {
		if ns.Name == auth.NamespaceDefault() || ns.Name == auth.NamespaceSystem {
			continue
		}
		// "That's not an error, I disabled them, the node still bitches"
		// 「[Opus 5.5] A namespace ROOT switched off is not asked: it holds no push being waited on.」
		if d := ns.Definition; d != nil && !d.Enabled {
			continue
		}
		s.wg.Go("ci.watch.rearm "+ns.Name, func() {
			s.rearmIn(h, ns.Name, since, func() (namespaces.Reading, error) { return s.held.Read(ns.Name) })
		})
	}
}

// 「[Opus 5.5] rearmIn re-arms ci.watch on the pushes one namespace holds since since.」
func (s *QNTXServer) rearmIn(h *ciWatchHandler, namespace string, since time.Time, open func() (namespaces.Reading, error)) {
	store, err := open()
	var off namespaces.Disabled
	if errors.As(err, &off) {
		return
	}
	if err != nil {
		s.rearmFailed(namespace, err)
		return
	}
	found, err := ciStatusSince(store, since)
	if err != nil {
		s.rearmFailed(namespace, err)
		return
	}
	for _, as := range found {
		payload, err := json.Marshal(as)
		if err != nil {
			s.logger.Warnw("ci.watch could not re-arm a push", "id", as.ID, "error", err)
			continue
		}
		ctx := namespaces.WithNamespace(s.ctx, namespace)
		sacred.Go("ci.watch rearm "+as.ID, func() {
			job := &async.Job{ID: "rearm:" + as.ID, HandlerName: watcher.CIWatchHandlerName, Payload: payload, Source: rearmSource,
				MadeBy: async.MadeByNoCaller, Pulse: async.NoPulse(), Started: async.At(time.Now()), Completed: async.NotYet()}
			if err := h.Execute(ctx, job); err != nil {
				s.noteHandlerFailure(statusline.HandlerFailure{Handler: watcher.CIWatchHandlerName, ExecutionID: job.ID,
					Error: err.Error(), Details: errors.GetAllDetails(err)})
			}
		})
	}
	if len(found) > 0 {
		s.logger.Infow("ci.watch re-armed on the pushes of the last hours", "namespace", namespace, "pushes", len(found))
	}
}
