package server

// "if it doesnt, we need to make it do it"

// 「[Opus 5.5] The App's webhook points at one node. A forward is ROOT's line that this node」
// 「[Opus 5.5] hands every delivery it verified to another node, untouched, as a job: written」
// 「[Opus 5.5] before the delivery is handled, kept when the far node did not answer, and」
// 「[Opus 5.5] queued again by a sweep (ADR-056).」

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/pulse/async"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
	"golang.org/x/time/rate"
)

const (
	githubForwardLine  = "forward:"
	forwardHandlerName = "github.forward"
	// 「[Opus 5.5] forwardUnanswered is on the error of a forward the far node never answered.」
	forwardUnanswered = "the far node did not answer"
	// 「[Opus 5.5] forwardWait is how long the far node has: it handles the delivery before it answers.」
	forwardWait = 2 * time.Minute
	// 「[Opus 5.5] forwardSweepEvery is how often the forwards waiting are passed over.」
	forwardSweepEvery = time.Minute
	// "but you need to realise L is my laptop, so its expected to go down sometimes"
	//
	// 「[Opus 5.5] forwardsPerSecond is how fast forwards go to one far node. l limits one」
	// 「[Opus 5.5] caller to 10 a second with a burst of 20; q released its whole backlog at」
	// 「[Opus 5.5] once when l answered again, and l refused it with 429.」
	forwardsPerSecond = 5
	// 「[Opus 5.5] forwardsResent is how many forwards one pass sends a far node that」
	// 「[Opus 5.5] answers: a minute of them at forwardsPerSecond.」
	forwardsResent = forwardsPerSecond * 60
	// "unresponsive far node needs to be more ok with how QNTX works"
	//
	// 「[Fable 5.1] forwardKeptFor is how long a queued forward waits for the far node. On q」
	// 「[Fable 5.1] 12,915 forwards sat queued since 2026-10-01, starved by newest-first」
	// 「[Fable 5.1] dequeue, and would have been replayed onto the far node all at once had」
	// 「[Fable 5.1] it ever reached them. Past this they are dropped, and the drop is said.」
	forwardKeptFor = 24 * time.Hour
	// 「[Fable 5.1] forwardsDroppedPerPass is how many one statement cancels.」
	forwardsDroppedPerPass = 1000
	// "but we dont need ot keep them forever"
	//
	// 「[Opus 5.5] forwardRemembered is how long a settled forward's row, without its body,」
	// 「[Opus 5.5] refuses a redelivery: GitHub redelivers only what it sent within three days.」
	forwardRemembered = 3 * 24 * time.Hour
	// 「[Opus 5.5] A forward waits, then is delivered, refused by the far node's own answer,」
	// 「[Opus 5.5] or dropped at forwardKeptFor.」
	forwardWaiting      = "waiting"
	forwardDelivered    = "delivered"
	forwardRefused      = "refused"
	forwardDroppedState = "dropped"
	// 「[Fable 5.1] forwardDropped is the error on a forward dropped at its horizon.」
	forwardDropped = "the far node did not take it within 24h, dropped"
)

// 「[Opus 5.5] GitHubForward is a node this node hands the App's deliveries to.」
type GitHubForward struct {
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

// 「[Opus 5.5] Forwards are the forwards turned on, the newest line per URL.」
func (r NodeRecords) Forwards() ([]GitHubForward, error) {
	newest, err := r.newest(githubSubject)
	if err != nil {
		return nil, err
	}
	forwards := []GitHubForward{}
	for line, as := range newest {
		if !strings.HasPrefix(line, githubForwardLine) {
			continue
		}
		if on, _ := as.Attributes["enabled"].(bool); on {
			forwards = append(forwards, GitHubForward{URL: strings.TrimPrefix(line, githubForwardLine), Enabled: true})
		}
	}
	slices.SortFunc(forwards, func(a, b GitHubForward) int { return strings.Compare(a.URL, b.URL) })
	return forwards, nil
}

// 「[Opus 5.5] SetForward writes one forward whole.」
func (r NodeRecords) SetForward(actor string, f GitHubForward) error {
	return r.nodeRecord(actor, githubSubject, githubForwardLine+f.URL, "_", map[string]any{"url": f.URL, "enabled": f.Enabled})
}

// 「[Opus 5.5] forwardURL is whether raw names somewhere a delivery can be posted.」
func forwardURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.Wrapf(err, "%q is not a URL", raw)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.Newf("%q is not an http or https URL with a host", raw)
	}
	return nil
}

