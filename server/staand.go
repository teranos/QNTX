package server

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/identity"
	"github.com/teranos/QNTX/ats/parser"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/internal/slug"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/namespaces"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

// A stand answers on /s/{market}/{slug} (ADR-035): a public pixel that records
// one untrusted arrival per hit and returns a 1×1 GIF, so an <img> carries it
// with no CORS, no preflight, no script. "stand" in the UI, staand in the code.
const staandPathPrefix = "/s/"

// The stand's definition is an attestation written into system: trusted config,
// not market data. The latest of created and deleted for a stand's key is the
// whole truth of whether it stands. Arrivals — untrusted public writes — land
// in the market the definition names, never in system or default.
const (
	staandCreated = "staand:created"
	staandDeleted = "staand:deleted"
	staandSource  = "staand"
)

// staandPrefix fixes the vocabulary a stand may write. Every arrival's predicate
// is this prefix plus an event the pixel side names in its snippet (ADR-035),
// the way gtag('event', name, …) names an event. A stand writes nothing outside
// it. A bare hit is a page view, and page_view is Google's name for it,
// mirrored rather than invented — a site that already fires gtag arrives here
// speaking the word it already speaks.
const (
	staandPrefix  = "staand:"
	staandEvent   = "e"
	staandPage    = "page"
	staandVisitor = "v"
	staandVisit   = "visit"
	staandRef     = "ref"
	staandView    = "page_view"
)

// The campaign five, under the names every tool and every ad platform already
// uses, so a link built for anything else arrives here already correct. They are
// fields rather than parameters for that reason (ADR-036).
var staandCampaign = []string{
	"utm_source",
	"utm_medium",
	"utm_campaign",
	"utm_content",
	"utm_term",
}

// What the referrer becomes once it is taken apart. Grouping by domain is the
// question people ask, and a whole URL answers it only after being split again
// every time it is asked.
const (
	staandRefDomain = "referrer_domain"
	staandRefPath   = "referrer_path"
)

// A stand's definition carries no attributes: its key (market/slug) is the
// subject, its creator is the actor, and its write-origin is inherited from the
// namespace's front door (ADR-032), not stored on the stand.

// staandSlugAttr carries the slug on every arrival, so arrivals attribute back
// to the stand that recorded them. It is reserved: a pixel-side query parameter
// of this name is dropped, never written, so attribution cannot be forged.
const staandSlugAttr = "staand"

// An arrival is a stranger's claim, so what it carries is capped rather than
// trusted.
const (
	maxStaandSubject        = 128
	maxStaandAttributes     = 8
	maxStaandAttributeKey   = 32
	maxStaandAttributeValue = 128
)

// The shortest thing the node will read as an id. Short enough that any minted
// value clears it, long enough that a word somebody typed does not.
const minStaandID = 8

// How much of a stand's life one read covers, and how many rows a breakdown
// answers with when the caller names no limit.
const (
	maxStaandRead    = 5000
	staandCountLimit = 100
)

// A 1×1 transparent GIF. Answering with an image is what lets an <img> carry
// the stand with no CORS, no preflight and no script.
var staandPixel = []byte{
	0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0x01, 0x00, 0x01, 0x00, 0x80, 0x00,
	0x00, 0x00, 0x00, 0x00, 0xff, 0xff, 0xff, 0x21, 0xf9, 0x04, 0x01, 0x00,
	0x00, 0x00, 0x00, 0x2c, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00,
	0x00, 0x02, 0x02, 0x44, 0x01, 0x00, 0x3b,
}

// staandMarket reports whether a namespace may hold a stand's arrivals. Never
// system or default: an arrival is an untrusted public write, and those two
// namespaces hold the node's own records — users, tokens, grants (ADR-026).
//
// The rule lives in server/namespaces, which is where the store is handed out,
// so a stand refused here is refused again at the door rather than only here.
func staandMarket(namespace string) bool {
	return namespaces.PublicMay(namespace)
}

// staandKey is a stand's identity in system: the market it feeds and its slug.
// The definition is stored under this, so /s/{market}/{slug} resolves to one
// definition and two markets may share a slug without colliding.
func staandKey(market, slug string) string {
	return market + "/" + slug
}

// staandDrop counts one arrival refused by the per-stand rate limit, so the
// market view can show recorded against rate-limited (ADR-035).
func (s *QNTXServer) staandDrop(key string) {
	v, _ := s.staandDrops.LoadOrStore(key, new(atomic.Int64))
	if c, ok := v.(*atomic.Int64); ok {
		c.Add(1)
	}
}

// staandDropCount reads how many arrivals a stand has had refused by its budget.
func (s *QNTXServer) staandDropCount(key string) int {
	if v, ok := s.staandDrops.Load(key); ok {
		if c, ok := v.(*atomic.Int64); ok {
			return int(c.Load())
		}
	}
	return 0
}

// staandEventCap is how many distinct events one stand may name in the Sentry
// dimension before the rest fold to "other". The pixel side names events, so
// this is what keeps a caller from inventing thousands of series.
const staandEventCap = 20

// staandEventSet is one stand's seen events, capped.
type staandEventSet struct {
	mu   sync.Mutex
	seen map[string]struct{}
}

func (e *staandEventSet) allow(event string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.seen[event]; ok {
		return event
	}
	if len(e.seen) >= staandEventCap {
		return "other"
	}
	e.seen[event] = struct{}{}
	return event
}

// staandEventDim bounds the event dimension for Sentry: a stand's first
// staandEventCap distinct events keep their name; past that, new ones fold into
// "other", so an invented event cannot explode the metric's cardinality.
func (s *QNTXServer) staandEventDim(key, event string) string {
	v, _ := s.staandEvents.LoadOrStore(key, &staandEventSet{seen: map[string]struct{}{}})
	set, ok := v.(*staandEventSet)
	if !ok {
		return "other"
	}
	return set.allow(event)
}

