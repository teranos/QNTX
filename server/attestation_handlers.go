package server

// Attestation HTTP handlers — query and create attestations.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/identity"
	"github.com/teranos/QNTX/ats/parser"
	"github.com/teranos/QNTX/ats/signing"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/ats/ucan"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/reach"
	errors "github.com/teranos/sacred-error"
)

// Attestation size limits.
const (
	// maxAttestationBody matches the WebSocket message limit (client.go:maxMessageSize).
	// An attestation that can't survive the WebSocket shouldn't enter the store.
	// TODO: Make configurable via am.toml when image-carrying attestations ship.
	maxAttestationBody = 10 * 1024 * 1024 // 10 MB
)

// One page of attestations: what a caller gets when it asks for nothing, and
// the ceiling on what it gets when it asks for more.
const (
	pageDefault = 100
	pageMost    = 1000
)

// HandleAttestations routes GET (query) and POST (create) for /api/attestations.
// GET returns attestations matching optional filters (JSON array).
// Query parameters:
//   - ?subject=x    — filter by subject(s), comma-separated
//   - ?predicate=y  — filter by predicate(s), comma-separated
//   - ?context=z    — filter by context(s), comma-separated
//   - ?actor=a      — filter by actor(s), comma-separated
//   - ?source=s     — filter by source (exact match, e.g. "cli", "datapunt")
//   - ?since=T      — attestations at or after T ("yesterday", "3 days ago", "2025-01-15")
//   - ?until=T      — attestations at or before T (same expressions as since)
//   - ?on=T         — attestations within the day T falls on (excludes since/until)
//   - ?limit=N      — max results (default 100, max 1000)
//
// POST creates an attestation (idempotent, returns 200 if already exists).
func (s *QNTXServer) HandleAttestations(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleGetAttestations(w, r)
	case http.MethodPost:
		s.handleCreateAttestation(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, governance.Say("method-not-allowed-2"))
	}
}

// handleGetAttestations queries attestations with optional filters.
// GET /api/attestations?subject=x&predicate=y&context=z&actor=a&limit=100
// Multiple values for the same param use comma separation: ?predicate=a,b
func (s *QNTXServer) handleGetAttestations(w http.ResponseWriter, r *http.Request) {
	asked := time.Now()
	q := r.URL.Query()

	limit, errMsg := pageOf(q.Get("limit"))
	if errMsg != "" {
		writeError(w, http.StatusBadRequest, errMsg)
		return
	}

	// What the store was told, on every answer. A caller that asked for more
	// than the ceiling learns here that it was cut down, instead of reading a
	// full page as the whole of what exists.
	w.Header().Set("X-QNTX-Limit", strconv.Itoa(limit))

	// One row past the limit is asked for and never given: whether it came is
	// how the node knows the page was cut, which a full page alone cannot say.
	filter := ats.AttestationFilter{
		Subjects:   splitParam(q.Get("subject")),
		Predicates: splitParam(q.Get("predicate")),
		Contexts:   splitParam(q.Get("context")),
		Actors:     splitParam(q.Get("actor")),
		Source:     q.Get("source"),
		Limit:      limit + 1,
	}

	// Read scope narrows the query rather than refusing it. A token scoped to
	// one predicate that asks for everything gets its one predicate — asking
	// broadly is not an attempt to overreach, and a filter is the honest answer.
	// A read nobody admitted is a handler wired past the gate, and it is not
	// read unnarrowed.
	admitted, admittedOK := auth.AdmissionFrom(r.Context())
	if !admittedOK {
		writeError(w, http.StatusInternalServerError, governance.Say("this-route-was-served-without-a-gate"))
		return
	}
	var narrowAfter []string
	if scope, narrowed := admitted.ReadScope(); narrowed {
		predicates, atTheStore := narrowToScope(filter.Predicates, scope)
		if atTheStore {
			filter.Predicates = predicates
			if len(filter.Predicates) == 0 {
				w.Header().Set("X-QNTX-More", "false")
				respond(w, s.logger, http.StatusOK, []any{})
				return
			}
		} else {
			// The limit is the store's, so it counts rows before this
			// narrowing rather than after: a page can come back short.
			narrowAfter = scope
		}
	}
	// Below the ladder a read is what this person wrote and nothing else,
	// unless a READ line said `all`. The actor the node put on their
	// writes is the one asked for.
	if admitted.OwnOnly() {
		filter.Actors = []string{admitted.ActsAs()}
	}

	start, end, timeErr := parseTemporalParams(q.Get("since"), q.Get("until"), q.Get("on"))
	if timeErr != "" {
		writeError(w, http.StatusBadRequest, timeErr)
		return
	}
	filter.TimeStart = start
	filter.TimeEnd = end

	store, err := s.storeFor(r)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	attestations, err := store.GetAttestations(filter)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-query-attestations"), http.StatusInternalServerError)
		return
	}

	// The node knows it truncated, and says so. A caller reading a full page
	// with X-QNTX-More false has the whole of what exists.
	more := len(attestations) > limit
	if more {
		attestations = attestations[:limit]
	}
	w.Header().Set("X-QNTX-More", strconv.FormatBool(more))

	if narrowAfter != nil {
		attestations = onlyWhatMayBeRead(narrowAfter, attestations)
	}

	// A query that got slower while answering with the same amount is a
	// different problem from one that got slower because it is answering with
	// more, so both halves are recorded and neither is inferred from the other.
	// Only a query that answered lands here; the refusals above are counted at
	// the door and the store's own failure is already an issue.
	measure.Took(measure.QueryTook, time.Since(asked))
	measure.Sized(measure.QueryReturned, len(attestations))

	respond(w, s.logger, http.StatusOK, attestations)
}