// 「[Opus 5.5] forwardPayload is one delivery as GitHub signed it, and where it goes.」
type forwardPayload struct {
	URL       string `json:"url"`
	Event     string `json:"event"`
	Delivery  string `json:"delivery"`
	Signature string `json:"signature"`
	Body      []byte `json:"body"`
}

// 「[Opus 5.5] forward has the delivery wait for every node forwarded to. What goes wrong」
// 「[Opus 5.5] here is said in the log and is not this node's answer to GitHub.」
func (g *gitHub) forward(event, delivery, signature string, body []byte) {
	logger := g.host.log().Named("forward")
	forwards, err := g.host.nodeRecords().Forwards()
	if err != nil {
		logger.Errorw("A delivery arrived and the forwards were not read", "event", event, "delivery", delivery, "error", err)
		return
	}
	for _, f := range forwards {
		err := g.host.waitForward(forwardPayload{URL: f.URL, Event: event, Delivery: delivery, Signature: signature, Body: body})
		if errors.Is(err, errForwardQueued) {
			logger.Debugw("A delivery was already queued for the node it is forwarded to", "url", f.URL, "event", event, "delivery", delivery, "error", err)
			continue
		}
		if err != nil {
			logger.Errorw("A delivery was not queued for the node it is forwarded to", "url", f.URL, "event", event, "delivery", delivery, "error", err)
		}
	}
}

// 「[Opus 5.5] waitForward has one forward wait for its node.」
func (s *QNTXServer) waitForward(p forwardPayload) error {
	return s.forwarder().wait(p, time.Now())
}

// 「[Opus 5.5] errForwardQueued is a forward that waits already: the delivery is queued for that node.」
var errForwardQueued = errors.New("the delivery is queued for that node already")

// 「[Opus 5.5] errNotTaken is a forward the far node did not take: it waits on.」
var errNotTaken = errors.New(forwardUnanswered)

// "another FUCK is how we abuse the sentry error budget, i dont think all 1900 of them are truly separate ones if you get me"
// 「[Opus 5.5] A node deliveries are forwarded to can be down most of the time, as a」
// 「[Opus 5.5] fleet node is. Every delivery it did not take was an error of its own:」
// 「[Opus 5.5] 3,634 of qntx-go's 4,854 in 30 days. That it stopped answering is said」
// 「[Opus 5.5] once, and that it answers again once, with how many it missed meanwhile;」
// 「[Opus 5.5] each delivery between is said at debug.」
type forwardSilence struct {
	mu     sync.Mutex
	missed map[string]int
}

// 「[Opus 5.5] went says a delivery to `to` was not taken, and whether `to` answered the」
// 「[Opus 5.5] one before.」
func (f *forwardSilence) went(to string) (wasAnswering bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.missed == nil {
		f.missed = map[string]int{}
	}
	n, silent := f.missed[to]
	f.missed[to] = n + 1
	return !silent
}

// 「[Opus 5.5] silentNow is whether `to` has not taken the last delivery sent to it.」
func (f *forwardSilence) silentNow(to string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, silent := f.missed[to]
	return silent
}

// 「[Opus 5.5] answered says `to` took a delivery, and how many it had not taken since」
// 「[Opus 5.5] it went silent; silent is false when it had answered all along.」
func (f *forwardSilence) answered(to string) (missed int, silent bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	missed, silent = f.missed[to]
	delete(f.missed, to)
	return missed, silent
}

// "but you need to realise L is my laptop, so its expected to go down sometimes"
//
// 「[Opus 5.5] forwarder hands what waits in github_forwards to the nodes it is forwarded」
// 「[Opus 5.5] to: a silent node is asked with one forward a pass, a node that answers」
// 「[Opus 5.5] gets a minute of them, each at forwardsPerSecond.」
type forwarder struct {
	db     *sql.DB
	client *http.Client
	logger *zap.SugaredLogger
	silent forwardSilence
	nudged chan struct{}

	pacing sync.Mutex
	paces  map[string]*rate.Limiter
}

// 「[Opus 5.5] forwarder is the node's one forwarder, made the first time it is asked for.」
func (s *QNTXServer) forwarder() *forwarder {
	s.forwardsOnce.Do(func() {
		s.forwards = &forwarder{db: s.nodeDB, client: &http.Client{Timeout: forwardWait},
			logger: s.logger.Named("forward"), nudged: make(chan struct{}, 1)}
	})
	return s.forwards
}