// HandleStaand answers GET /s/{market}/{slug}. The market is where arrivals land
// and the slug names the stand; together they resolve to the stand's defining
// system attestation, which says whether it stands and the door it is bound to.
func (s *QNTXServer) HandleStaand(w http.ResponseWriter, r *http.Request) {
	// The pixel goes out whatever happened: probing a stand teaches nothing.
	defer func() {
		w.Header().Set("Content-Type", "image/gif")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			if _, err := w.Write(staandPixel); err != nil {
				s.logger.Errorw("could not write the stand pixel", "error", err)
			}
		}
	}()

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return
	}

	rest, ok := strings.CutPrefix(r.URL.Path, staandPathPrefix)
	if !ok {
		return
	}
	market, slug, ok := strings.Cut(rest, "/")
	if !ok || market == "" || slug == "" || strings.Contains(slug, "/") {
		return
	}
	if !staandMarket(market) {
		s.logger.Infow("Stand arrival refused",
			"market", market, "slug", slug,
			"reason", "a stand market is never system or default")
		return
	}

	if !s.staandStands(market, slug) {
		s.logger.Infow("Stand arrival refused",
			"market", market, "slug", slug, "reason", "no stand stands here",
			"client", r.RemoteAddr)
		return
	}

	// A budget per stand, keyed by its address, so one busy stand cannot spend
	// another's and a flood spends only its own. The pixel still goes out; the
	// arrival is what a full bucket drops, and the drop is counted for the view.
	key := staandKey(market, slug)
	if s.rlStaand != nil && !s.rlStaand.allow(key) {
		s.staandDrop(key)
		s.logger.Infow("Stand arrival refused",
			"market", market, "slug", slug, "reason", "rate limit",
			"client", r.RemoteAddr)
		return
	}

	// The door: the write-origin is the namespace's front door (ADR-032). An
	// empty binding (no door) is open, and a missing Referer is allowed; only a
	// present host that does not match the door is refused.
	binding := s.namespaceDoorBinding(market)
	host := originHost(r.Referer())
	if !originAllowed(binding, host) {
		// Refused from localhost is the site's own dev copy: noise. Any other
		// host is someone else carrying the pixel, and that is said.
		if host != "localhost" {
			s.logger.Infow("Stand arrival refused",
				"market", market, "slug", slug, "reason", "origin not the namespace door",
				"door", binding, "host", host, "client", r.RemoteAddr)
		}
		return
	}

	// Everything the hit says, read once into the shape ADR-036 fixed.
	now := time.Now()
	arrival := staandArrival(r, market, slug, now)

	// The predicate is the stand vocabulary plus the event the pixel side named:
	// ?e=contact_click records staand:contact_click. No event is a page view.
	predicate := staandPredicate(arrival.Event)

	// The subject is the thing the hit is about — the page — so the attestation
	// reads aloud (CDR-010): "/deep-clean staand:page_view at golem.club by
	// staand:boutique". The visitor id is an attribute, never the subject.
	subject := arrival.Path

	store, err := s.held.WriteAsPublic(market)
	// "That's not an error, I disabled them, the node still bitches"
	// 「[Opus 5.5] A market ROOT switched off keeps no arrival, as ROOT chose; the node failed at nothing.」
	var off namespaces.Disabled
	if errors.As(err, &off) {
		s.logger.Debugw("Stand arrival not kept: its market is disabled", "market", market, "slug", slug)
		return
	}
	if err != nil {
		s.logger.Errorw("Stand arrival lost: its market is not served",
			"market", market, "slug", slug, "error", err)
		return
	}

	// The context is the page the pixel fired from. It names the site and the
	// page, and the store already says which market (ADR-026, ADR-035).
	context := r.Referer()
	if context == "" {
		context = "_"
	}

	// The slug rides on the arrival (reserved key) so activity can attribute it;
	// the visitor id rides as an attribute (v), there only to count, never the
	// subject (CDR-010).
	attrs := staandAttrs(arrival)

	// The actor is the stand, forced here so the store cannot sign the arrival as
	// whoever it is: the arrival is the stand's claim, recorded and untrusted.
	actor := staandPrefix + slug
	id, err := identity.GenerateASUIDWithRetry("AS", subject, predicate, "_", store.AttestationExists)
	if err != nil {
		s.logger.Errorw("Stand arrival lost: no ASID for it",
			"market", market, "slug", slug, "subject", subject, "error", err)
		return
	}
	as := &types.As{
		ID:         id,
		Subjects:   []string{subject},
		Predicates: []string{predicate},
		Contexts:   []string{context},
		Actors:     []string{actor},
		Source:     staandSource,
		Timestamp:  now,
		Attributes: attrs,
		CreatedAt:  now,
	}
	if err := store.CreateAttestation(as); err != nil {
		s.logger.Errorw("Stand arrival lost: the store did not take it",
			"market", market, "slug", slug, "subject", subject, "error", err)
		return
	}
	// Sentry gets the counter, sliced by stand and by event (ADR-035). The event
	// is caller-controlled, so it is bounded first: past a cap of distinct events
	// per stand, the rest fold to "other". The page stays out — unbounded, in the
	// element's fold instead.
	measure.Count(measure.StaandArrivals, 1,
		measure.String(measure.AttrStand, key),
		measure.String(measure.AttrEvent, s.staandEventDim(key, predicate)))
	// The arrival is the attestation above and the count; the line is for
	// whoever is at the machine.
	s.logger.Debugw("Stand arrival recorded",
		"market", market, "slug", slug, "subject", subject, "predicate", predicate)
}