// pageOf reads the limit parameter. A caller asking for more than the ceiling
// is not refused — it gets the ceiling, and the header carries what it got.
func pageOf(v string) (limit int, errMsg string) {
	if v == "" {
		return pageDefault, ""
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, governance.Say("invalid-limit", "v", fmt.Sprintf("%s", v))
	}
	if n > pageMost {
		return pageMost, ""
	}
	return n, ""
}

// parseTemporalParams reads the since/until/on query parameters into a time
// range, accepting the same expressions the ax language accepts ("yesterday",
// "3 days ago", "2025-01-15"). on spans the full UTC day its expression falls on,
// matching the ax grammar's on clause; temporal is one clause there, so on
// combined with since or until is refused rather than guessed at.
// A side no parameter names is unbounded, as an ax query naming no time is.
// Returns an error message, or empty string if valid.
func parseTemporalParams(since, until, on string) (start, end types.TimeBound, errMsg string) {
	if on != "" && (since != "" || until != "") {
		return types.TimeBound{}, types.TimeBound{}, governance.Say("on-names-a-single-day-and-cannot", "on", fmt.Sprintf("%s", on))
	}

	if on != "" {
		startOfDay, endOfDay, err := parser.ParseTemporalDay(on)
		if err != nil {
			return types.TimeBound{}, types.TimeBound{}, governance.Say("invalid-on-expression", "on", fmt.Sprintf("%q", on), "err", fmt.Sprintf("%v", err))
		}
		return types.BoundAt(startOfDay), types.BoundAt(endOfDay), ""
	}

	start, end = types.Unbounded(), types.Unbounded()
	if since != "" {
		t, err := parser.ParseTemporalExpression(since)
		if err != nil {
			return types.TimeBound{}, types.TimeBound{}, governance.Say("invalid-since-expression", "since", fmt.Sprintf("%q", since), "err", fmt.Sprintf("%v", err))
		}
		start = types.BoundAt(*t)
	}
	if until != "" {
		t, err := parser.ParseTemporalExpression(until)
		if err != nil {
			return types.TimeBound{}, types.TimeBound{}, governance.Say("invalid-until-expression", "until", fmt.Sprintf("%q", until), "err", fmt.Sprintf("%v", err))
		}
		end = types.BoundAt(*t)
	}
	return start, end, ""
}

// narrowToScope intersects what was asked for with what is permitted, and says
// whether the store can be told the answer.
//
// An empty request means "everything", which under a scope means everything
// permitted. A namespace in the scope has no literal list — `tag:` is every tag
// there will ever be — so a request for everything under one is read whole and
// narrowed after the store answers, which is what atTheStore false says.
func narrowToScope(asked, scope []string) (predicates []string, atTheStore bool) {
	if len(asked) == 0 {
		if auth.Names(scope) {
			return nil, false
		}
		return slices.Clone(scope), true
	}
	allowed := make([]string, 0, len(asked))
	for _, predicate := range asked {
		if auth.Permits(scope, predicate) {
			allowed = append(allowed, predicate)
		}
	}
	return allowed, true
}