// 「[Opus 5.5] wait writes one forward, made at at, to wait for its node, and nudges the」
// 「[Opus 5.5] forwarder.」
func (f *forwarder) wait(p forwardPayload, at time.Time) error {
	result, err := f.db.Exec(`INSERT INTO github_forwards (delivery, target, event, signature, body, state, created_at)
		VALUES (?, ?, ?, ?, ?, '`+forwardWaiting+`', ?) ON CONFLICT (delivery, target) DO NOTHING`,
		p.Delivery, p.URL, p.Event, p.Signature, p.Body, at.UTC().Format(keptTime))
	if err != nil {
		return errors.Wrapf(err, "the forward of %s to %s was not written", p.Delivery, p.URL)
	}
	if n, err := result.RowsAffected(); err == nil && n == 0 {
		return errors.Wrapf(errForwardQueued, "%s to %s", p.Delivery, p.URL)
	}
	select {
	case f.nudged <- struct{}{}:
	default:
	}
	return nil
}

// 「[Opus 5.5] paced is the pace forwards go to `to` at.」
func (f *forwarder) paced(to string) *rate.Limiter {
	f.pacing.Lock()
	defer f.pacing.Unlock()
	if f.paces == nil {
		f.paces = map[string]*rate.Limiter{}
	}
	pace, found := f.paces[to]
	if !found {
		pace = rate.NewLimiter(forwardsPerSecond, 1)
		f.paces[to] = pace
	}
	return pace
}

func (f *forwarder) notTaken(p forwardPayload, why string) {
	if f.silent.went(p.URL) {
		f.logger.Warnw("The node deliveries are forwarded to stopped answering; what it misses is sent again once it answers", "url", p.URL, "event", p.Event, "delivery", p.Delivery, "error", why)
		return
	}
	f.logger.Debugw("A delivery did not reach the node it is forwarded to", "url", p.URL, "event", p.Event, "delivery", p.Delivery, "error", why)
}

func (f *forwarder) taken(p forwardPayload) {
	if missed, silent := f.silent.answered(p.URL); silent {
		f.logger.Infow("The node deliveries are forwarded to answers again", "url", p.URL, "missed", missed)
	}
}