// staandArrival reads a hit into the shape ADR-036 fixed. It is the one place
// the node decides what a request said, so what a stand can know is one struct
// to read rather than a handler to trace.
//
// The empty fields are the honest ones. Visit, the referrer split, the campaign
// five, browser, operating system, device, screen, geo and language have no
// source on this request yet; they are absent here, not hidden.
func staandArrival(r *http.Request, market, slug string, at time.Time) *protocol.Arrival {
	q := r.URL.Query()

	event := staandEventName(q.Get(staandEvent))
	if event == "" {
		// Google calls a bare hit page_view, so a bare hit here is page_view.
		// Borrowing the industry's word is not the node inventing one.
		event = staandView
	}

	domain, path := staandReferrer(q.Get(staandRef))

	return &protocol.Arrival{
		At:      at.Format(time.RFC3339Nano),
		Market:  market,
		Slug:    slug,
		Visitor: staandID(q.Get(staandVisitor)),
		Visit:   staandID(q.Get(staandVisit)),
		Path:    standPage(q.Get(staandPage)),
		Event:   event,

		ReferrerDomain: domain,
		ReferrerPath:   path,

		UtmSource:   staandBounded(q.Get(staandCampaign[0])),
		UtmMedium:   staandBounded(q.Get(staandCampaign[1])),
		UtmCampaign: staandBounded(q.Get(staandCampaign[2])),
		UtmContent:  staandBounded(q.Get(staandCampaign[3])),
		UtmTerm:     staandBounded(q.Get(staandCampaign[4])),

		Params: staandAttributes(q),
	}
}

// staandBounded is a stranger's value, kept only if it fits. Over the bound it
// is nothing rather than a truncated something: half an id identifies nobody,
// and half a campaign name is a campaign that was never run.
func staandBounded(v string) string {
	if len(v) > maxStaandAttributeValue {
		return ""
	}
	return v
}

// staandShared is what a site sends when it wanted an id and had none. A
// browser refusing storage cannot mint one, and the site that ships a fallback
// ships the same fallback to everybody.
var staandShared = []string{
	"anon",
	"anonymous",
	"none",
	"null",
	"undefined",
	"unknown",
	"0",
	"-",
}

// staandID is an id the node is willing to believe identifies one browser.
//
// A shared sentinel is refused rather than stored: every arrival carrying it
// folds into one visitor who never leaves and walks for months, and the node
// cannot tell that from a real person afterwards. Empty is honest; "anon" is a
// crowd wearing a name.
func staandID(v string) string {
	v = staandBounded(v)
	if v == "" {
		return ""
	}
	if slices.Contains(staandShared, strings.ToLower(v)) {
		return ""
	}
	// An id that cannot tell two browsers apart is not one. Anything a site
	// mints for this — a UUID, a hash, a random string — clears this easily.
	if len(v) < minStaandID {
		return ""
	}
	return v
}

// staandReferrer splits what the site says sent this person here. It is not the
// Referer header — on a pixel that names the page the img sits in, which is the
// site's own page and already the arrival's context.
func staandReferrer(raw string) (string, string) {
	if raw == "" || len(raw) > maxStaandAttributeValue {
		return "", ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", ""
	}
	return strings.ToLower(u.Hostname()), u.Path
}

// staandAttrs is what the record keeps beyond its subject, predicate, context
// and actor. Empty means nil: a field the hit did not carry is absent from the
// attestation rather than present and blank.
func staandAttrs(a *protocol.Arrival) map[string]any {
	out := make(map[string]any, len(a.Params)+8)
	for k, v := range a.Params {
		out[k] = v
	}
	// The slug rides on every arrival (reserved key) so activity can attribute
	// one back to the stand that recorded it.
	out[staandSlugAttr] = a.Slug

	keep := func(key, value string) {
		if value != "" {
			out[key] = value
		}
	}
	keep(staandVisitor, a.Visitor)
	keep(staandVisit, a.Visit)
	keep(staandRefDomain, a.ReferrerDomain)
	keep(staandRefPath, a.ReferrerPath)
	keep(staandCampaign[0], a.UtmSource)
	keep(staandCampaign[1], a.UtmMedium)
	keep(staandCampaign[2], a.UtmCampaign)
	keep(staandCampaign[3], a.UtmContent)
	keep(staandCampaign[4], a.UtmTerm)
	return out
}

// staandPredicate is the stand vocabulary plus the event, which staandArrival
// has already sanitised and defaulted. A stand writes nothing outside it.
func staandPredicate(event string) string {
	return staandPrefix + event
}

// staandEventName is the event the pixel side named, sanitised to the vocabulary
// tail: letters, digits and -_. only (so page_view, contact_click pass), capped.
// Empty when unusable.
func staandEventName(local string) string {
	if local == "" || len(local) > maxStaandSubject {
		return ""
	}
	for _, r := range local {
		alnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !alnum && r != '-' && r != '_' && r != '.' {
			return ""
		}
	}
	return local
}

// standPage is the page the hit is about — the arrival's subject (CDR-010). It is
// the caller's page path, trimmed, control-stripped and capped; empty falls back
// to "/". A stranger controls it, so it is bounded, not trusted.
func standPage(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) > maxStaandSubject {
		raw = raw[:maxStaandSubject]
	}
	var b strings.Builder
	for _, r := range raw {
		if r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "/"
	}
	return out
}

// attrString reads a string attribute, and the empty string when it is absent
// or not a string. The assertion's ok is read here, so no caller discards it.
func attrString(attrs map[string]any, key string) string {
	if v, ok := attrs[key].(string); ok {
		return v
	}
	return ""
}

// staandStands reports whether a stand stands. The definition is a system
// attestation; the latest of the stand's created and deleted lines is the whole
// truth. A create that nothing has deleted since is live.
func (s *QNTXServer) staandStands(market, slug string) bool {
	if !staandMarket(market) {
		return false
	}
	sys, err := s.held.Read(auth.NamespaceSystem)
	if err != nil {
		return false
	}
	key := staandKey(market, slug)
	// Query by the key alone and settle create against delete here: a store's
	// filter may AND several predicates rather than OR them, so asking for both
	// at once can match neither.
	found, err := sys.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Subjects: []string{key}, Limit: 200})
	if err != nil {
		return false
	}
	latest := latestDefinition(found)
	return latest != nil && slices.Contains(latest.Predicates, staandCreated)
}

