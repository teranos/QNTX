package server

// Approvals (ADR-052): what waits on the human, and the human's answer.
//
// "approvals are attestations obviously": the ask, each check on its head,
// every press and the merge are lines in system about the pull request, and
// the element is a reading of them. "Approvals is human only" "And only
// through it's element": the answer is a route, no sigil and no tool, and it
// refuses a token however ROOT the token is. "approvals is ROOT only for now".
//
// "Click 1 means merge after CI passes, press again to force merge. If we
// still wait for CI, the NO will cancel the yes. Press NO again and it's
// definitely NO."

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/ats/watcher"
	"github.com/teranos/QNTX/internal/forge"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

const (
	approvalsPath       = "/api/approvals"
	approvalsAnswerPath = approvalsPath + "/answer"
)

// The two options a merge approval has, and what each press of them says.
// The element shows the same words; the node takes no others.
const (
	// "Approvals should be simple YES / NO"
	optionMerge     = "YES"
	optionDontMerge = "NO"

	saysMergeWhenReady = "merge when main CI passes"
	saysForceMerge     = "force merge"
	saysCancel         = "cancel the merge"
	saysDefinitelyNo   = "definitely no"
)

// approvalSays is what each option may say, in the order its presses say it.
var approvalSays = map[string][]string{
	optionMerge:     {saysMergeWhenReady, saysForceMerge},
	optionDontMerge: {saysCancel, saysDefinitelyNo},
}

// What a press did (protocol.ApprovalAnswered.did).
const (
	didMerged  = "merged"
	didWaiting = "waiting"
	didNothing = "nothing"
)

// The segment a check is drawn as (protocol.ApprovalCheck.state).
const (
	// TODO(forge): These are forge.CheckState. Use it.
	checkWaiting = "waiting"
	checkRunning = "running"
	checkDone    = "done"
	checkFailed  = "failed"
)

// approvalCheck is one check on the head, as the newest line about it says.
type approvalCheck struct {
	name, state, link string
}

// approvalState is one pull request as its lines read: the newest ask, the
// checks on that head, what stands, and whether it is over.
type approvalState struct {
	subject, repo, base, sha, title, link string
	pull                                  int64
	askedAt                               time.Time
	// movedAt is when it last changed for whoever decides it: asked at this
	// head, or a check on it changed.
	movedAt time.Time
	checks  []approvalCheck
	// What stands, and who said it: the newest press about the head.
	option, said, answeredBy string
	// over is merged or closed: nothing more is asked of anybody.
	over bool
}

// presented is whether every check on the head is done: until then it cannot
// be decided, and one failed it is not ready for approval at all.
func (a *approvalState) presented() bool {
	for _, c := range a.checks {
		if c.state != checkDone {
			return false
		}
	}
	return true
}

// waits is whether what stands waits on main's CI.
func (a *approvalState) waits() bool {
	return a.said == saysMergeWhenReady
}

// TODO(forge): An approval names its forge. Its subject is owner/repo#n, written from the App's webhook, so naming it anew is a record migration like forge_names.go, with approvals open at cutover to decide.
// forgeRepo is the repository the approval is about. Approvals come from the
// GitHub App's webhook, which names a repository owner/repo, so it is on GitHub.
func (a *approvalState) forgeRepo() (forge.Repo, error) {
	repo, err := forge.ParseRepo(forge.GitHub + "/" + a.repo)
	if err != nil {
		return forge.Repo{}, errors.Wrapf(err, "%s names its repository %q, which is not owner/repo", a.subject, a.repo)
	}
	return repo, nil
}

// headOf is the first of a line's words. A line with none names nothing, and
// says so.
func headOf(words []string) (string, bool) {
	for _, word := range words {
		return word, true
	}
	return "", false
}

// approvalLinesOf is the approval lines of these kinds, about these subjects
// (every subject when none are named), in these repositories (every one when
// none are named), oldest first. A line's context is its repository.
func (s *QNTXServer) approvalLinesOf(predicates, subjects, repos []string) ([]*types.As, error) {
	// Read where the node's own records are written: system, or default on a
	// backend with none.
	where := auth.NamespaceDefault()
	if s.held.KeepsSystem() {
		where = auth.NamespaceSystem
	}
	reading, err := s.held.Read(where)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read the approval lines in %s", where)
	}
	// One read per line kind: a filter naming several predicates reads as all
	// of them at once, which no line is.
	var lines []*types.As
	// And one read per subject, for the same reason: a pull request is one
	// subject, and no line is about several.
	about := [][]string{nil}
	if len(subjects) > 0 {
		about = about[:0]
		for _, subject := range subjects {
			about = append(about, []string{subject})
		}
	}
	for _, predicate := range predicates {
		for _, subject := range about {
			found, err := reading.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Predicates: []string{predicate}, Subjects: subject, Contexts: repos, Limit: ats.EveryRow})
			if err != nil {
				return nil, errors.Wrapf(err, "failed to read the %s lines in %s", predicate, where)
			}
			lines = append(lines, found...)
		}
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].Timestamp.Before(lines[j].Timestamp) })
	return lines, nil
}

