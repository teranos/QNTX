package server

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/ats/ucan"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] if Noah signs a grant with their own key and one of their agents brings it, should your QNTX accept it even though Noah never logged in there?」
// "i would say so yes"
//
// 「[Opus 5.6] readyCarried makes ready a line that came as the UCAN its by signed, brought by whoever the request is」
// 「[Opus 5.6] admitted as. The line is the UCAN's to say, so nothing is named beside it. Taking it is not reach:」
// 「[Opus 5.6] nothing here opens on one, and one that says what a role holds or reaches is refused.」
func (s *QNTXServer) readyCarried(w http.ResponseWriter, r *http.Request, req *attestationRequest, times writeTimes, entered time.Time) (*writing, bool) {
	if namesMoreThanItsUCAN(req) {
		writeError(w, http.StatusBadRequest, governance.Say("a-ucan-says-the-whole-line"))
		return nil, false
	}
	admitted, ok := auth.AdmissionFrom(r.Context())
	broughtBy := ""
	if ok {
		if broughtBy = admitted.ActsAs(); broughtBy == "" {
			broughtBy = admitted.Identity
		}
	}
	if broughtBy == "" {
		writeError(w, http.StatusForbidden, governance.Say("a-ucan-is-brought-by-nobody"))
		return nil, false
	}

	line, err := ucan.Read(req.UCAN)
	if err != nil {
		writeError(w, http.StatusBadRequest, governance.Say("a-ucan-was-not-taken", "err", err.Error()))
		return nil, false
	}
	now := time.Now()
	if line.Ended(now) {
		writeError(w, http.StatusBadRequest, governance.Say("a-ucan-has-ended", "id", line.ID))
		return nil, false
	}
	if saysWhatARoleHolds(line.What) {
		writeError(w, http.StatusForbidden, governance.Say("a-ucan-grants-no-role", "id", line.ID, "what", line.What))
		return nil, false
	}
	// 「[Opus 5.6] What is given is a word the bringer may write here (ADR-034). What is taken back is not asked for」
	// 「[Opus 5.6] one: it gives nothing, and counts only by who signed it.」
	if !line.TakesBack() && !mayWritePredicates(w, r, roleWrite{}, []string{line.What}) {
		return nil, false
	}

	storeAt := time.Now()
	store, ok := s.storeForWrite(w, r, false)
	times.store = time.Since(storeAt)
	if !ok {
		return nil, false
	}
	as := line.As(broughtBy, now)
	req.ID, req.Subjects, req.Predicates, req.Contexts, req.Actors, req.Source =
		as.ID, as.Subjects, as.Predicates, as.Contexts, as.Actors, as.Source
	one := &writing{w: w, req: *req, store: store, as: as, carried: &line, times: times, entered: entered}
	if store.AttestationExists(line.ID) {
		s.answerCarried(one, http.StatusOK, "exists")
		return nil, false
	}
	return one, true
}

func namesMoreThanItsUCAN(req *attestationRequest) bool {
	return req.ID != "" || len(req.Subjects) > 0 || len(req.Predicates) > 0 || len(req.Contexts) > 0 ||
		len(req.Actors) > 0 || req.Timestamp != nil || req.Source != "" || len(req.Attributes) > 0 ||
		len(req.Signature) > 0 || req.SignerDID != ""
}

// 「[Opus 5.6] saysWhatARoleHolds is a word of ADR-034's lines. Who may write one of those is asked at the door of」
// 「[Opus 5.6] whoever is there, and not again when it is read, so one carried in would give what its by may not.」
func saysWhatARoleHolds(what string) bool {
	return slices.Contains([]string{auth.PredicateRoleGranted, auth.PredicateRoleRevoked,
		auth.PredicateReachRevoked, auth.PredicateWordsRevoked}, strings.ToLower(what))
}

// 「[Opus 5.6] carriedAnswer is the answer to a line that came as a UCAN, but for whether it holds.」
type carriedAnswer struct {
	one    *writing
	code   int
	status string
}