// namespaceDoorBinding is the write-origin a stand inherits: the hosts of its
// namespace's front door (ADR-032). A namespace with no door binds nothing, so
// the stand is open. The door's origins are full URLs; the binding is their
// hosts, space-joined, which originAllowed matches an arrival's host against.
func (s *QNTXServer) namespaceDoorBinding(market string) string {
	if s.deps == nil || s.deps.cfg == nil {
		return ""
	}
	door, ok := s.deps.cfg.Auth.Door[slug.Of(market)]
	if !ok {
		return ""
	}
	hosts := make([]string, 0, len(door.Origins))
	for _, o := range door.Origins {
		if h := originHost(o); h != "" {
			hosts = append(hosts, h)
		}
	}
	return strings.Join(hosts, " ")
}

// latestDefinition is the newest created-or-deleted line among some, or nil.
func latestDefinition(found []*types.As) *types.As {
	var latest *types.As
	for _, as := range found {
		if !slices.Contains(as.Predicates, staandCreated) && !slices.Contains(as.Predicates, staandDeleted) {
			continue
		}
		if latest == nil || as.Timestamp.After(latest.Timestamp) {
			latest = as
		}
	}
	return latest
}

// originHost is the host a Referer names, lowercased, or the empty string when
// there is none or it does not parse. It is what the door binding is checked
// against.
func originHost(referer string) string {
	if referer == "" {
		return ""
	}
	u, err := url.Parse(referer)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// originAllowed reports whether an arrival from host may write to a stand bound
// to origin. Empty binding is open; a present host must equal a bound host or be
// its subdomain; a missing host (no Referer) is allowed (ADR-035) — refusing it
// would shut out PDFs and other clients that carry no origin.
func originAllowed(origin, host string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return true
	}
	if host == "" {
		return true
	}
	for _, bound := range strings.Fields(origin) {
		bound = strings.ToLower(bound)
		if host == bound || strings.HasSuffix(host, "."+bound) {
			return true
		}
	}
	return false
}

// seenOf is each name and when it was seen, the most recently seen first, the
// first limit of them. Last seen and not most seen: a name that has not been
// seen since last spring does not lead a list because it was seen often then.
func seenOf(m map[string][]time.Time, limit int) []*protocol.StaandSeen {
	type named struct {
		name string
		at   []time.Time
		last time.Time
	}
	all := make([]named, 0, len(m))
	for name, at := range m {
		n := named{name: name, at: at}
		for _, t := range at {
			if t.After(n.last) {
				n.last = t
			}
		}
		all = append(all, n)
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].last.Equal(all[j].last) {
			return all[i].last.After(all[j].last)
		}
		return all[i].name < all[j].name
	})
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	out := make([]*protocol.StaandSeen, 0, len(all))
	for _, n := range all {
		seen := make([]float64, 0, len(n.at))
		for _, t := range n.at {
			seen = append(seen, float64(t.UnixMilli()))
		}
		out = append(out, &protocol.StaandSeen{Name: n.name, Seen: seen})
	}
	return out
}

// staandStep is one arrival read as a step, as it is read: what is answered is
// protocol.StaandStep.
//
// when is the time itself and never leaves; At is what the view reads. Sorting
// the formatted string instead looks right and is not: Format writes whatever
// offset the store's time carries, so a tree of Z and +02:00 stamps orders by
// the digits of the hour and puts the walk in an order nobody walked.
type staandStep struct {
	At    string
	Page  string
	Event string

	when time.Time
}

// walksOf turns the per-visitor steps into walks, most recently seen first, so
// whoever was here last is read first. Every walk, every step: what a stand
// recorded is what the view is given.
func walksOf(m map[string][]staandStep) []*protocol.StaandWalk {
	type walk struct {
		who   string
		steps []staandStep
	}
	walks := make([]walk, 0, len(m))
	for who, steps := range m {
		walks = append(walks, walk{who: who, steps: steps})
	}
	sort.Slice(walks, func(i, j int) bool {
		a, b := walks[i].steps, walks[j].steps
		if len(a) == 0 || len(b) == 0 {
			return len(a) > len(b)
		}
		last, other := a[len(a)-1].when, b[len(b)-1].when
		if !last.Equal(other) {
			return last.After(other)
		}
		return walks[i].who < walks[j].who
	})
	out := make([]*protocol.StaandWalk, 0, len(walks))
	for _, w := range walks {
		steps := make([]*protocol.StaandStep, 0, len(w.steps))
		for _, step := range w.steps {
			steps = append(steps, &protocol.StaandStep{At: step.At, Page: step.Page, Event: step.Event})
		}
		out = append(out, &protocol.StaandWalk{Who: w.who, Steps: steps})
	}
	return out
}