// onlyWhatMayBeRead drops the attestations whose predicate this admission may
// not read. What the store could not be told, it is told here.
func onlyWhatMayBeRead(scope []string, found []*types.As) []*types.As {
	kept := make([]*types.As, 0, len(found))
	for _, as := range found {
		mayRead := len(as.Predicates) > 0
		for _, predicate := range as.Predicates {
			if !auth.Permits(scope, predicate) {
				mayRead = false
				break
			}
		}
		if mayRead {
			kept = append(kept, as)
		}
	}
	return kept
}

// splitParam splits a comma-separated query parameter into a string slice.
// Returns nil for empty input.
func splitParam(v string) []string {
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			result = append(result, p)
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

// Past this a write is worth a line.
const attestationWriteQuiet = 250 * time.Millisecond

// handleCreateAttestation accepts a browser-created attestation and stores it server-side.
// POST /api/attestations — idempotent (returns 200 if already exists).
func (s *QNTXServer) handleCreateAttestation(w http.ResponseWriter, r *http.Request) {
	// Cap request body to prevent unbounded memory allocation.
	r.Body = http.MaxBytesReader(w, r.Body, maxAttestationBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, governance.Say("invalid-request-body", "err", fmt.Sprintf("%v", err)))
		return
	}

	if !isList(body) {
		s.createAttestation(w, r, body)
		return
	}

	// "what i want is to move from 30 per minute to 1 per 30 sec"
	// A list is a batch: each one is written as a single POST of it would be,
	// and answered in the order sent, so a sender knows which landed.
	var batch []json.RawMessage
	if err := json.Unmarshal(body, &batch); err != nil {
		writeError(w, http.StatusBadRequest, governance.Say("invalid-request-body", "err", fmt.Sprintf("%v", err)))
		return
	}
	type result struct {
		Status int             `json:"status"`
		Answer json.RawMessage `json:"answer"`
	}
	answered := make([]*answerWriter, len(batch))
	// "if k took the list in memory and wrote it in one transaction, the drain would go far faster"
	//
	// What is ready is written together, in one go where the store can. A role,
	// reach or word line changes who may write what comes after it, so it is
	// written alone, after what came before it, and what comes after is made
	// ready once it stands.
	var run []*writing
	for i, one := range batch {
		answered[i] = &answerWriter{header: http.Header{}}
		ready, ok := s.readyAttestation(answered[i], r, one)
		if !ok {
			continue
		}
		if ready.kind.writesRole || (len(run) > 0 && run[0].store != ready.store) {
			s.writeTogether(r, run)
			run = nil
		}
		if ready.kind.writesRole {
			s.writeReady(r, ready)
			continue
		}
		run = append(run, ready)
	}
	s.writeTogether(r, run)
	s.answerWaiting(answered)

	results := make([]result, 0, len(batch))
	for _, one := range answered {
		results = append(results, result{Status: one.status, Answer: bytes.TrimSpace(one.body.Bytes())})
	}
	respond(w, s.logger, http.StatusOK, map[string]any{"results": results})
}

// writing is an attestation made ready to write, with what its answer needs.
type writing struct {
	w       http.ResponseWriter
	req     attestationRequest
	kind    roleWrite
	store   ats.AttestationStore
	as      *types.As
	carried *ucan.Line
	times   writeTimes
	entered time.Time
}

// writeTogether writes what is ready in one go when the store can
// (storage.ManyCreator), and each on its own otherwise, answering each.
func (s *QNTXServer) writeTogether(r *http.Request, run []*writing) {
	if len(run) == 0 {
		return
	}
	creator, ok := run[0].store.(storage.ManyCreator)
	if !ok || len(run) == 1 {
		for _, one := range run {
			s.writeReady(r, one)
		}
		return
	}
	ases := make([]*types.As, len(run))
	for i, one := range run {
		ases[i] = one.as
	}
	putAt := time.Now()
	answers, err := creator.CreateAttestations(ases)
	put := time.Since(putAt)
	for i, one := range run {
		said := err
		if err == nil {
			said = answers[i]
		}
		if !s.answerPut(one, said) {
			continue
		}
		// Each was in the one write, and is said to have taken all of it.
		one.times.put = put
		s.attestationWritten(r, one)
	}
}

// writeReady writes one attestation made ready, and answers it.
func (s *QNTXServer) writeReady(r *http.Request, one *writing) {
	putAt := time.Now()
	if !s.putAttestation(one) {
		return
	}
	one.times.put = time.Since(putAt)
	s.attestationWritten(r, one)
}