// foldApprovals reads the lines into one state per pull request. A line about
// a head the newest ask is not at is history and is not read.
func foldApprovals(lines []*types.As) map[string]*approvalState {
	states := map[string]*approvalState{}
	for _, as := range lines {
		subject, named := headOf(as.Subjects)
		predicate, said := headOf(as.Predicates)
		if !named || !said {
			continue
		}
		sha := attrString(as.Attributes, "sha")
		if predicate == watcher.ApprovalAsked {
			states[subject] = &approvalState{
				subject: subject, repo: attrString(as.Attributes, "repo"), pull: attrInt(as.Attributes, "pull"),
				sha: sha, base: attrString(as.Attributes, "base"), title: attrString(as.Attributes, "title"),
				link: attrString(as.Attributes, "link"), askedAt: as.Timestamp, movedAt: as.Timestamp,
			}
			continue
		}
		st, asked := states[subject]
		if !asked || st.sha != sha {
			continue
		}
		switch predicate {
		case watcher.ApprovalChecked:
			check := approvalCheck{name: attrString(as.Attributes, "name"), state: attrString(as.Attributes, "state"), link: attrString(as.Attributes, "link")}
			// It moved when a check came to another state: the same state said again moves nothing.
			if i := slices.IndexFunc(st.checks, func(c approvalCheck) bool { return c.name == check.name }); i >= 0 {
				if st.checks[i].state != check.state {
					st.movedAt = as.Timestamp
				}
				st.checks[i] = check
			} else {
				st.movedAt = as.Timestamp
				st.checks = append(st.checks, check)
			}
		case watcher.ApprovalAnswered:
			by, somebody := headOf(as.Actors)
			if !somebody {
				continue
			}
			st.option, st.said, st.answeredBy = attrString(as.Attributes, "option"), attrString(as.Attributes, "said"), by
		case watcher.ApprovalMerged, watcher.ApprovalClosed:
			st.over = true
		case watcher.ApprovalFailed:
			// A refused merge changes nothing: what stands still stands, and
			// the human presses again or not.
		}
	}
	return states
}

// openApprovalsAt is every pull request of repo still waiting on somebody
// whose newest ask is at sha. A check run is about one head: it reads the asks,
// and every line only of the pull requests asked at that head, not every line
// the node holds. On q those were 23,000 lines, read and decoded whole for each
// check_run GitHub delivered, until the node ran out of memory (2026-11-23).
func (s *QNTXServer) openApprovalsAt(repo, sha string) ([]*approvalState, error) {
	// "opportunistically implement sure performance optimizations"
	// 「[Opus 5.5] The asks of this repository alone: one of another is dropped below, so reading it was work for nothing.」
	asks, err := s.approvalLinesOf([]string{watcher.ApprovalAsked}, nil, []string{repo})
	if err != nil {
		return nil, err
	}
	var subjects []string
	for subject, st := range foldApprovals(asks) {
		if st.repo == repo && st.sha == sha {
			subjects = append(subjects, subject)
		}
	}
	if len(subjects) == 0 {
		return nil, nil
	}
	lines, err := s.approvalLinesOf(watcher.ApprovalPredicates, subjects, []string{repo})
	if err != nil {
		return nil, err
	}
	var open []*approvalState
	for _, st := range foldApprovals(lines) {
		if !st.over && st.repo == repo && st.sha == sha {
			open = append(open, st)
		}
	}
	return open, nil
}

// openApprovals is every pull request still waiting on somebody, newest first.
func (s *QNTXServer) openApprovals() ([]*approvalState, error) {
	return s.openApprovalsIn(nil)
}