// 「[Opus 5.5] send posts one delivery to its node at its pace: errNotTaken when the far」
// 「[Opus 5.5] node did not take it, another error when it answered with one of its own.」
func (f *forwarder) send(ctx context.Context, p forwardPayload) error {
	if err := f.paced(p.URL).Wait(ctx); err != nil {
		return errors.Wrapf(err, "the forward to %s did not wait its turn", p.URL)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL, bytes.NewReader(p.Body))
	if err != nil {
		return errors.Wrapf(err, "the forward to %s is not a request", p.URL)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-GitHub-Event", p.Event)
	r.Header.Set("X-GitHub-Delivery", p.Delivery)
	r.Header.Set("X-Hub-Signature-256", p.Signature)
	answer, err := f.client.Do(r)
	if err != nil {
		f.notTaken(p, err.Error())
		return errors.Wrapf(errNotTaken, "%s: %v", p.URL, err)
	}
	defer answer.Body.Close()
	// 「[Opus 5.5] A 429 is the far node saying later: what it refused is sent again, as」
	// 「[Opus 5.5] what it never saw is. l refused q's backlog with 429 when it was back.」
	if unanswered(int64(answer.StatusCode)) || answer.StatusCode == http.StatusTooManyRequests {
		f.notTaken(p, answer.Status)
		return errors.Wrapf(errNotTaken, "%s gave %d", p.URL, answer.StatusCode)
	}
	f.taken(p)
	if answer.StatusCode >= http.StatusMultipleChoices {
		return errors.Newf("%s answered %s with %d", p.URL, p.Event, answer.StatusCode)
	}
	return nil
}

// 「[Opus 5.5] The forwarder's reads of github_forwards, each held by one of its partial」
// 「[Opus 5.5] indexes (110): what waits, by node and age; what settled, by when.」
const (
	forwardsWaitingSQL = `SELECT delivery, event, signature, body FROM github_forwards
		WHERE target = ? AND state = '` + forwardWaiting + `' ORDER BY created_at LIMIT ?`
	forwardsDropSQL = `UPDATE github_forwards SET state = '` + forwardDroppedState + `', error = ?, body = NULL, settled_at = ?
		WHERE state = '` + forwardWaiting + `' AND created_at < ?`
	forwardsLetGoSQL = `DELETE FROM github_forwards WHERE state != '` + forwardWaiting + `' AND settled_at < ?`
)

// 「[Opus 5.5] waiting is the oldest forwards to `to` that wait, up to atMost.」
func (f *forwarder) waiting(ctx context.Context, to string, atMost int) ([]forwardPayload, error) {
	rows, err := f.db.QueryContext(ctx, forwardsWaitingSQL, to, atMost)
	if err != nil {
		return nil, errors.Wrapf(err, "the forwards waiting for %s were not read", to)
	}
	defer rows.Close()
	var waiting []forwardPayload
	for rows.Next() {
		p := forwardPayload{URL: to}
		if err := rows.Scan(&p.Delivery, &p.Event, &p.Signature, &p.Body); err != nil {
			return nil, errors.Wrapf(err, "a forward waiting for %s did not read", to)
		}
		waiting = append(waiting, p)
	}
	return waiting, errors.Wrapf(rows.Err(), "the forwards waiting for %s did not read through", to)
}

// 「[Opus 5.5] settle is where one forward ended: state, with what was said, its body let go.」
func (f *forwarder) settle(ctx context.Context, p forwardPayload, state, said string) error {
	_, err := f.db.ExecContext(ctx, `UPDATE github_forwards SET state = ?, error = ?, body = NULL, settled_at = ?, tries = tries + 1
		WHERE delivery = ? AND target = ?`, state, said, time.Now().UTC().Format(keptTime), p.Delivery, p.URL)
	return errors.Wrapf(err, "the forward of %s to %s was not settled as %s", p.Delivery, p.URL, state)
}

// 「[Opus 5.5] tried is a forward the far node did not take: it waits on, with why.」
func (f *forwarder) tried(ctx context.Context, p forwardPayload, why string) error {
	_, err := f.db.ExecContext(ctx, `UPDATE github_forwards SET error = ?, tries = tries + 1
		WHERE delivery = ? AND target = ?`, why, p.Delivery, p.URL)
	return errors.Wrapf(err, "the try of %s to %s was not written", p.Delivery, p.URL)
}

// 「[Opus 5.5] tidy drops the forwards that waited past forwardKeptFor and lets go of the」
// 「[Opus 5.5] rows that settled before forwardRemembered, and says how many of each.」
func (f *forwarder) tidy(ctx context.Context, now time.Time) (dropped, gone int64, err error) {
	result, err := f.db.ExecContext(ctx, forwardsDropSQL, forwardDropped, now.UTC().Format(keptTime), now.Add(-forwardKeptFor).UTC().Format(keptTime))
	if err != nil {
		return 0, 0, errors.Wrap(err, "the forwards past forwardKeptFor were not dropped")
	}
	dropped, _ = result.RowsAffected()
	result, err = f.db.ExecContext(ctx, forwardsLetGoSQL, now.Add(-forwardRemembered).UTC().Format(keptTime))
	if err != nil {
		return dropped, 0, errors.Wrap(err, "the settled forwards were not let go")
	}
	gone, _ = result.RowsAffected()
	return dropped, gone, nil
}

// 「[Opus 5.5] pass tidies, then sends to each node: one forward while it is silent, a」
// 「[Opus 5.5] minute of them once it answers, stopping at the first it does not take.」
func (f *forwarder) pass(ctx context.Context, to []string) {
	dropped, gone, err := f.tidy(ctx, time.Now())
	if err != nil {
		f.logger.Errorw("The forwards were not tidied", "error", err)
	}
	if dropped > 0 {
		f.logger.Infow("Forwards the far node did not take were dropped", "forwards", dropped, "kept_for", forwardKeptFor.String())
	}
	if gone > 0 {
		f.logger.Debugw("Settled forwards were let go", "forwards", gone, "remembered_for", forwardRemembered.String())
	}
	var each sync.WaitGroup
	for _, url := range to {
		each.Go(func() { f.sendTo(ctx, url) })
	}
	each.Wait()
}

func (f *forwarder) sendTo(ctx context.Context, url string) {
	atMost := forwardsResent
	if f.silent.silentNow(url) {
		atMost = 1
	}
	waiting, err := f.waiting(ctx, url, atMost)
	if err != nil {
		f.logger.Errorw("The forwards waiting were not read", "url", url, "error", err)
		return
	}
	for _, p := range waiting {
		sent := f.send(ctx, p)
		switch {
		case errors.Is(sent, errNotTaken):
			if err := f.tried(ctx, p, sent.Error()); err != nil {
				f.logger.Errorw("A forward's try was not written", "url", url, "delivery", p.Delivery, "error", err)
			}
			return
		case sent != nil:
			err = f.settle(ctx, p, forwardRefused, sent.Error())
		default:
			err = f.settle(ctx, p, forwardDelivered, "")
		}
		if err != nil {
			f.logger.Errorw("A forward was not settled", "url", url, "delivery", p.Delivery, "error", err)
		}
	}
}

// 「[Opus 5.5] legacyForwards moves a forward still queued as a job into github_forwards.」
type legacyForwards struct{ f *forwarder }

func (l legacyForwards) Name() string { return forwardHandlerName }

func (l legacyForwards) Execute(_ context.Context, job *async.Job) error {
	var p forwardPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return errors.Wrap(err, "the forward's payload did not read")
	}
	if err := l.f.wait(p, job.CreatedAt); err != nil && !errors.Is(err, errForwardQueued) {
		return err
	}
	return nil
}