// ledBy is the actors with lead first, named once: a caller who already put
// it first has it there, and is not given it twice.
func ledBy(lead string, named []string) []string {
	if slices.Equal(named[:min(len(named), 1)], []string{lead}) {
		return named
	}
	return append([]string{lead}, named...)
}

// isList says whether a body's first value is a JSON array.
func isList(body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	return len(trimmed) > 0 && trimmed[0] == '['
}

// answerWriter keeps one attestation's answer in a batch: the status and body
// a single POST of it would have sent.
type answerWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
	// 「[Opus 5.6] waits is a line that came as a UCAN: whether it holds is asked once the whole batch is written.」
	waits *carriedAnswer
}

func (a *answerWriter) Header() http.Header { return a.header }

func (a *answerWriter) WriteHeader(status int) {
	if a.status == 0 {
		a.status = status
	}
}

func (a *answerWriter) Write(p []byte) (int, error) {
	if a.status == 0 {
		a.status = http.StatusOK
	}
	return a.body.Write(p)
}

// attestationRequest is the JSON of one attestation to write.
type attestationRequest struct {
	ID         string         `json:"id"`
	Subjects   []string       `json:"subjects"`
	Predicates []string       `json:"predicates"`
	Contexts   []string       `json:"contexts"`
	Actors     []string       `json:"actors"`
	Timestamp  *int64         `json:"timestamp"` // Unix seconds; left out is now, and 0 is 1970
	Source     string         `json:"source"`
	Attributes map[string]any `json:"attributes"`
	Signature  []byte         `json:"signature"`
	SignerDID  string         `json:"signer_did"`
	// 「[Opus 5.6] UCAN is the sealed bytes of one, in place of every other field (carried_lines.go).」
	UCAN []byte `json:"ucan"`
}

// roleWrite says which write a request is among the ones that are not any
// other: a role, a reach line or a word line.
type roleWrite struct {
	granting    string
	writesRole  bool
	writesReach bool
	writesWords bool
}

// writeTimes are the phases of a write, each timed, said on the log line at the
// end when the write was slow. A write is several reads of the store in a row,
// and which one is slow is not a thing to guess at.
type writeTimes struct {
	beforeHandler time.Duration
	store         time.Duration
	exists        time.Duration
	put           time.Duration
	rebuild       time.Duration
}

// createAttestation writes one attestation from its JSON and answers on w.
func (s *QNTXServer) createAttestation(w http.ResponseWriter, r *http.Request, raw []byte) {
	one, ok := s.readyAttestation(w, r, raw)
	if !ok {
		return
	}
	s.writeReady(r, one)
}

// readyAttestation reads one attestation from its JSON and makes it ready to
// write: admitted, its writer and store known, not already held, and built.
// False when it was answered on w instead.
func (s *QNTXServer) readyAttestation(w http.ResponseWriter, r *http.Request, raw []byte) (*writing, bool) {
	entered := time.Now()
	times := writeTimes{beforeHandler: sinceStarted(r.Context())}

	var req attestationRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeError(w, http.StatusBadRequest, governance.Say("invalid-request-body", "err", fmt.Sprintf("%v", err)))
		return nil, false
	}
	if len(req.UCAN) > 0 {
		return s.readyCarried(w, r, &req, times, entered)
	}
	if req.Source == ucan.Source {
		writeError(w, http.StatusBadRequest, governance.Say("a-ucan-is-brought-as-one"))
		return nil, false
	}

	// A signature is the writer's own, so the node signs nothing on its behalf
	// and stores what was signed as it was signed: the id, the moment and the
	// actors are the signer's to name, not the node's to fill in.
	claim, err := signing.Claimed(req.Signature, req.SignerDID)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("%s: %v", req.ID, err))
		return nil, false
	}
	if claim == signing.Signed && !s.signerHoldsKey(w, r, &req) {
		return nil, false
	}

	kind, ok := s.authorizeRoleWrite(w, r, &req)
	if !ok {
		return nil, false
	}
	if !mayWritePredicates(w, r, kind, req.Predicates) {
		return nil, false
	}

	actors, ok := s.actorsFor(w, r, &req, claim, kind.writesRole)
	if !ok {
		return nil, false
	}

	storeAt := time.Now()
	store, ok := s.storeForWrite(w, r, kind.writesRole)
	times.store = time.Since(storeAt)
	if !ok {
		return nil, false
	}

	existsAt := time.Now()
	if req.ID == "" && !s.nameAttestation(w, &req, claim, store) {
		return nil, false
	}

	// Idempotent: if already exists, return success
	if store.AttestationExists(req.ID) {
		respond(w, s.logger, http.StatusOK, map[string]string{"id": req.ID, "status": "exists"})
		return nil, false
	}
	times.exists = time.Since(existsAt)

	as, ok := s.buildAttestation(w, &req, actors, claim)
	if !ok {
		return nil, false
	}
	return &writing{w: w, req: req, kind: kind, store: store, as: as, times: times, entered: entered}, true
}

