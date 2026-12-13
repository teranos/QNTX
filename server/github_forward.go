package server

// "if it doesnt, we need to make it do it"

// 「[Opus 5.5] The App's webhook points at one node. A forward is ROOT's line that this node」
// 「[Opus 5.5] hands every delivery it verified to another node, untouched, as a job: written」
// 「[Opus 5.5] before the delivery is handled, kept when the far node did not answer, and」
// 「[Opus 5.5] queued again by a sweep (ADR-056).」

import (
	"bytes"
	"context"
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
)

const (
	githubForwardLine  = "forward:"
	forwardHandlerName = "github.forward"
	// 「[Opus 5.5] forwardUnanswered is on the error of a forward the far node never answered,」
	// 「[Opus 5.5] which is what the sweep reads a failed job for.」
	forwardUnanswered = "the far node did not answer"
	// 「[Opus 5.5] forwardWait is how long the far node has: it handles the delivery before it answers.」
	forwardWait = 2 * time.Minute
	// 「[Opus 5.5] forwardSweepEvery is how often a forward nobody answered is queued again.」
	forwardSweepEvery = time.Minute
	// 「[Opus 5.5] forwardsSwept is how many failed jobs one sweep reads.」
	forwardsSwept = 1000
	// "unresponsive far node needs to be more ok with how QNTX works"
	//
	// 「[Fable 5.1] forwardKeptFor is how long a queued forward waits for the far node. On q」
	// 「[Fable 5.1] 12,915 forwards sat queued since 2026-10-01, starved by newest-first」
	// 「[Fable 5.1] dequeue, and would have been replayed onto the far node all at once had」
	// 「[Fable 5.1] it ever reached them. Past this they are dropped, and the drop is said.」
	forwardKeptFor = 24 * time.Hour
	// 「[Fable 5.1] forwardsDroppedPerPass is how many one statement cancels.」
	forwardsDroppedPerPass = 1000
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

// 「[Opus 5.5] forwardJob is the job that hands one delivery to one node. Its ID is the」
// 「[Opus 5.5] delivery's and the node's, so one delivery leaves once for each.」
func forwardJob(target, event, delivery, signature string, body []byte) (*async.Job, error) {
	payload, err := json.Marshal(forwardPayload{URL: target, Event: event, Delivery: delivery, Signature: signature, Body: body})
	if err != nil {
		return nil, errors.Wrap(err, "the forward did not encode")
	}
	now := time.Now()
	return &async.Job{ID: forwardHandlerName + ":" + delivery + ":" + target, HandlerName: forwardHandlerName, Payload: payload,
		Source: "webhook", Status: async.JobStatusQueued, MadeBy: async.MadeByNoCaller, CreatedAt: now, UpdatedAt: now,
		Pulse: async.NoPulse(), Started: async.NotYet(), Completed: async.NotYet()}, nil
}

// 「[Opus 5.5] forward queues the delivery for every node forwarded to. What goes wrong here」
// 「[Opus 5.5] is said in the log and is not this node's answer to GitHub.」
func (g *gitHub) forward(event, delivery, signature string, body []byte) {
	logger := g.host.log().Named("forward")
	forwards, err := g.host.nodeRecords().Forwards()
	if err != nil {
		logger.Errorw("A delivery arrived and the forwards were not read", "event", event, "delivery", delivery, "error", err)
		return
	}
	for _, f := range forwards {
		job, err := forwardJob(f.URL, event, delivery, signature, body)
		if err == nil {
			err = g.host.enqueueForward(job)
		}
		if errors.Is(err, errForwardQueued) {
			logger.Debugw("A delivery was already queued for the node it is forwarded to", "url", f.URL, "event", event, "delivery", delivery, "error", err)
			continue
		}
		if err != nil {
			logger.Errorw("A delivery was not queued for the node it is forwarded to", "url", f.URL, "event", event, "delivery", delivery, "error", err)
		}
	}
}

// 「[Opus 5.5] enqueueForward queues one forward on the daemon.」
func (s *QNTXServer) enqueueForward(job *async.Job) error {
	if s.daemon == nil {
		return errors.New("the node has no daemon to enqueue a forward on")
	}
	queue := s.daemon.GetQueue()
	err := queue.Enqueue(job)
	if err == nil {
		return nil
	}
	// 「[Opus 5.5] A forward's job is named by its delivery and the node it goes to. That job standing」
	// 「[Opus 5.5] already is what was measured: the delivery is queued for that node, as it was before.」
	if held, found := queue.GetJob(job.ID); found == nil {
		return errors.Wrapf(errForwardQueued, "as job %s, %s", held.ID, held.Status)
	}
	return err
}

// 「[Opus 5.5] errForwardQueued is a forward whose job stands already: the delivery is queued for that node.」
var errForwardQueued = errors.New("the delivery is queued for that node already")

// 「[Opus 5.5] forwardHandler posts one delivery to the node it is forwarded to.」
type forwardHandler struct {
	client *http.Client
	logger *zap.SugaredLogger
	silent forwardSilence
}

// "another FUCK is how we abuse the sentry error budget, i dont think all 1900 of them are truly separate ones if you get me"
// 「[Opus 5.5] A node deliveries are forwarded to can be down most of the time, as a」
// 「[Opus 5.5] fleet node is. Every delivery it did not take was an error of its own:」
// 「[Opus 5.5] 3,634 of qntx-go's 4,854 in 30 days. That it stopped answering is said」
// 「[Opus 5.5] once, and that it answers again once, with how many it missed meanwhile;」
// 「[Opus 5.5] each delivery between is the sweep's to send again, and said at debug.」
type forwardSilence struct {
	mu     sync.Mutex
	missed map[string]int
	// 「[Opus 5.5] probing is each silent node the sweep has sent one forward to, until it is run.」
	probing map[string]bool
}

// 「[Opus 5.5] went says a delivery to `to` was not taken, and whether `to` answered the」
// 「[Opus 5[1m]] one before.」
func (f *forwardSilence) went(to string) (wasAnswering bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.missed == nil {
		f.missed = map[string]int{}
	}
	n, silent := f.missed[to]
	f.missed[to] = n + 1
	delete(f.probing, to)
	return !silent
}

// 「[Opus 5.5] answered says `to` took a delivery, and how many it had not taken since」
// 「[Opus 5.5] it went silent; silent is false when it had answered all along.」
func (f *forwardSilence) answered(to string) (missed int, silent bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	missed, silent = f.missed[to]
	delete(f.missed, to)
	delete(f.probing, to)
	return missed, silent
}

// "yo, more PERFotunities ?"
//
// 「[Opus 5.5] send is whether the sweep sends `to` a forward again. A node that has taken」
// 「[Opus 5.5] nothing since it went silent is sent one, and no other until that one is run;」
// 「[Opus 5.5] once it takes one, it is sent the rest.」
func (f *forwardSilence) send(to string) bool {
	if f == nil {
		return true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, silent := f.missed[to]; !silent {
		return true
	}
	if f.probing[to] {
		return false
	}
	if f.probing == nil {
		f.probing = map[string]bool{}
	}
	f.probing[to] = true
	return true
}

func (h *forwardHandler) notTaken(p forwardPayload, why string) {
	if h.silent.went(p.URL) {
		h.logger.Warnw("The node deliveries are forwarded to stopped answering; what it misses is sent again once it answers", "url", p.URL, "event", p.Event, "delivery", p.Delivery, "error", why)
		return
	}
	h.logger.Debugw("A delivery did not reach the node it is forwarded to", "url", p.URL, "event", p.Event, "delivery", p.Delivery, "error", why)
}

func (h *forwardHandler) taken(p forwardPayload) {
	if missed, silent := h.silent.answered(p.URL); silent {
		h.logger.Infow("The node deliveries are forwarded to answers again", "url", p.URL, "missed", missed)
	}
}

func (h *forwardHandler) Name() string { return forwardHandlerName }

func (h *forwardHandler) Execute(ctx context.Context, job *async.Job) error {
	var p forwardPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return errors.Wrap(err, "the forward's payload did not read")
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL, bytes.NewReader(p.Body))
	if err != nil {
		return errors.Wrapf(err, "the forward to %s is not a request", p.URL)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-GitHub-Event", p.Event)
	r.Header.Set("X-GitHub-Delivery", p.Delivery)
	r.Header.Set("X-Hub-Signature-256", p.Signature)
	answer, err := h.client.Do(r)
	if err != nil {
		h.notTaken(p, err.Error())
		return errors.Wrapf(err, "%s: %s", forwardUnanswered, p.URL)
	}
	defer answer.Body.Close()
	if unanswered(int64(answer.StatusCode)) {
		h.notTaken(p, answer.Status)
		return errors.Newf("%s: %s gave %d", forwardUnanswered, p.URL, answer.StatusCode)
	}
	h.taken(p)
	if answer.StatusCode >= http.StatusMultipleChoices {
		return errors.Newf("%s answered %s with %d", p.URL, p.Event, answer.StatusCode)
	}
	return nil
}

// 「[Opus 5.5] sweepForwards queues again every forward the far node never answered, and」
// 「[Opus 5.5] says how many. A node still silent is sent one of them: every job queued」
// 「[Opus 5.5] again is a row written three times, its whole delivery with it, and on q each」
// 「[Opus 5.5] holds 9.6 KB to 76 KB of webhook body.」
func sweepForwards(queue *async.Queue, silence *forwardSilence, logger *zap.SugaredLogger) (int, error) {
	failed, err := queue.ListJobs(async.JobStatusFailed, forwardsSwept)
	if err != nil {
		return 0, errors.Wrap(err, "the failed jobs were not read")
	}
	swept, dropped := 0, 0
	horizon := time.Now().Add(-forwardKeptFor)
	for _, job := range failed {
		if job.HandlerName != forwardHandlerName || !strings.Contains(job.Error, forwardUnanswered) {
			continue
		}
		// 「[Fable 5.1] A forward the far node did not take within forwardKeptFor is not」
		// 「[Fable 5.1] queued again from here either: the horizon holds for failed and」
		// 「[Fable 5.1] queued alike.」
		if job.CreatedAt.Before(horizon) {
			job.Cancel(forwardDropped)
			if err := queue.UpdateJob(job); err != nil {
				return swept, errors.Wrapf(err, "the forward %s was not dropped", job.ID)
			}
			dropped++
			continue
		}
		if !silence.send(forwardTarget(job)) {
			continue
		}
		job.Status, job.Error, job.Completed = async.JobStatusQueued, "", async.NotYet()
		if err := queue.UpdateJob(job); err != nil {
			return swept, errors.Wrapf(err, "the forward %s was not queued again", job.ID)
		}
		swept++
	}
	if swept > 0 {
		logger.Infow("Forwards nobody answered are queued again", "forwards", swept)
	}
	if dropped > 0 {
		logger.Infow("Forwards the far node did not take were dropped", "forwards", dropped, "kept_for", forwardKeptFor.String())
	}
	return swept, nil
}

// 「[Opus 5.5] forwardTarget is the node a forward's job goes to, read from its payload.」
func forwardTarget(job *async.Job) string {
	var p struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(job.Payload, &p)
	return p.URL
}

// 「[Fable 5.1] dropStaleForwards cancels every queued forward older than forwardKeptFor, in」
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

// 「[Opus 5.5] registerForwards makes the handler known to the daemon, and gives it to the sweep.」
func (s *QNTXServer) registerForwards() *forwardHandler {
	if s.daemon == nil {
		return nil
	}
	h := &forwardHandler{client: &http.Client{Timeout: forwardWait}, logger: s.logger.Named("forward")}
	s.daemon.Registry().Register(h)
	return h
}

// 「[Opus 5.5] SweepForwards runs the sweep for as long as the node does.」
func (s *QNTXServer) SweepForwards(h *forwardHandler) {
	if s.daemon == nil || h == nil {
		return
	}
	ticker := time.NewTicker(forwardSweepEvery)
	defer ticker.Stop()
	for {
		select {
		case <-s.lifetime().Done():
			return
		case <-ticker.C:
			if _, err := sweepForwards(s.daemon.GetQueue(), &h.silent, s.logger.Named("forward")); err != nil {
				s.logger.Errorw("The forwards nobody answered were not swept", "error", err)
			}
		}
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
