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
	all, refused := s.layeShows(ctx, person, false)
	if refused != nil || act == "list" {
		return all, refused
	}
	did, refused := collectedNamedIn(all, sent["to"])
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
	if _, refused := s.askLaye(ctx, collectedForPath+"/"+act, asked); refused != nil {
		return nil, refused
	}
	by, client := decidedBy(ctx)
	s.logger.Infow("A person's press on what is collected for an agent was made at laye", "act", act, "to", did, "by", by, "client_named_itself", client, "through_connector", throughConnector(ctx))
	return s.layeShows(ctx, person, true)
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
type layeHeld struct {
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
func (s *QNTXServer) layeShows(ctx context.Context, person string, fresh bool) (*protocol.CollectedAll, *protocol.Refusal) {
	s.laye.mu.Lock()
	defer s.laye.mu.Unlock()
	if held, ok := s.laye.shown[person]; ok && !fresh && time.Since(held.at) < layeShowsFor {
		return proto.Clone(held.all).(*protocol.CollectedAll), nil
	}
	answered, refused := s.askLaye(ctx, collectedForPath, map[string]any{"person": person})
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
	if s.laye.shown == nil {
		s.laye.shown = map[string]layeShown{}
	}
	s.laye.shown[person] = layeShown{all: proto.Clone(all).(*protocol.CollectedAll), at: time.Now()}
	return all, nil
}

// 「[Opus 5.5] askLaye posts asked to laye at path, signed as the node, and answers what laye」
// 「[Opus 5.5] said; what laye refused is refused in laye's words.」
func (s *QNTXServer) askLaye(ctx context.Context, path string, asked map[string]any) ([]byte, *protocol.Refusal) {
	failed := func(err error) *protocol.Refusal { return &protocol.Refusal{Why: sigil.Failed, Says: err.Error()} }
	origin := s.layeOrigin()
	if refused := layeReachable(origin); refused != nil {
		return nil, failed(refused)
	}
	if s.authHandler == nil {
		return nil, failed(errors.New("this node has no key to sign as, so laye is not asked what is collected"))
	}
	// 「[Opus 5.5] A laye that said too many requests is not asked again until its wait is over:」
	// 「[Opus 5.5] each ask in it is refused, and asked, it waits longer.」
	if until := time.Unix(0, s.laye.quietUntil.Load()); time.Now().Before(until) {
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
		s.laye.quietUntil.Store(until.UnixNano())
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