// topCounts turns a count map into a list, most first, ties by name, capped.
func topCounts(m map[string]int, limit int) []*protocol.StaandCount {
	out := make([]*protocol.StaandCount, 0, len(m))
	for name, c := range m {
		out = append(out, &protocol.StaandCount{Name: name, Count: uint32(c)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].GetCount() != out[j].GetCount() {
			return out[i].GetCount() > out[j].GetCount()
		}
		return out[i].GetName() < out[j].GetName()
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// The functions below answer the staands signum (staand_sigils.go). Each is
// handed who is asking and what they sent, and gives back the answer or a
// refusal (ADR-039). What is required and what a param takes is the sigil's to
// refuse, before any of these is asked.

// "it doesn thave access to it's ow staand pixel yet"
//
// 「[Opus 5.6] seesStaandsOf is whether who asks reads the stands of a market: one they may act in, or any」
// 「[Opus 5.6] when they see system, where every stand is defined. A sigil asked with no request is asked by」
// 「[Opus 5.6] the node itself; a request nobody was admitted on sees none.」
func seesStaandsOf(ctx context.Context, market string) bool {
	admitted, gated := auth.AdmissionFrom(ctx)
	if !gated {
		return sigil.Caller(ctx) == nil
	}
	return admitted.MaySeeSystem() || admitted.MayActIn(market)
}

// 「[Opus 5.6] staandsList is every stand across the markets the caller sees, with what arrived at each.」
func (s *QNTXServer) staandsList(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	// The window the activity covers, in AX's own words. Naming none is a
	// stand's whole life, which is what this answered before it could be asked.
	since, until, refusal := staandRange(sent)
	if refusal != nil {
		return nil, refusal
	}
	live, err := s.liveStaands(since, until, func(market string) bool { return seesStaandsOf(ctx, market) })
	if err != nil {
		s.logger.Errorw("could not list the stands", "error", err)
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("cannot-list-the-stands", "error", err.Error())}
	}
	return &protocol.Staands{Staands: live}, nil
}

// staandsCreate writes the defining attestation for a new stand into system.
// The namespace it feeds is named and is never system or default. The
// definition carries no attributes: the write-origin is the namespace's door.
func (s *QNTXServer) staandsCreate(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	market, slug := sent["market"], sent["slug"]
	if !staandMarket(market) {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "market",
			Says: governance.Say("a-stand-namespace-is-never-system-or")}
	}
	if strings.Contains(slug, "/") {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "slug",
			Says: governance.Say("a-stand-needs-a-slug-with-no")}
	}
	if err := s.writeStaandDef(ctx, market, slug, staandCreated, nil); err != nil {
		s.logger.Errorw("could not create a stand", "market", market, "slug", slug, "error", err)
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("could-not-create-the-stand-in", "market", market, "error", err.Error())}
	}
	return &protocol.StaandCreated{Slug: slug, Url: staandPathPrefix + market + "/" + slug}, nil
}

// staandsTakeDown supersedes a stand with a deleted line, so its pixel stops
// recording. Both lines stay (ADR-026).
func (s *QNTXServer) staandsTakeDown(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	market, slug := sent["market"], sent["slug"]
	if !staandMarket(market) {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "market",
			Says: governance.Say("a-stand-market-is-never-system-or")}
	}
	if err := s.writeStaandDef(ctx, market, slug, staandDeleted, nil); err != nil {
		s.logger.Errorw("could not remove a stand", "market", market, "slug", slug, "error", err)
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("could-not-remove-the-stand-in", "market", market, "error", err.Error())}
	}
	return &protocol.StaandTakenDown{Slug: slug, Status: "removed"}, nil
}

// writeStaandDef writes a created or deleted line for a stand into system,
// attributed to the identity that asked. The subject is the stand's key, so
// /s/{market}/{slug} resolves to it.
//
// A definition is trusted config rather than an arrival, so it is one of the
// lines the node keeps about itself and lands in system, never in the market
// its arrivals go to.
func (s *QNTXServer) writeStaandDef(ctx context.Context, market, slug, predicate string, attrs map[string]any) error {
	sys, err := s.held.WriteWhatTheNodeKnowsOfItself()
	if err != nil {
		return err
	}
	actor := "root"
	if admitted, ok := auth.AdmissionFrom(ctx); ok && admitted.Identity != "" {
		actor = admitted.Identity
	}
	key := staandKey(market, slug)
	id, err := identity.GenerateASUIDWithRetry("AS", key, predicate, auth.NamespaceSystem, sys.AttestationExists)
	if err != nil {
		return err
	}
	now := time.Now()
	return sys.CreateAttestation(&types.As{
		ID:         id,
		Subjects:   []string{key},
		Predicates: []string{predicate},
		Contexts:   []string{auth.NamespaceSystem},
		Actors:     []string{actor},
		Source:     staandSource,
		Timestamp:  now,
		Attributes: attrs,
		CreatedAt:  now,
	})
}

// 「[Opus 5.6] liveStaands is every stand that stands now, across the markets sees says. The」
// definitions are read from system, the latest line per stand decides, and a
// stand whose latest is a delete is left out. Each live stand is then filled
// with the activity read from the market it feeds.
func (s *QNTXServer) liveStaands(since, until types.TimeBound, sees func(market string) bool) ([]*protocol.Staand, error) {
	sys, err := s.held.Read(auth.NamespaceSystem)
	if err != nil {
		return nil, err
	}

	// Two single-predicate queries rather than one naming both, because a store
	// may AND the predicates of a filter rather than OR them.
	created, err := sys.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Predicates: []string{staandCreated}, Limit: 1000})
	if err != nil {
		return nil, err
	}
	deleted, err := sys.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Predicates: []string{staandDeleted}, Limit: 1000})
	if err != nil {
		return nil, err
	}

	latest := map[string]*types.As{}
	keep := func(as *types.As) {
		if len(as.Subjects) == 0 {
			return
		}
		key := as.Subjects[0]
		if cur, seen := latest[key]; !seen || as.Timestamp.After(cur.Timestamp) {
			latest[key] = as
		}
	}
	for _, as := range created {
		keep(as)
	}
	for _, as := range deleted {
		keep(as)
	}

	// Activity is read from each market once, not once per stand.
	activity := map[string]map[string]*staandTally{}

	var live []*protocol.Staand
	for key, as := range latest {
		if !slices.Contains(as.Predicates, staandCreated) {
			continue
		}
		market, slug, ok := strings.Cut(key, "/")
		if !ok || !staandMarket(market) || !sees(market) {
			continue
		}
		creator := ""
		if len(as.Actors) > 0 {
			creator = as.Actors[0]
		}
		info := &protocol.Staand{
			Slug:    slug,
			Market:  market,
			Url:     staandPathPrefix + market + "/" + slug,
			Origin:  s.namespaceDoorBinding(market),
			Creator: creator,
			DefId:   as.ID,
			Created: as.Timestamp.Format(time.RFC3339),
			Sites:   []string{},
			Dropped: uint32(s.staandDropCount(key)),
			Events:  []*protocol.StaandSeen{},
			Pages:   []*protocol.StaandSeen{},
			Walks:   []*protocol.StaandWalk{},
		}
		if _, done := activity[market]; !done {
			activity[market] = s.staandActivity(market, since, until)
		}
		if t, seen := activity[market][slug]; seen {
			info.Arrivals = uint32(t.count)
			info.Visitors = uint32(len(t.visitors))
			info.Sites = t.sites()
			info.Events = seenOf(t.events, 20)
			info.Pages = seenOf(t.pages, 10)
			info.Walks = walksOf(t.walks)
			if !t.last.IsZero() {
				info.LastSeen = t.last.Format(time.RFC3339)
			}
		}
		live = append(live, info)
	}
	sort.Slice(live, func(i, j int) bool {
		if live[i].GetMarket() != live[j].GetMarket() {
			return live[i].GetMarket() < live[j].GetMarket()
		}
		return live[i].GetSlug() < live[j].GetSlug()
	})
	return live, nil
}