// 「[Opus 5.6] answerCarried answers a line that came as a UCAN: that it is kept, and whether it holds now by the」
// 「[Opus 5.6] lines kept beside it. One that rests on a line nobody brought yet is kept, and holds once it is there.」
//
// 「[Opus 5.6] One of a batch waits for the rest of it: the line it rests on, or that takes it back, may be there.」
func (s *QNTXServer) answerCarried(one *writing, code int, status string) {
	said := &carriedAnswer{one: one, code: code, status: status}
	if batch, ok := one.w.(*answerWriter); ok {
		batch.waits = said
		return
	}
	kept, err := s.carriedLines(one.store, restsOn(one.carried))
	s.sayWhetherItHolds(said, kept, err)
}

// 「[Opus 5.6] answerWaiting answers every line of a batch that came as a UCAN, and reads what is kept of one once.」
func (s *QNTXServer) answerWaiting(answered []*answerWriter) {
	type of struct {
		store ats.AttestationStore
		who   string
	}
	type read struct {
		kept ucan.Kept
		err  error
	}
	reads := map[of]read{}
	for _, one := range answered {
		if one.waits == nil {
			continue
		}
		who := restsOn(one.waits.one.carried)
		asked := of{one.waits.one.store, who}
		found, ok := reads[asked]
		if !ok {
			found.kept, found.err = s.carriedLines(asked.store, who)
			reads[asked] = found
		}
		s.sayWhetherItHolds(one.waits, found.kept, found.err)
	}
}

// 「[Opus 5.6] restsOn is whom the lines are of that say whether line holds. One that takes another back names it by」
// 「[Opus 5.6] its CID, and not whom that one is of, so it is nobody in particular.」
func restsOn(line *ucan.Line) string {
	if line.TakesBack() {
		return ""
	}
	return line.Of
}

func (s *QNTXServer) sayWhetherItHolds(said *carriedAnswer, kept ucan.Kept, err error) {
	w, line := said.one.w, said.one.carried
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("a-ucan-was-not-read-back", "id", line.ID), http.StatusInternalServerError)
		return
	}
	// 「[Opus 5.6] A writer names the id of a line, so another can stand where this one belongs. It is said: a line」
	// 「[Opus 5.6] taking something back, believed to be kept and not there, would leave it standing.」
	if !kept.Has(line.ID) {
		writeError(w, http.StatusConflict, governance.Say("a-ucan-id-is-taken", "id", line.ID))
		return
	}
	answer := map[string]any{"id": line.ID, "status": said.status, "holds": true}
	if err := kept.Holds(*line); err != nil {
		answer["holds"], answer["why"] = false, err.Error()
	}
	respond(w, s.logger, said.code, answer)
}

// 「[Opus 5.6] readsLines is what lines are read from: a store, or one that only reads.」
type readsLines interface {
	GetAttestations(filters ats.AttestationFilter) ([]*types.As, error)
}

// 「[Opus 5.6] carriedLines is every line store keeps that came as a UCAN and is of who, or of anyone when who is」
// 「[Opus 5.6] nobody, and every one that takes a line back, each read again from its bytes.」
func (s *QNTXServer) carriedLines(store readsLines, who string) (ucan.Kept, error) {
	var lines []ucan.Line
	filters := []ats.AttestationFilter{{}}
	if who != "" {
		filters = []ats.AttestationFilter{{Contexts: []string{who}}, {Predicates: []string{ucan.Revokes}}}
	}
	for _, asked := range filters {
		asked.Source, asked.Limit = ucan.Source, ats.EveryRow
		asked.TimeStart, asked.TimeEnd = types.Unbounded(), types.Unbounded()
		found, err := store.GetAttestations(asked)
		if err != nil {
			return ucan.Kept{}, errors.Wrapf(err, "the lines of %q that came as a UCAN were not read", who)
		}
		for _, as := range found {
			line, carried, err := ucan.FromAs(as)
			if err != nil {
				// 「[Opus 5.6] Whoever wrote it did not come by readyCarried.」
				s.logger.Errorw("a kept line is not the UCAN beside it, and counts for nothing", "id", as.ID, "error", err)
				continue
			}
			if carried {
				lines = append(lines, line)
			}
		}
	}
	return ucan.Keep(lines), nil
}