// 「[Fable 5.1] dropStaleForwards cancels every queued forward older than forwardKeptFor, in」
// 「[Opus 5.5] (the forwards queued as jobs before github_forwards)」
// 「[Fable 5.1] passes, and says how many went. A far node that is down for a day does not」
// 「[Fable 5.1] get the day replayed at it when it is back.」
func dropStaleForwards(ctx context.Context, queue *async.Queue, logger *zap.SugaredLogger) (int, error) {
	dropped := 0
	for {
		n, err := queue.CancelQueuedBefore(forwardHandlerName, forwardKeptFor, forwardDropped, forwardsDroppedPerPass)
		if err != nil {
			return dropped, err
		}
		dropped += n
		if n < forwardsDroppedPerPass {
			break
		}
		select {
		case <-ctx.Done():
			return dropped, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if dropped > 0 {
		logger.Infow("Forwards the far node did not take were dropped", "forwards", dropped, "kept_for", forwardKeptFor.String())
	}
	return dropped, nil
}

// 「[Opus 5.5] registerForwards makes the job handler known that moves forwards queued」
// 「[Opus 5.5] as jobs before github_forwards into it.」
func (s *QNTXServer) registerForwards() {
	if s.daemon == nil {
		return
	}
	s.daemon.Registry().Register(legacyForwards{s.forwarder()})
}

// 「[Opus 5.5] forwardTargets is the URL of every forward turned on.」
func (s *QNTXServer) forwardTargets() ([]string, error) {
	forwards, err := s.nodeRecords().Forwards()
	if err != nil {
		return nil, errors.Wrap(err, "the forwards were not read")
	}
	to := make([]string, 0, len(forwards))
	for _, f := range forwards {
		to = append(to, f.URL)
	}
	return to, nil
}

// 「[Opus 5.5] SweepForwards passes over the forwards every forwardSweepEvery, and when a」
// 「[Opus 5.5] delivery arrives, for as long as the node runs.」
func (s *QNTXServer) SweepForwards() {
	f := s.forwarder()
	ticker := time.NewTicker(forwardSweepEvery)
	defer ticker.Stop()
	for {
		select {
		case <-s.lifetime().Done():
			return
		case <-ticker.C:
		case <-f.nudged:
		}
		to, err := s.forwardTargets()
		if err != nil {
			s.logger.Errorw("The forwards were not passed over", "error", err)
			continue
		}
		f.pass(s.lifetime(), to)
	}
}

func githubForwardSigil() *protocol.Sigil {
	return &protocol.Sigil{
		Name: "forward",
		Does: "Set a node this node hands the App's webhook deliveries to, untouched, once it has verified them. The far node verifies them too, so it holds this node's webhook secret. Turned off, nothing goes there.",
		Takes: []*protocol.Param{
			{Name: "url", Required: true, Says: "The far node's webhook URL."},
			{Name: "enabled", Required: true, Says: "true or false."},
		},
		Gives: []*protocol.Field{{Name: "forward", Says: "The forward as it now stands."}},
		Http:  &protocol.Endpoint{Method: http.MethodPost, Path: githubPath + "/forward"},
	}
}

func (g *gitHub) githubForward(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	on, err := strconv.ParseBool(sent["enabled"])
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "enabled", Says: "enabled is true or false, and this said " + sent["enabled"]}
	}
	if err := forwardURL(sent["url"]); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "url", Says: err.Error()}
	}
	f := GitHubForward{URL: sent["url"], Enabled: on}
	if err := g.host.nodeRecords().SetForward(actorOf(ctx), f); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	return map[string]GitHubForward{"forward": f}, nil
}