// "make the readings and writes about them / 1. less stupid / 2. in mem"
//
// 「[Opus 5.5] approvalsHeld is what openApprovalsIn read, by the repositories it was asked of, until」
// 「[Opus 5.5] the node writes an approval line again: on q every look at what waits read 10,421」
// 「[Opus 5.5] asks with their merges and closes, 41% of its CPU (2026-12-21).」
type approvalsHeld struct {
	mu sync.Mutex
	// 「[Opus 5.5] written counts the approval lines written: a read that began before one is not held.」
	written uint64
	open    map[string][]*approvalState
}

// 「[Opus 5.5] wrote lets go of what is held, an approval line having been written.」
func (h *approvalsHeld) wrote() {
	h.mu.Lock()
	h.written++
	h.open = nil
	h.mu.Unlock()
}

// 「[Opus 5.5] copiesOf is open as the caller's own, which it may change: an answer is written onto」
// 「[Opus 5.5] its state (handleApprovalAnswer, mergeAnswered).」
func copiesOf(open []*approvalState) []*approvalState {
	out := make([]*approvalState, len(open))
	for i, st := range open {
		one := *st
		one.checks = slices.Clone(st.checks)
		out[i] = &one
	}
	return out
}

// openApprovalsIn is every pull request of these repositories (every one when
// none are named) still waiting on somebody, newest first.
func (s *QNTXServer) openApprovalsIn(repos []string) ([]*approvalState, error) {
	h := &s.approvalsHeld
	key := strings.Join(repos, "\n")
	h.mu.Lock()
	if open, held := h.open[key]; held {
		open = copiesOf(open)
		h.mu.Unlock()
		return open, nil
	}
	written := h.written
	h.mu.Unlock()
	open, err := s.openApprovalsRead(repos)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	if h.written == written {
		if h.open == nil {
			h.open = map[string][]*approvalState{}
		}
		h.open[key] = open
	}
	h.mu.Unlock()
	return copiesOf(open), nil
}

// 「[Opus 5.5] openApprovalsRead is openApprovalsIn, read from the store.」
func (s *QNTXServer) openApprovalsRead(repos []string) ([]*approvalState, error) {
	// "opportunistically implement sure performance optimizations"
	// 「[Opus 5.5] Whether a pull request is over is its asks, merges and closes alone: the checks and answers, most of every line, are read only of the ones still open.」
	ends, err := s.approvalLinesOf([]string{watcher.ApprovalAsked, watcher.ApprovalMerged, watcher.ApprovalClosed}, nil, repos)
	if err != nil {
		return nil, err
	}
	var subjects []string
	for subject, st := range foldApprovals(ends) {
		if !st.over {
			subjects = append(subjects, subject)
		}
	}
	if len(subjects) == 0 {
		return nil, nil
	}
	lines, err := s.approvalLinesOf(watcher.ApprovalPredicates, subjects, repos)
	if err != nil {
		return nil, err
	}
	var open []*approvalState
	for _, st := range foldApprovals(lines) {
		if !st.over {
			open = append(open, st)
		}
	}
	sort.Slice(open, func(i, j int) bool { return open[i].askedAt.After(open[j].askedAt) })
	return open, nil
}

func (a *approvalState) proto() *protocol.Approval {
	checks := make([]*protocol.ApprovalCheck, 0, len(a.checks))
	for _, c := range a.checks {
		checks = append(checks, &protocol.ApprovalCheck{Name: c.name, State: c.state, Link: c.link})
	}
	return &protocol.Approval{
		Subject: a.subject, Title: a.title, Link: a.link, Repo: a.repo, Pull: a.pull, Sha: a.sha, Base: a.base,
		AskedAt: a.askedAt.UTC().Format(time.RFC3339Nano), Checks: checks, Option: a.option, Said: a.said, Waits: a.waits(),
	}
}

// approvalLine writes one line about a pull request, by whoever it is by.
func (s *QNTXServer) approvalLine(by, subject, predicate, repo string, attributes map[string]any) error {
	return s.nodeRecords().nodeRecord(by, subject, predicate, repo, attributes)
}

func (s *QNTXServer) approvalsSignum() sigil.Signum {
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "approvals",
			Description: "Approvals: every pull request against main that waits on ROOT, with the checks on its head and what stands. The answer is the human's, through the approvals element, and no sigil.",
			Tags:        []string{"approval", "pull request", "merge"},
			Oasf:        []string{"software_engineering/version_control/pull_request_management"},
			Sigils: []*protocol.Sigil{
				{
					Name:   "list",
					Does:   "Every pull request that waits on ROOT, newest first: its checks, and what stands on it.",
					Answer: "protocol.Approvals",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: approvalsPath},
				},
			},
		},
		Answers: map[string]sigil.Answer{
			"list": s.approvalsList,
		},
	}
}