// attestationWritten keeps the node up with what was written, counts it, and
// answers it as created.
func (s *QNTXServer) attestationWritten(r *http.Request, one *writing) {
	req, times, as, kind, entered := &one.req, one.times, one.as, one.kind, one.entered
	times.rebuild = s.afterWrite(as, kind)

	// One per attestation the node took in over the API. The node's own
	// bookkeeping writes — clustering, refusals, plugin sync — are not this
	// number, and the store's own count is the place to go for those.
	measure.Count(measure.AttestationsWritten, 1)
	tookHandler := time.Since(entered)
	// The gate before the handler and the handler itself, as the access log
	// sees the request: a long wait before a quick handler is a slow write.
	took := times.beforeHandler + tookHandler
	measure.Took(measure.AttestationWriteTook, took)

	s.logSlowWrite(r, req, times, tookHandler, took)

	s.answerWritten(one, http.StatusCreated, "created")
}

// 「[Opus 5.6] answerWritten answers an attestation that is there now, and whether one that came as a UCAN holds.」
func (s *QNTXServer) answerWritten(one *writing, code int, status string) {
	if one.carried != nil {
		s.answerCarried(one, code, status)
		return
	}
	respond(one.w, s.logger, code, map[string]string{"id": one.req.ID, "status": status})
}

// signerHoldsKey says whether the key a request is signed with is one the
// person it is admitted as holds; it answers on w when not.
// "this person wrote it": the key it was signed with is one the person
// admitted holds. A request naming no person names nobody who wrote it.
func (s *QNTXServer) signerHoldsKey(w http.ResponseWriter, r *http.Request, req *attestationRequest) bool {
	admitted, ok := auth.AdmissionFrom(r.Context())
	if !ok {
		writeError(w, http.StatusForbidden, governance.Say("is-signed-by-and-this-request-is", "id", fmt.Sprintf("%s", req.ID), "signer-did", fmt.Sprintf("%s", req.SignerDID)))
		return false
	}
	// A token is an ed25519 seed, so its holder can sign as it: the
	// key is the one that admitted the request.
	if admitted.ActsAs() == req.SignerDID && admitted.Grant != nil {
		return true
	}
	writer, found, err := s.authHandler.UserByID(admitted.UserID)
	if err != nil {
		writeWrappedError(w, s.logger, err,
			governance.Say("the-user-who-signed-was-not-read", "user-id", fmt.Sprintf("%q", admitted.UserID), "id", fmt.Sprintf("%s", req.ID)),
			http.StatusInternalServerError)
		return false
	}
	if !found {
		writeError(w, http.StatusForbidden, governance.Say("is-signed-by-and-is-admitted-as", "id", fmt.Sprintf("%s", req.ID), "signer-did", fmt.Sprintf("%s", req.SignerDID), "identity", fmt.Sprintf("%s", admitted.Identity)))
		return false
	}
	if !writer.HoldsKey(req.SignerDID) {
		writeError(w, http.StatusForbidden, governance.Say("is-signed-by-a-key-user-does", "id", fmt.Sprintf("%s", req.ID), "signer-did", fmt.Sprintf("%s", req.SignerDID), "id2", fmt.Sprintf("%s", writer.ID)))
		return false
	}
	return true
}