// staandDimension is what a breakdown groups by. Umami calls this `type` and
// its list is its own column names; ours are an arrival's fields (ADR-036), so
// nothing translates between what a stand records and what may be asked of it.
const (
	dimPage     = "page"
	dimEvent    = "event"
	dimSite     = "site"
	dimReferrer = "referrer"
	dimVisitor  = "visitor"
	dimVisit    = "visit"
)

// staandDimensionOf reads one arrival's value for a dimension, or the empty
// string when that arrival does not carry it. An arrival missing the dimension
// is not a row: it is a hit that did not answer this question.
func staandDimensionOf(as *types.As, dim string) string {
	switch dim {
	case dimPage:
		if len(as.Subjects) > 0 {
			return as.Subjects[0]
		}
		return ""
	case dimEvent:
		if len(as.Predicates) > 0 {
			return as.Predicates[0]
		}
		return ""
	case dimSite:
		if len(as.Contexts) > 0 {
			return originHost(as.Contexts[0])
		}
		return ""
	case dimReferrer:
		return attrString(as.Attributes, staandRefDomain)
	case dimVisitor:
		return attrString(as.Attributes, staandVisitor)
	case dimVisit:
		return attrString(as.Attributes, staandVisit)
	}
	// The campaign five answer under their own names, the ones every tool uses.
	if slices.Contains(staandCampaign, dim) {
		return attrString(as.Attributes, dim)
	}
	return ""
}

// staandKnownDimension reports whether a dimension is one a stand can answer.
// An unknown one is refused rather than answered with nothing, so a caller's
// typo does not read as a stand that saw no traffic.
func staandKnownDimension(dim string) bool {
	return slices.Contains(staandDimensions(), dim)
}

// staandDimensions is every dimension a stand answers by. The one list: what a
// breakdown accepts and what its sigil says it takes are both read from here.
func staandDimensions() []string {
	return append([]string{dimPage, dimEvent, dimSite, dimReferrer, dimVisitor, dimVisit}, staandCampaign...)
}

// staandRange is the window a read covers, in AX's own words: since and until
// take `yesterday`, `last monday` or an ISO stamp alike (ADR-036). Absent is
// unbounded, which is what a stand's whole life is.
func staandRange(sent sigil.Sent) (types.TimeBound, types.TimeBound, *protocol.Refusal) {
	since, until := types.Unbounded(), types.Unbounded()
	if v := sent["since"]; v != "" {
		t, err := parser.ParseTemporalExpression(v)
		if err != nil {
			return types.TimeBound{}, types.TimeBound{}, &protocol.Refusal{Why: sigil.Invalid, Param: "since",
				Says: errors.Wrapf(err, "since %q is not a time", v).Error()}
		}
		since = types.BoundAt(*t)
	}
	if v := sent["until"]; v != "" {
		t, err := parser.ParseTemporalExpression(v)
		if err != nil {
			return types.TimeBound{}, types.TimeBound{}, &protocol.Refusal{Why: sigil.Invalid, Param: "until",
				Says: errors.Wrapf(err, "until %q is not a time", v).Error()}
		}
		until = types.BoundAt(*t)
	}
	return since, until, nil
}

// staandsMetrics is one stand's arrivals grouped by one dimension, most first.
// One sigil taking a dimension rather than a sigil per question. That market,
// slug and type were sent, and that type is one a stand answers by, is the
// sigil's to refuse before this is asked.
func (s *QNTXServer) staandsMetrics(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	market, slug, dim := sent["market"], sent["slug"], sent["type"]
	since, until, refusal := staandRange(sent)
	if refusal != nil {
		return nil, refusal
	}
	// That limit is a count is the sigil's to refuse (sigil.Count), so what
	// arrives here reads.
	limit := staandCountLimit
	if v := sent["limit"]; v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}

	arrivals, refusal := s.staandArrivals(ctx, "a breakdown", market, slug, since, until)
	if refusal != nil {
		return nil, refusal
	}

	// A campaign is counted by the pages it brought, as Umami counts it
	// (getUTM: eventType pageView): a click on the page it landed on is not
	// another arrival from the campaign.
	viewsOnly := slices.Contains(staandCampaign, dim)

	counts := map[string]int{}
	for _, as := range arrivals {
		if attrString(as.Attributes, staandSlugAttr) != slug {
			continue
		}
		if viewsOnly && staandDimensionOf(as, dimEvent) != staandPredicate(staandView) {
			continue
		}
		if v := staandDimensionOf(as, dim); v != "" {
			counts[v]++
		}
	}
	return &protocol.StaandMetrics{Market: market, Slug: slug, Type: string(dim), Counts: topCounts(counts, limit)}, nil
}

// staandArrivals is what arrived in one market inside a window, read for the
// three sigils that read one stand. A market the node does not serve is not
// found, and a store that does not answer is the node's own failure: what went
// wrong goes to the log with what was being read, and the caller is told only
// that it did.
//
// 「[Opus 5.6] A market the caller does not see is said as one not served.」
func (s *QNTXServer) staandArrivals(ctx context.Context, reading, market, slug string, since, until types.TimeBound) ([]*types.As, *protocol.Refusal) {
	if !seesStaandsOf(ctx, market) {
		return nil, noMarket(market)
	}
	store, err := s.held.Read(market)
	if err != nil {
		s.logger.Errorw("could not open a market for "+reading,
			"market", market, "slug", slug, "error", err)
		return nil, noMarket(market)
	}
	arrivals, err := store.GetAttestations(ats.AttestationFilter{
		Source:    staandSource,
		TimeStart: since,
		TimeEnd:   until,
		Limit:     maxStaandRead,
	})
	if err != nil {
		s.logger.Errorw("could not read arrivals for "+reading,
			"market", market, "slug", slug, "error", err)
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-store-did-not-answer", "error", err.Error())}
	}
	return arrivals, nil
}

