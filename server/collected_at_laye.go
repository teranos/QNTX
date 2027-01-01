package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] On a node that names a laye, laye holds what is collected. A person the node」
// 「[Opus 5.5] admitted holds the node's session, which laye passes on unread, so the node asks」
// 「[Opus 5.5] laye for them, signed as itself and naming the route they came in by. laye says」
// 「[Opus 5.5] whose it is and who is root, as for a session it issued itself.」

// 「[Opus 5.5] askedOfLaye answers collected's sigil act for the person asking, from laye.」
func (s *QNTXServer) askedOfLaye(ctx context.Context, act string, sent sigil.Sent) (any, *protocol.Refusal) {
	if act != "list" {
		if refused := aPersonsToSay(ctx, act); refused != nil {
			return nil, refused
		}
	}
	admitted, ok := auth.AdmissionFrom(ctx)
	if !ok || admitted.Identity == "" {
		return nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: governance.Say("what-is-collected-is-layes-and-laye")}
	}
	person := admitted.Identity
	layes := s.layesFor(ctx)
	if act == "list" {
		return s.layesShow(ctx, layes, person, false)
	}
	at, all, did, refused := s.waitsAt(ctx, layes, person, sent)
	if refused != nil {
		return nil, refused
	}
	asked := map[string]any{"person": person, "did": did}
	switch act {
	case "release":
		// ids that name nothing are no way to say everything, as at the node (collectedRelease).
		if sent["ids"] != "" && len(idsOf(sent["ids"])) != len(strings.Split(sent["ids"], ",")) {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "ids", Says: governance.Say("ids-names-each-thing-said-that-goes")}
		}
		if ids := idsOf(sent["ids"]); len(ids) > 0 {
			asked["ids"] = ids
		}
		if sent["drawn"] != "" && !drawnAs(all, did, sent["drawn"]) {
			return nil, changedSince(sent["to"])
		}
	case "cancel":
		if sent["drawn"] != "" && !drawnAs(all, did, sent["drawn"]) {
			return nil, changedSince(sent["to"])
		}
	}
	for _, field := range []string{"says", "until", "id"} {
		if v := sent[field]; v != "" {
			asked[field] = v
		}
	}
	// "whether it was the QNTX-App on the phone, the app's island, or a collected tool"
	// 「[Opus 5.5] Where the person pressed goes to laye with the press, for the sentence laye begins what goes with.」
	if from := pressedFrom(ctx); from != "" {
		asked["from"] = from
	}
	if _, refused := s.askLaye(ctx, at, collectedForPath+"/"+act, asked); refused != nil {
		return nil, refused
	}
	by, client := decidedBy(ctx)
	s.logger.Infow("A person's press on what is collected for an agent was made at laye", "act", act, "to", did, "laye", at, "by", by, "client_named_itself", client)
	// 「[Opus 5.6] Only the laye pressed at shows something new. The press is made: where what waits is not shown after」
	// 「[Opus 5.6] it, that is what is said, so that nobody presses again.」
	now, refused := s.layeShows(ctx, at, person, true)
	if refused == nil {
		now, refused = s.layesShow(ctx, layes, person, false)
	}
	if refused != nil {
		return nil, &protocol.Refusal{Why: refused.GetWhy(), Says: act + " was done at " + at + ". What waits now was not shown: " + refused.GetSays()}
	}
	return now, nil
}

// 「[Opus 5.6] layesShow is what waits for person at each of layes, as one list. A laye that did not answer is」
// 「[Opus 5.6] refused in its own words: a list short of what waits there would read as nothing waiting.」
func (s *QNTXServer) layesShow(ctx context.Context, layes []string, person string, fresh bool) (*protocol.CollectedAll, *protocol.Refusal) {
	whole := &protocol.CollectedAll{Collected: []*protocol.Collected{}}
	for _, at := range layes {
		all, refused := s.layeShows(ctx, at, person, fresh)
		if refused != nil {
			return nil, refused
		}
		whole.Collected = append(whole.Collected, all.Collected...)
	}
	slices.SortStableFunc(whole.Collected, func(a, b *protocol.Collected) int { return strings.Compare(a.GetTo(), b.GetTo()) })
	return whole, nil
}