// authorizeRoleWrite says which write a request is, and answers on w when it is
// one its admission may not make.
//
// A role is an attestation, so granting one is a write like any other and
// there is no new endpoint. Who may make it is not like any other:
// MayGrantRoles decides, and nothing else here does.
//
// A reach line is the same kind of write: REACH as the subject, the paths,
// and the roles that reach them. Same writers, same store.
func (s *QNTXServer) authorizeRoleWrite(w http.ResponseWriter, r *http.Request, req *attestationRequest) (roleWrite, bool) {
	granting, writesRole := auth.RoleWritten(req.Predicates)
	subject := ""
	if len(req.Subjects) == 1 {
		subject = strings.ToUpper(req.Subjects[0])
	}
	writesReach := subject == reach.Subject
	if writesReach {
		granting, writesRole = reach.Subject, true
		line, err := reach.ReadLine(req.Subjects, req.Predicates, req.Contexts, req.Actors, time.Now())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return roleWrite{}, false
		}
		// The compiled-in table is static and runtime never supersedes it: a
		// level opens a plugin's route and nothing else.
		if outside := line.Unopenable(s.pluginRoute); len(outside) > 0 {
			writeError(w, http.StatusBadRequest, governance.Say("a-runtime-line-opens-only-a-plugins", "outside", fmt.Sprintf("%v", outside)))
			return roleWrite{}, false
		}
	}
	// A WRITE or READ line says what a role may say. ROOT's to write, like a
	// reach line, and kept in the same place.
	writesWords := subject == auth.SubjectWrite || subject == auth.SubjectRead
	if writesWords {
		granting, writesRole = subject, true
		// The revoke marker is not a word: a line carrying only it names none.
		if words, _ := auth.WordsOn(req.Predicates); len(words) == 0 || len(req.Contexts) == 0 {
			writeError(w, http.StatusBadRequest,
				governance.Say("a-line-names-the-words-as-predicates", "subject", fmt.Sprintf("%s", subject)))
			return roleWrite{}, false
		}
	}
	if writesRole {
		admitted, ok := auth.AdmissionFrom(r.Context())
		switch {
		case s.authHandler == nil:
			writeError(w, http.StatusForbidden,
				governance.Say("is-roots-to-write-and-this-node", "granting", fmt.Sprintf("%s", granting)))
			return roleWrite{}, false
		case !ok:
			writeError(w, http.StatusForbidden,
				governance.Say("is-roots-to-write-and-this-request", "granting", fmt.Sprintf("%s", granting)))
			return roleWrite{}, false
		case (writesReach || writesWords) && !s.authHandler.MayGrantRoles(admitted):
			writeError(w, http.StatusForbidden,
				governance.Say("is-roots-to-write-and-this-admission", "granting", fmt.Sprintf("%s", granting), "level-name", fmt.Sprintf("%s", admitted.LevelName())))
			return roleWrite{}, false
		case !writesReach && !writesWords && !s.mayGrantEvery(admitted, req.Predicates, req.Contexts):
			// `by` is read here: a coordinator grants what a reach line said a
			// coordinator may, in the namespace they act in, and nothing else.
			writeError(w, http.StatusForbidden,
				governance.Say("of-in-is-not-this-admissions-to", "granting", fmt.Sprintf("%s", granting), "predicates", fmt.Sprintf("%v", rolesNamed(req.Predicates)), "contexts", fmt.Sprintf("%v", req.Contexts), "level-name", fmt.Sprintf("%s", admitted.LevelName()), "roles", fmt.Sprintf("%v", admitted.Roles())))
			return roleWrite{}, false
		}
	}
	return roleWrite{granting: granting, writesRole: writesRole, writesReach: writesReach, writesWords: writesWords}, true
}

// mayWritePredicates says whether the admission may write every predicate on
// the way in, and answers on w naming the first it may not.
//
// Every other write is allowed a predicate at a time, so every predicate on
// the way in is checked rather than the first one. Refusing names the
// predicate. A grant, a reach line and a word line were decided above by
// who may write one, not by what a role may say.
func mayWritePredicates(w http.ResponseWriter, r *http.Request, kind roleWrite, predicates []string) bool {
	if admitted, ok := auth.AdmissionFrom(r.Context()); ok && !kind.writesRole {
		for _, predicate := range predicates {
			if !admitted.MayWrite(predicate) {
				writeError(w, http.StatusForbidden,
					governance.Say("holding-may-not-write", "level-name", fmt.Sprintf("%s", admitted.LevelName()), "roles", fmt.Sprintf("%v", admitted.Roles()), "predicate", fmt.Sprintf("%q", predicate)))
				return false
			}
		}
	}
	return true
}