// 「[Opus 5.6] noMarket is a market that is not there for who asks.」
func noMarket(market string) *protocol.Refusal {
	return &protocol.Refusal{Why: sigil.NotFound, Param: "market",
		Says: governance.Say("no-market-is-served-here", "market", market)}
}

// staandVisits derives one sitting per visit id. Nothing writes a Visit — the
// arrivals stay the record and this is a projection over them, the same way
// Plausible maintains sessions as a view over its event table (ADR-036).
//
// An arrival carrying no visit id belongs to no visit. Falling back to the
// visitor would turn a person's whole life into one sitting and call it a
// measurement, which is worse than answering with nothing.
func staandVisits(arrivals []*types.As, market, slug string) []*protocol.Visit {
	grouped := map[string][]*types.As{}
	for _, as := range arrivals {
		if attrString(as.Attributes, staandSlugAttr) != slug {
			continue
		}
		if id := attrString(as.Attributes, staandVisit); id != "" {
			grouped[id] = append(grouped[id], as)
		}
	}

	// Ordered on the instant, never on the formatted stamp: for an hour each
	// October two offsets are live at once and the text sorts backwards.
	type sitting struct {
		began time.Time
		visit *protocol.Visit
	}
	sittings := make([]sitting, 0, len(grouped))

	for id, steps := range grouped {
		sort.Slice(steps, func(i, j int) bool { return steps[i].Timestamp.Before(steps[j].Timestamp) })
		first, last := steps[0], steps[len(steps)-1]

		views := 0
		for _, as := range steps {
			if len(as.Predicates) > 0 && as.Predicates[0] == staandPrefix+staandView {
				views++
			}
		}
		sittings = append(sittings, sitting{began: first.Timestamp, visit: &protocol.Visit{
			Visit:           id,
			Visitor:         attrString(first.Attributes, staandVisitor),
			Market:          market,
			Slug:            slug,
			Started:         first.Timestamp.Format(time.RFC3339),
			Ended:           last.Timestamp.Format(time.RFC3339),
			DurationSeconds: uint32(last.Timestamp.Sub(first.Timestamp).Seconds()),
			EntryPath:       subjectOf(first),
			ExitPath:        subjectOf(last),
			Views:           uint32(views),
			Events:          uint32(len(steps)),
			// One arrival and gone, and that arrival a page view. A convention
			// rather than a measurement — Umami counts a sitting bounced when it
			// holds one hit and no custom event.
			Bounce: len(steps) == 1 && views == 1,
		}})
	}

	// Most recent first: a sitting is asked about while it is still recent.
	sort.Slice(sittings, func(i, j int) bool { return sittings[j].began.Before(sittings[i].began) })
	out := make([]*protocol.Visit, 0, len(sittings))
	for _, s := range sittings {
		out = append(out, s.visit)
	}
	return out
}

// walkKey is what one walk is drawn per. The visit when the arrival carries
// one, the visitor when it does not, and nothing when it carries neither.
//
// Falling back is the honest reading of an old arrival: it was recorded before
// anything sent a visit id, and one line for that browser is all the record
// supports. Every arrival from a snippet that sends `visit` splits properly.
func walkKey(as *types.As, visitor string) string {
	if visit := attrString(as.Attributes, staandVisit); visit != "" {
		return visit
	}
	return visitor
}

// subjectOf is the page an arrival is about, or empty when it names none.
func subjectOf(as *types.As) string {
	if len(as.Subjects) > 0 {
		return as.Subjects[0]
	}
	return ""
}

// staandActivityCap is how many rows one activity read answers with. Umami's
// session activity stops at 500 and so does this.
const staandActivityCap = 500

// staandsActivity is what happened, in order, as rows. Naming a visit is one
// sitting; naming a visitor is that person; naming neither is the stand.
func (s *QNTXServer) staandsActivity(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	market, slug := sent["market"], sent["slug"]
	since, until, refusal := staandRange(sent)
	if refusal != nil {
		return nil, refusal
	}
	wantVisit, wantVisitor := sent["visit"], sent["visitor"]

	arrivals, refusal := s.staandArrivals(ctx, "activity", market, slug, since, until)
	if refusal != nil {
		return nil, refusal
	}

	kept := make([]*types.As, 0, len(arrivals))
	for _, as := range arrivals {
		if attrString(as.Attributes, staandSlugAttr) != slug {
			continue
		}
		if wantVisit != "" && attrString(as.Attributes, staandVisit) != wantVisit {
			continue
		}
		if wantVisitor != "" && attrString(as.Attributes, staandVisitor) != wantVisitor {
			continue
		}
		kept = append(kept, as)
	}
	// Newest first, on the instant rather than the stamp, the way Umami orders
	// a session's activity.
	sort.Slice(kept, func(i, j int) bool { return kept[j].Timestamp.Before(kept[i].Timestamp) })
	if len(kept) > staandActivityCap {
		kept = kept[:staandActivityCap]
	}

	rows := make([]*protocol.StaandActivityRow, 0, len(kept))
	for _, as := range kept {
		event := ""
		if len(as.Predicates) > 0 {
			event = as.Predicates[0]
		}
		rows = append(rows, &protocol.StaandActivityRow{
			At:             as.Timestamp.Format(time.RFC3339),
			Visit:          attrString(as.Attributes, staandVisit),
			Visitor:        attrString(as.Attributes, staandVisitor),
			Path:           subjectOf(as),
			ReferrerDomain: attrString(as.Attributes, staandRefDomain),
			Event:          event,
		})
	}
	return &protocol.StaandActivity{Market: market, Slug: slug, Activity: rows}, nil
}