func (s *QNTXServer) approvalsList(context.Context, sigil.Sent) (any, *protocol.Refusal) {
	open, err := s.openApprovals()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	answer := &protocol.Approvals{Approvals: make([]*protocol.Approval, 0, len(open))}
	for _, st := range open {
		answer.Approvals = append(answer.Approvals, st.proto())
	}
	return answer, nil
}

// aToken is whether the admission is a bearer token's: it acts as its own
// did:key, which is not the route a person came in by. A person acts as that
// route, or as nobody in particular.
func aToken(admitted auth.Admission) bool {
	acts := admitted.ActsAs()
	return acts != admitted.Identity && strings.HasPrefix(acts, "did:key:")
}

// HandleApprovalAnswer takes one press: the human's, at ROOT, in a session.
// "Me, the human the logged in user". A token is refused whatever it holds,
// because a tool reaches it and the agent reaches every tool.
func (s *QNTXServer) HandleApprovalAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, approvalsAnswerPath+" answers POST, and this was "+r.Method)
		return
	}
	admitted, ok := auth.AdmissionFrom(r.Context())
	switch {
	case !ok:
		writeError(w, http.StatusUnauthorized, "an approval is answered by the logged-in human, and nobody is logged in")
		return
	case aToken(admitted):
		writeError(w, http.StatusForbidden, "an approval is answered by the logged-in human, not by "+admitted.ActsAs())
		return
	case !admitted.IsRoot():
		writeError(w, http.StatusForbidden, "approvals are ROOT's, and this session is "+admitted.LevelName())
		return
	}
	var sent struct {
		Subject string `json:"subject"`
		Sha     string `json:"sha"`
		Option  string `json:"option"`
		Said    string `json:"said"`
	}
	if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
		writeError(w, http.StatusBadRequest, "what was sent is not a JSON object naming subject, sha, option and said: "+err.Error())
		return
	}
	says, known := approvalSays[sent.Option]
	if !known || !slices.Contains(says, sent.Said) {
		writeError(w, http.StatusBadRequest, "no press says "+strconv.Quote(sent.Said)+" of "+strconv.Quote(sent.Option))
		return
	}
	open, err := s.openApprovals()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	i := slices.IndexFunc(open, func(st *approvalState) bool { return st.subject == sent.Subject })
	if i < 0 {
		writeError(w, http.StatusNotFound, sent.Subject+" waits on nobody")
		return
	}
	st := open[i]
	if st.sha != sent.Sha {
		writeError(w, http.StatusConflict, sent.Subject+" moved: it waits at "+st.sha+", and the press was about "+sent.Sha)
		return
	}
	if !st.presented() {
		writeError(w, http.StatusConflict, sent.Subject+" cannot be decided until every check on "+st.sha+" has passed")
		return
	}
	// A merge that waits on main's CI asks GitHub how main is before the press
	// is written down: a press the node cannot act on is refused, not kept.
	mergeNow := sent.Said == saysForceMerge
	if sent.Said == saysMergeWhenReady {
		green, err := s.mainGreen(r.Context(), st)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		mergeNow = green
	}
	if err := s.approvalLine(admitted.Identity, st.subject, watcher.ApprovalAnswered, st.repo,
		map[string]any{"sha": st.sha, "option": sent.Option, "said": sent.Said}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	st.option, st.said, st.answeredBy = sent.Option, sent.Said, admitted.Identity
	// "CANT YOU SEE THIS CODEPATH IS CRITICAL"
	// A press decides what is merged: who pressed, what, and from what it was
	// pressed stand in the node's log beside the line it wrote.
	s.logger.Infow("An approval is answered by the human", "approval", st.subject, "sha", st.sha,
		"option", sent.Option, "said", sent.Said, "by", admitted.Identity, "client_named_itself", namedItself(r), "merges_now", mergeNow)

	answered := &protocol.ApprovalAnswered{Subject: st.subject, Sha: st.sha, Option: st.option, Said: st.said, Did: didNothing}
	if st.waits() {
		answered.Did = didWaiting
	}
	if mergeNow {
		mergeSha, err := s.mergeApproval(r.Context(), st)
		if err != nil {
			s.logger.Errorw("An approval the human answered was not merged", "approval", st.subject, "sha", st.sha,
				"by", admitted.Identity, "client_named_itself", namedItself(r), "error", err)
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		s.logger.Infow("An approval is merged on the human's answer", "approval", st.subject, "sha", st.sha,
			"merge_sha", mergeSha, "by", admitted.Identity, "client_named_itself", namedItself(r))
		answered.Did, answered.MergeSha = didMerged, mergeSha
	}
	respond(w, s.logger, http.StatusOK, answered)
}

// mergeApproval merges the pull request at the head the human saw, as the
// App's installation where the repository is, and writes the merge down by
// the human who answered: the node did it, and the human decided it.
func (s *QNTXServer) mergeApproval(ctx context.Context, st *approvalState) (string, error) {
	repo, err := st.forgeRepo()
	if err != nil {
		return "", err
	}
	host, err := s.forges().For(repo)
	if err != nil {
		return "", err
	}
	mergeSha, err := host.MergeChange(ctx, forge.AsApp, repo, st.pull, st.sha)
	var refused forge.Refused
	if errors.As(err, &refused) {
		if err := s.approvalLine(s.nodeActor(), st.subject, watcher.ApprovalFailed, st.repo, map[string]any{"sha": st.sha, "error": refused.Says}); err != nil {
			return "", errors.Wrapf(err, "GitHub refused to merge %s at %s (%s), and the refusal was not written down", st.subject, st.sha, refused.Says)
		}
		return "", errors.Newf("GitHub refused to merge %s at %s: %s", st.subject, st.sha, refused.Says)
	}
	if err != nil {
		return "", errors.Wrapf(err, "GitHub was not asked to merge %s", st.subject)
	}
	if err := s.approvalLine(st.answeredBy, st.subject, watcher.ApprovalMerged, st.repo, map[string]any{"sha": st.sha, "merge_sha": mergeSha}); err != nil {
		return "", errors.Wrapf(err, "%s was merged and the merge was not written down", st.subject)
	}
	st.over = true
	return mergeSha, nil
}

// mainGreen is whether every check run at the head of the branch the pull
// request targets has concluded well. A branch nothing runs on waits on
// nothing.
func (s *QNTXServer) mainGreen(ctx context.Context, st *approvalState) (bool, error) {
	repo, err := st.forgeRepo()
	if err != nil {
		return false, err
	}
	host, err := s.forges().For(repo)
	if err != nil {
		return false, err
	}
	checks, err := host.Checks(ctx, forge.AsApp, repo, st.base, forge.EveryCheck)
	if err != nil {
		return false, errors.Wrapf(err, "the check runs on %s were not read", st.base)
	}
	for _, state := range checks.States {
		if state != forge.CheckDone {
			return false, nil
		}
	}
	return true, nil
}

// TODO(forge): GitHub's conclusion words. The adapter's, used by Checks and by the webhook path alike.
// concludedWell is a conclusion GitHub itself merges on.
func concludedWell(conclusion string) bool {
	return conclusion == "success" || conclusion == "neutral" || conclusion == "skipped"
}

// mergeWhatWaits merges every pull request of repo whose standing answer waits
// on main's CI, now that main's CI concluded, and names the ones it merged.
// Each is asked of GitHub again: the run that concluded may not have been the
// last. One that cannot be merged is said, and the others are still tried.
func (s *QNTXServer) mergeWhatWaits(ctx context.Context, repo string) ([]string, error) {
	open, err := s.openApprovalsIn([]string{repo})
	if err != nil {
		return nil, err
	}
	merged := []string{}
	var failed error
	for _, st := range open {
		if st.repo != repo || !st.waits() {
			continue
		}
		green, err := s.mainGreen(ctx, st)
		if err != nil {
			failed = stderrors.Join(failed, err)
			continue
		}
		if !green {
			continue
		}
		mergeSha, err := s.mergeApproval(ctx, st)
		if err != nil {
			failed = stderrors.Join(failed, err)
			continue
		}
		s.logger.Infow("main's CI passed and the merge the human waited for happened", "subject", st.subject, "sha", st.sha, "merge_sha", mergeSha, "by", st.answeredBy)
		merged = append(merged, st.subject)
	}
	return merged, failed
}

// attrInt reads a number an attribute holds, however the store gave it back.
// What does not read as one reads as nothing.
func attrInt(attrs map[string]any, key string) int64 {
	switch v := attrs[key].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0
		}
		return n
	case string:
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return 0
		}
		return n
	}
	return 0
}