// actorsFor is the actors an attestation is written with, and answers on w
// when a signer named others than the node would write.
//
// TOKATTEST: each token is its own actor. Its DID leads,
// because that is the one name here nobody had to be trusted about.
func (s *QNTXServer) actorsFor(w http.ResponseWriter, r *http.Request, req *attestationRequest, claim signing.Claim, writesRole bool) ([]string, bool) {
	actors := req.Actors
	if admitted, ok := auth.AdmissionFrom(r.Context()); ok {
		// Two actors can make contradictory claims about the same subject and
		// both are valid (docs/attestation.md), so what a caller names stands.
		// A token signs as its DID; a person holding a role signs as the route
		// they came in by, so a read of their own rows has something to match.
		switch {
		case admitted.ActsAs() != "":
			actors = ledBy(admitted.ActsAs(), req.Actors)
		case writesRole:
			// A ROOT session carries no grant, so the line would name no
			// granter — and a grant whose actor is nobody cannot outrank one.
			actors = ledBy(admitted.Identity, req.Actors)
		}
	}
	// "the node"
	//
	// authors what its caller named nobody for.
	if len(actors) == 0 {
		actors = []string{s.nodeActor()}
	}
	// The actors are under the signature, so the node puts none in: the signer
	// names them as the node would write them.
	if claim == signing.Signed && !slices.Equal(actors, req.Actors) {
		writeError(w, http.StatusBadRequest, governance.Say("is-signed-by-naming-actors-and-this", "id", fmt.Sprintf("%s", req.ID), "signer-did", fmt.Sprintf("%s", req.SignerDID), "actors", fmt.Sprintf("%v", req.Actors), "actors2", fmt.Sprintf("%v", actors)))
		return nil, false
	}
	return actors, true
}

// storeForWrite is the store a write goes to, and answers on w when there is none.
//
// Roles are kept where the node keeps what it knows about itself, whatever
// namespace the writer is in. Writing there is not seeing there: this is
// the one place storeFor does not decide, and it decides nothing else. Who
// may write one was settled above, by mayGrantEvery and MayGrantRoles.
func (s *QNTXServer) storeForWrite(w http.ResponseWriter, r *http.Request, writesRole bool) (ats.AttestationStore, bool) {
	var store ats.AttestationStore
	var storeErr error
	if writesRole {
		store, storeErr = s.held.WriteWhatTheNodeKnowsOfItself()
	} else {
		store, storeErr = s.storeFor(r)
	}
	if storeErr != nil {
		writeError(w, http.StatusForbidden, storeErr.Error())
		return nil, false
	}
	return store, true
}

// nameAttestation gives an attestation that came without an id a vanity ASID,
// and answers on w when it cannot be given one.
func (s *QNTXServer) nameAttestation(w http.ResponseWriter, req *attestationRequest, claim signing.Claim, store ats.AttestationStore) bool {
	if claim == signing.Signed {
		writeError(w, http.StatusBadRequest, governance.Say("an-attestation-signed-by-names-its-id", "signer-did", fmt.Sprintf("%s", req.SignerDID)))
		return false
	}
	// The id is seeded from the first subject and predicate, so there
	// must be one of each to seed it from.
	if len(req.Subjects) == 0 || len(req.Predicates) == 0 {
		writeError(w, http.StatusBadRequest, governance.Say("an-id-is-seeded-from-the-first", "subjects", fmt.Sprintf("%v", req.Subjects), "predicates", fmt.Sprintf("%v", req.Predicates)))
		return false
	}
	subject := req.Subjects[0]
	predicate := req.Predicates[0]
	context := "_"
	if len(req.Contexts) > 0 {
		context = req.Contexts[0]
	}
	checkExists := func(asid string) bool {
		return store.AttestationExists(asid)
	}
	generated, err := identity.GenerateASUIDWithRetry("AS", subject, predicate, context, checkExists)
	if err != nil {
		writeWrappedError(w, s.logger, err,
			governance.Say("failed-to-generate-asid-for-subjects", "subjects", fmt.Sprintf("%v", req.Subjects)),
			http.StatusInternalServerError)
		return false
	}
	req.ID = generated
	return true
}