// staandsVisits is one stand's sittings, derived. Entry, exit, duration and
// bounce are computed here every time and stored nowhere, because a visit is a
// projection (ADR-036).
func (s *QNTXServer) staandsVisits(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	market, slug := sent["market"], sent["slug"]
	since, until, refusal := staandRange(sent)
	if refusal != nil {
		return nil, refusal
	}
	arrivals, refusal := s.staandArrivals(ctx, "visits", market, slug, since, until)
	if refusal != nil {
		return nil, refusal
	}
	return &protocol.StaandVisits{Market: market, Slug: slug, Visits: staandVisits(arrivals, market, slug)}, nil
}

// staandTally is one stand's arrivals folded down: how many, when the last one
// landed, and the distinct sites they came from.
//
// walks is the fold that keeps its shape. A stand stands and a person walks
// past it, so the counts say how much arrived and the walks say what happened.
// Every other field here answers "how many"; this one answers "in what order".
type staandTally struct {
	count    int
	last     time.Time
	hosts    map[string]struct{}
	events   map[string][]time.Time
	pages    map[string][]time.Time
	visitors map[string]struct{}
	walks    map[string][]staandStep
}

// sites is the distinct hosts arrivals came from, sorted. A stand bound to a
// door still shows here what actually reported, so the door and the reality are
// both visible.
func (t *staandTally) sites() []string {
	out := make([]string, 0, len(t.hosts))
	for h := range t.hosts {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

// staandActivity folds a market's arrivals down per slug. Arrivals carry the
// slug on a reserved attribute (staandSlugAttr) and their source is the stand;
// definitions live in system, so nothing here is a definition. The context is
// the page URL, so its host is the site that reported.
func (s *QNTXServer) staandActivity(market string, since, until types.TimeBound) map[string]*staandTally {
	tally := map[string]*staandTally{}
	store, err := s.held.Read(market)
	var off namespaces.Disabled
	if errors.As(err, &off) {
		// 「[Opus 5.5] A disabled market has no activity to read; that is its state, not a failure.」
		return tally
	}
	if err != nil {
		s.logger.Errorw("could not open a market for activity", "market", market, "error", err)
		return tally
	}
	arrivals, err := store.GetAttestations(ats.AttestationFilter{
		Source:    staandSource,
		TimeStart: since,
		TimeEnd:   until,
		Limit:     maxStaandRead,
	})
	if err != nil {
		s.logger.Errorw("could not read stand arrivals for activity", "market", market, "error", err)
		return tally
	}
	for _, as := range arrivals {
		slug := attrString(as.Attributes, staandSlugAttr)
		if slug == "" {
			continue
		}
		t, seen := tally[slug]
		if !seen {
			t = &staandTally{hosts: map[string]struct{}{}, events: map[string][]time.Time{}, pages: map[string][]time.Time{}, visitors: map[string]struct{}{}, walks: map[string][]staandStep{}}
			tally[slug] = t
		}
		t.count++
		if len(as.Predicates) > 0 {
			t.events[as.Predicates[0]] = append(t.events[as.Predicates[0]], as.Timestamp)
		}
		if len(as.Subjects) > 0 {
			t.pages[as.Subjects[0]] = append(t.pages[as.Subjects[0]], as.Timestamp)
		}
		visitor := attrString(as.Attributes, staandVisitor)
		if visitor != "" {
			t.visitors[visitor] = struct{}{}
		}
		// A walk is one sitting, so it is keyed by the visit when the arrival
		// carries one. Keyed by the visitor it is a lifetime: somebody who came
		// back six times over two days drew one line twenty-five hours long.
		if key := walkKey(as, visitor); key != "" {
			step := staandStep{At: as.Timestamp.Format(time.RFC3339), when: as.Timestamp}
			if len(as.Subjects) > 0 {
				step.Page = as.Subjects[0]
			}
			if len(as.Predicates) > 0 {
				step.Event = as.Predicates[0]
			}
			t.walks[key] = append(t.walks[key], step)
		}
		if as.Timestamp.After(t.last) {
			t.last = as.Timestamp
		}
		if len(as.Contexts) > 0 {
			if host := originHost(as.Contexts[0]); host != "" {
				t.hosts[host] = struct{}{}
			}
		}
	}

	for _, t := range tally {
		for _, steps := range t.walks {
			orderSteps(steps)
		}
	}
	return tally
}

// orderSteps puts one walk in the order it was walked. The store returns
// arrivals in its own order, so this is what makes the steps a path rather
// than a set.
//
// On the instant, never on the formatted stamp. For an hour each October two
// offsets are live at once, and 02:15+01:00 comes after 02:30+02:00 while
// sorting before it as text — the walk would read backwards exactly once a
// year, which is worse than reading backwards always.
func orderSteps(steps []staandStep) {
	sort.Slice(steps, func(i, j int) bool { return steps[i].when.Before(steps[j].when) })
}

// staandAttributes is what survives of the query string: every parameter but the
// event, the page, the visitor id and the reserved slug key, capped in count and
// size. Arrivals past the cap lose their tail rather than the whole arrival,
// which is the fact being recorded.
// staandReserved reports whether a query key is the stand's own. Reserved keys
// have a field on the arrival, so keeping them in params too would record the
// same fact twice under two names.
func staandReserved(key string) bool {
	switch key {
	case staandEvent, staandPage, staandVisitor, staandVisit, staandRef, staandSlugAttr:
		return true
	}
	return slices.Contains(staandCampaign, key)
}

func staandAttributes(params map[string][]string) map[string]string {
	out := make(map[string]string)
	for key, values := range params {
		if staandReserved(key) || len(values) == 0 {
			continue
		}
		if len(out) >= maxStaandAttributes {
			break
		}
		if len(key) > maxStaandAttributeKey || len(values[0]) > maxStaandAttributeValue {
			continue
		}
		out[key] = values[0]
	}
	return out
}