// 「[Opus 5.6] waitsAt is the laye where what is pressed waits for the agent sent names, all that waits there, and the」
// 「[Opus 5.6] agent's DID. Where something waits for that agent at more than one, it is the one that keeps what sent」
// 「[Opus 5.6] names by id, or shows what was drawn; a press that names neither is not guessed at.」
func (s *QNTXServer) waitsAt(ctx context.Context, layes []string, person string, sent sigil.Sent) (string, *protocol.CollectedAll, string, *protocol.Refusal) {
	type waiting struct {
		at  string
		all *protocol.CollectedAll
		did string
	}
	var found []waiting
	var not *protocol.Refusal
	for _, at := range layes {
		all, refused := s.layeShows(ctx, at, person, false)
		if refused == nil {
			var did string
			if did, refused = collectedNamedIn(all, sent["to"]); refused == nil {
				found = append(found, waiting{at, all, did})
				continue
			}
		}
		if not == nil || refused.GetWhy() != sigil.NotFound {
			not = refused
		}
	}
	if len(found) == 0 {
		return "", nil, "", not
	}
	if len(found) == 1 {
		return found[0].at, found[0].all, found[0].did, nil
	}
	ids := append(idsOf(sent["ids"]), idsOf(sent["id"])...)
	at := make([]string, 0, len(found))
	for _, one := range found {
		if len(ids) > 0 && keepsOneOf(one.all, one.did, ids) || len(ids) == 0 && sent["drawn"] != "" && drawnAs(one.all, one.did, sent["drawn"]) {
			return one.at, one.all, one.did, nil
		}
		at = append(at, one.at)
	}
	if len(ids) > 0 || sent["drawn"] != "" {
		return found[0].at, found[0].all, found[0].did, nil
	}
	return "", nil, "", &protocol.Refusal{Why: sigil.Invalid, Param: "to", Says: "something waits for " + sent["to"] + " at " + strings.Join(at, " and at ") + ": name the DID it waits under, or the ids of what is meant"}
}

// 「[Opus 5.6] keepsOneOf is whether one of ids waits for did in all.」
func keepsOneOf(all *protocol.CollectedAll, did string, ids []string) bool {
	for _, one := range all.GetCollected() {
		if one.GetDid() == did && slices.ContainsFunc(one.GetWaiting(), func(said *protocol.CollectedSaid) bool { return slices.Contains(ids, said.GetId()) }) {
			return true
		}
	}
	return false
}

// "/api/collected/release: HTTP 500 laye answered /laye/collected/for/release 429 Too Many Requests: error code: 1015"
//
// 「[Opus 5.5] Every chat with the Node Agent asks what is collected every five seconds」
// 「[Opus 5.5] (QNTX-Web collected-element.ts), and each ask was laye asked again. On」
// 「[Opus 5.5] 2026-12-14 from 07:39 to 07:42 laye's Cloudflare refused q (1015), two」
// 「[Opus 5.5] chats asking every five seconds through it, and ROOT's press to send was」
// 「[Opus 5.5] refused with them.」

// 「[Opus 5.5] layeShowsFor is how long what laye showed for a person is what is shown to」
// 「[Opus 5.5] everyone who asks, before laye is asked again: as often as a chat looks.」
var layeShowsFor = 5 * time.Second

// 「[Opus 5.5] layeQuietFor is how long laye is not asked after it said too many requests」
// 「[Opus 5.5] and named no Retry-After.」
var layeQuietFor = time.Minute

// 「[Opus 5.5] layeHeld is what laye last showed for each person, and until when laye is」
// 「[Opus 5.5] not asked after it said too many requests.」
// 「[Opus 5.6] Each laye has its own, by where it answers: one that is slow or asked too much holds up no other.」
type layeHeld struct{ layes sync.Map }

func (h *layeHeld) at(origin string) *layeHeldAt {
	one, _ := h.layes.LoadOrStore(origin, &layeHeldAt{})
	return one.(*layeHeldAt)
}

type layeHeldAt struct {
	mu         sync.Mutex
	shown      map[string]layeShown
	quietUntil atomic.Int64
}

type layeShown struct {
	all *protocol.CollectedAll
	at  time.Time
}

// 「[Opus 5.5] layeShows is what waits for person at laye, as collected list says it. One」
// 「[Opus 5.5] asks laye at a time, and what laye showed within layeShowsFor is what everyone」
// 「[Opus 5.5] who asks after is shown; fresh asks laye whatever it showed, as after a press.」
func (s *QNTXServer) layeShows(ctx context.Context, origin, person string, fresh bool) (*protocol.CollectedAll, *protocol.Refusal) {
	laye := s.laye.at(origin)
	laye.mu.Lock()
	defer laye.mu.Unlock()
	if held, ok := laye.shown[person]; ok && !fresh && time.Since(held.at) < layeShowsFor {
		return proto.Clone(held.all).(*protocol.CollectedAll), nil
	}
	answered, refused := s.askLaye(ctx, origin, collectedForPath, map[string]any{"person": person})
	if refused != nil {
		return nil, refused
	}
	all := &protocol.CollectedAll{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(answered, all); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("layes-answer-is-not-what-is-collected", "error", err.Error(), "answered", string(answered))}
	}
	if all.Collected == nil {
		all.Collected = []*protocol.Collected{}
	}
	slices.SortFunc(all.Collected, func(a, b *protocol.Collected) int { return strings.Compare(a.GetTo(), b.GetTo()) })
	if laye.shown == nil {
		laye.shown = map[string]layeShown{}
	}
	laye.shown[person] = layeShown{all: proto.Clone(all).(*protocol.CollectedAll), at: time.Now()}
	return all, nil
}