// buildAttestation is the attestation a request writes, signature verified when
// it carries one; it answers on w when it cannot be built.
func (s *QNTXServer) buildAttestation(w http.ResponseWriter, req *attestationRequest, actors []string, claim signing.Claim) (*types.As, bool) {
	// A timestamp left out is the moment it arrived (omitting is how a caller
	// asks for the default), and one said is the moment said, 0 included.
	ts := time.Now()
	if said := req.Timestamp; said != nil {
		ts = time.Unix(*said, 0)
	} else if claim == signing.Signed {
		writeError(w, http.StatusBadRequest, governance.Say("is-signed-by-and-names-no-timestamp", "id", fmt.Sprintf("%s", req.ID), "signer-did", fmt.Sprintf("%s", req.SignerDID)))
		return nil, false
	}

	as := &types.As{
		ID:         req.ID,
		Subjects:   req.Subjects,
		Predicates: req.Predicates,
		Contexts:   req.Contexts,
		Actors:     actors,
		Timestamp:  ts,
		Source:     req.Source,
		Attributes: req.Attributes,
		CreatedAt:  time.Now(),
		Signature:  req.Signature,
		SignerDID:  req.SignerDID,
	}
	if claim == signing.Signed {
		if err := signing.Verify(as); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, signing.ErrInvalidSignature) {
				status = http.StatusBadRequest
			}
			writeWrappedError(w, s.logger, err,
				governance.Say("signature-not-verified"), status)
			return nil, false
		}
	}
	return as, true
}

// putAttestation stores as and answers on w for every outcome but the write
// going well, which is the caller's to answer.
func (s *QNTXServer) putAttestation(one *writing) bool {
	store, as := one.store, one.as
	// Use high priority so POST jumps ahead of queued plugin writes.
	var createErr error
	type highPriorityCreator interface {
		CreateAttestationHighPriority(as *types.As) error
	}
	if hp, ok := store.(highPriorityCreator); ok {
		createErr = hp.CreateAttestationHighPriority(as)
	} else {
		createErr = store.CreateAttestation(as)
	}
	return s.answerPut(one, createErr)
}

// answerPut answers a write the store answered with createErr, and says
// whether it was written: what the store refuses, holds already or failed at
// is answered on w.
func (s *QNTXServer) answerPut(one *writing, createErr error) bool {
	w, req := one.w, &one.req
	// What the store takes is the store's to say, for this door and every
	// other: an attestation it refuses is the writer's to fix.
	if ats.Unwritable(createErr) {
		writeError(w, http.StatusBadRequest, createErr.Error())
		return false
	}
	// The same answer the check above gives: the store held it before this write.
	if ats.AlreadyExists(createErr) {
		measure.Count(measure.AttestationsRepeated, 1)
		s.answerWritten(one, http.StatusOK, "exists")
		return false
	}
	if err := createErr; err != nil {
		s.attestationWriteFailed.Store(true)
		writeWrappedError(w, s.logger, err,
			governance.Say("failed-to-create-attestation-subjects-predicates-source", "id", fmt.Sprintf("%s", req.ID), "subjects", fmt.Sprintf("%v", req.Subjects), "predicates", fmt.Sprintf("%v", req.Predicates), "source", fmt.Sprintf("%s", req.Source)),
			http.StatusInternalServerError)
		return false
	}
	s.attestationWriteFailed.Store(false)
	return true
}

// afterWrite keeps the node up with a role or reach line it has just stored,
// and says how long rebuilding what it serves took.
func (s *QNTXServer) afterWrite(as *types.As, kind roleWrite) time.Duration {
	// What the node holds about who is of what was true until this line. The
	// node is the only writer of one, so this is the whole of keeping up.
	if kind.writesRole && s.authHandler != nil {
		s.authHandler.ForgetRoles()
	}
	// A reach line changes what the node serves, so what it serves is built
	// again from the table and the store, whole. Never patched.
	var tookRebuild time.Duration
	if kind.writesReach && s.served != nil {
		rebuildAt := time.Now()
		if unreachable, err := s.reopen(); err != nil {
			s.logger.Errorw("the reach line is stored and not served; what the node serves is unchanged",
				"id", as.ID, "error", err)
		} else {
			s.logger.Infow("Reach line served", "id", as.ID, "unreachable", unreachable)
		}
		tookRebuild = time.Since(rebuildAt)
	}
	return tookRebuild
}

// logSlowWrite says a write that was slow, with the phase it was slow in.
// A write that went well is the attestation itself and the two numbers
// measured above.
func (s *QNTXServer) logSlowWrite(r *http.Request, req *attestationRequest, times writeTimes, tookHandler, took time.Duration) {
	if took < attestationWriteQuiet {
		return
	}
	s.logger.Infow("Attestation created slowly",
		"id", req.ID,
		"subjects", req.Subjects,
		"predicates", req.Predicates,
		"source", req.Source,
		"client", r.RemoteAddr,
		"before_handler", times.beforeHandler,
		"store", times.store,
		"exists", times.exists,
		"put", times.put,
		"rebuild", times.rebuild,
		"handler", tookHandler,
		"took", took)
}