// 「[Opus 5.5] askLaye posts asked to laye at path, signed as the node, and answers what laye」
// 「[Opus 5.5] said; what laye refused is refused in laye's words.」
func (s *QNTXServer) askLaye(ctx context.Context, origin, path string, asked map[string]any) ([]byte, *protocol.Refusal) {
	failed := func(err error) *protocol.Refusal { return &protocol.Refusal{Why: sigil.Failed, Says: err.Error()} }
	if refused := layeReachable(origin); refused != nil {
		return nil, failed(refused)
	}
	if s.authHandler == nil {
		return nil, failed(errors.New("this node has no key to sign as, so laye is not asked what is collected"))
	}
	// 「[Opus 5.5] A laye that said too many requests is not asked again until its wait is over:」
	// 「[Opus 5.5] each ask in it is refused, and asked, it waits longer.」
	if until := time.Unix(0, s.laye.at(origin).quietUntil.Load()); time.Now().Before(until) {
		return nil, failed(errors.Newf("laye said this node asks too many requests, so laye is not asked %s until %s UTC", path, until.UTC().Format(time.TimeOnly)))
	}
	signed, err := s.authHandler.SignedAsNode(origin)
	if err != nil {
		return nil, failed(err)
	}
	body, err := json.Marshal(asked)
	if err != nil {
		return nil, failed(errors.Wrap(err, "what laye is asked did not serialize"))
	}
	within, done := context.WithTimeout(ctx, handedWithin)
	defer done()
	req, err := http.NewRequestWithContext(within, http.MethodPost, origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, failed(errors.Wrap(err, "the request to laye was not made"))
	}
	req.Header.Set("Authorization", signed)
	req.Header.Set("Content-Type", "application/json")
	resp, err := toLaye.Do(req)
	if err != nil {
		return nil, failed(errors.Wrapf(err, "laye at %s did not answer", origin))
	}
	defer resp.Body.Close()
	answered, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, failed(errors.Wrap(err, "laye's answer did not arrive"))
	}
	if resp.StatusCode == http.StatusOK {
		return answered, nil
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		wait := layeQuietFor
		if seconds, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && seconds > 0 {
			wait = time.Duration(seconds) * time.Second
		}
		until := time.Now().Add(wait)
		s.laye.at(origin).quietUntil.Store(until.UnixNano())
		return nil, failed(errors.Newf("laye answered %s %s: %s; laye is not asked again until %s UTC", path, resp.Status, strings.TrimSpace(string(answered)), until.UTC().Format(time.TimeOnly)))
	}
	why := sigil.Failed
	switch resp.StatusCode {
	case http.StatusBadRequest:
		why = sigil.Invalid
	case http.StatusForbidden, http.StatusUnauthorized:
		why = sigil.NotAllowed
	case http.StatusNotFound:
		why = sigil.NotFound
	}
	return nil, &protocol.Refusal{Why: why, Says: governance.Say("laye-answered", "path", path, "status", resp.Status, "answered", strings.TrimSpace(string(answered)))}
}

// 「[Opus 5.5] collectedNamedIn is the DID of the agent something waits for in all, under its」
// 「[Opus 5.5] DID or its name, as collectedNamed is for the node's own collection.」
func collectedNamedIn(all *protocol.CollectedAll, name string) (string, *protocol.Refusal) {
	name = strings.TrimSpace(name)
	for _, one := range all.GetCollected() {
		if one.GetDid() == name {
			return name, nil
		}
	}
	for _, one := range all.GetCollected() {
		if strings.EqualFold(one.GetTo(), name) {
			return one.GetDid(), nil
		}
	}
	return "", &protocol.Refusal{Why: sigil.NotFound, Param: "to", Says: governance.Say("nothing-is-collected-for", "name", name)}
}

// 「[Opus 5.5] drawnAs is whether what waits for did in all is still what was drawn.」
func drawnAs(all *protocol.CollectedAll, did, drawn string) bool {
	for _, one := range all.GetCollected() {
		if one.GetDid() != did || len(one.GetWaiting()) == 0 {
			continue
		}
		waiting := make([]collectedSaid, 0, len(one.GetWaiting()))
		for _, said := range one.GetWaiting() {
			waiting = append(waiting, collectedSaid{ID: said.GetId(), Says: said.GetSays()})
		}
		return drawnOf(waiting) == drawn
	}
	return false
}
