// 「[Opus 5.6] Package overnats is how one node asks another: over the NATS they share.」
//
// "everything QNTX does that NATS could do instead"
//
// "should be done by NATS, and not QNTX"
//
// 「[Opus 5.6] A node answers under its own key. NATS finds where that is, and says at once when it」
// 「[Opus 5.6] is nowhere. Who asks is signed as it was over HTTP, and the node asked checks it at」
// 「[Opus 5.6] the same gate.」
//
// "i just want to be a compliant NATS consumer"
//
// 「[Opus 5.6] A node is a service as NATS has them (nats-architecture-and-design, ADR-32): any tool of」
// 「[Opus 5.6] NATS finds it, and reads there what it answered, how long that took and what failed.」
package overnats

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/micro"
	"github.com/nats-io/nkeys"
	errors "github.com/teranos/sacred-error"
	"go.opentelemetry.io/otel"
	"go.uber.org/zap"
)

const (
	serviceName = "qntx"

	asked = "qntx.asked." // 「[Opus 5.6] and the key of the node asked」
	// 「[Opus 5.6] and the key of the node that asked: under qntx, so a NATS can let a node have that」
	// 「[Opus 5.6] and nothing of what else it carries.」
	answered = "qntx.answered."
	left     = "qntx.left." // 「[Opus 5.6] and the key of the node asked: whoever asked waits no more」

	pathHeader   = "Qntx-Path"
	withinHeader = "Qntx-Within"
	mostHeader   = "Qntx-Most"
	statusHeader = "Qntx-Status"
	lastHeader   = "Qntx-Last"

	// 「[Opus 5.6] leavingCode is what a node on its way out answers: nothing was done with what was」
	// 「[Opus 5.6] asked, and it can be asked another way.」
	leavingCode = "503"
	brokeWords  = "it broke as it was answered"

	// 「[Opus 5.6] An answer goes in as many messages as it takes, each at most this and at most half of」
	// 「[Opus 5.6] what the server says it takes: its headers are in it too.」
	partBytes = 512 << 10
	// 「[Opus 5.6] So many parts go, and then none until the asker says it has them. NATS cuts off a」
	// 「[Opus 5.6] connection with 64 MB waiting, and the one between two machines is everybody's.」
	partsAhead = 8
	// 「[Opus 5.6] The most a node answers at one time; the next waits.」
	atOnce = 16
)

// 「[Opus 5.6] Link is a node's place on NATS.」
type Link struct {
	conn   *nats.Conn
	key    string
	logger *zap.SugaredLogger

	service  micro.Service
	open     context.Context // 「[Opus 5.6] ends every answer still being made」
	leave    context.CancelFunc
	answers  sync.WaitGroup
	mu       sync.Mutex
	leaving  map[string]context.CancelFunc
	isClosed bool
	stats    Stats
}

// 「[Opus 5.6] Stats is what the node's service says beside NATS's own counts, which are made as an」
// 「[Opus 5.6] answer begins: how many it makes now, how many ended, how many of those were an error of」
// 「[Opus 5.6] the node, and how long they took together.」
type Stats struct {
	Now    int           `json:"now"`
	Ended  int           `json:"ended"`
	Errors int           `json:"errors"`
	Took   time.Duration `json:"took"`
}

// 「[Opus 5.6] Answer is what a node answered.」
type Answer struct {
	Status int
	Body   []byte
}

// 「[Opus 5.6] ErrNowhere is a node that is not on NATS now.」
var ErrNowhere = errors.New("it is not on NATS")

func keyOf(did string) string { return strings.TrimPrefix(did, "did:key:") }

// 「[Opus 5.6] tracing carries a trace in a message by the names W3C gives it, as every tool that reads」
// 「[Opus 5.6] one off NATS looks for it.」
type tracing nats.Header

func (t tracing) Get(key string) string { return nats.Header(t).Get(key) }
func (t tracing) Set(key, value string) { nats.Header(t).Set(key, value) }
func (t tracing) Keys() []string {
	keys := make([]string, 0, len(t))
	for key := range t {
		keys = append(keys, key)
	}
	return keys
}

// 「[Opus 5.6] Open puts the node on the NATS at url under did, signing with key. A NATS that is off is」
// 「[Opus 5.6] dialed again until it answers: a node starts without it.」
//
// 「[Opus 5.6] An address with a user or a password in it is refused: the node has its key, and what it」
// 「[Opus 5.6] says of the address would say those.」
func Open(url, did string, key ed25519.PrivateKey, logger *zap.SugaredLogger) (*Link, error) {
	if strings.Contains(url, "@") {
		return nil, errors.New("[nats] url in am.toml holds a user or a password: a node is on NATS under its own key, so name the address alone")
	}
	public, ok := key.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("the node's key holds no public half")
	}
	named, err := nkeys.Encode(nkeys.PrefixByteUser, public)
	if err != nil {
		return nil, errors.Wrap(err, "the node's key is not one NATS writes")
	}
	// 「[Opus 5.6] What NATS turned the node away with, as it was last said. Read and written by the one」
	// 「[Opus 5.6] goroutine nats.go calls all of these from.」
	var refused string
	conn, err := nats.Connect(url,
		nats.Name("QNTX "+did),
		nats.Nkey(string(named), func(nonce []byte) ([]byte, error) { return ed25519.Sign(key, nonce), nil }),
		nats.CustomInboxPrefix(answered+keyOf(did)),
		// 「[Opus 5.6] A NATS that does not know the node yet may let it in later, so the node goes on asking.」
		nats.RetryOnFailedConnect(true), nats.MaxReconnects(-1), nats.IgnoreAuthErrorAbort(),
		nats.ConnectHandler(func(c *nats.Conn) {
			refused = ""
			logger.Infow("The node is on NATS", "at", c.ConnectedUrlRedacted())
		}),
		nats.ReconnectHandler(func(c *nats.Conn) {
			refused = ""
			logger.Infow("The node is on NATS again", "at", c.ConnectedUrlRedacted())
		}),
		// 「[Opus 5.6] Only here does nats.go say why a first dial failed. On 2026-12-24 q was turned away」
		// 「[Opus 5.6] by its NATS, and neither said a word of it. It dials every two seconds: what it is」
		// 「[Opus 5.6] refused with is said when it is another refusal than the last.」
		nats.ReconnectErrHandler(func(_ *nats.Conn, err error) {
			if err == nil || err.Error() == refused {
				return
			}
			refused = err.Error()
			logger.Errorw("The node is not on NATS, and goes on trying", "url", url, "error", err)
		}),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			// 「[Opus 5.6] Without an error it is the node that left.」
			if err != nil {
				logger.Errorw("The node is off NATS", "error", err)
			}
		}),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			logger.Errorw("NATS said an error", "error", err)
		}),
	)
	if err != nil {
		return nil, errors.Wrapf(err, "the node is not on NATS at %s", url)
	}
	open, leave := context.WithCancel(context.Background())
	return &Link{conn: conn, key: keyOf(did), logger: logger, open: open, leave: leave, leaving: map[string]context.CancelFunc{}}, nil
}

// 「[Opus 5.6] closeWithin is how long an answer being made may go on once the node leaves, and then」
// 「[Opus 5.6] how long it may take to stop.」
var closeWithin = 5 * time.Second

// 「[Opus 5.6] Close takes the node off NATS as a service leaves it: it is asked nothing more, and what」
// 「[Opus 5.6] it was answering is answered. What takes too long is stopped, and what reads the node's」
// 「[Opus 5.6] stores has let go of them when Close returns.」
func (l *Link) Close() {
	if l.service != nil {
		if err := l.service.Stop(); err != nil {
			l.logger.Errorw("The node is still a service on NATS as it leaves", "error", err)
		}
	}
	l.mu.Lock()
	l.isClosed = true
	l.mu.Unlock()
	ended := make(chan struct{})
	go func() { l.answers.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(closeWithin):
		l.leave()
		select {
		case <-ended:
		case <-time.After(closeWithin):
			l.logger.Errorw("An answer over NATS went on after the node left", "waited", 2*closeWithin)
		}
	}
	l.leave()
	if l.conn.IsConnected() {
		if err := l.conn.FlushTimeout(closeWithin); err != nil {
			l.logger.Errorw("What the node answered last may not be on NATS", "error", err)
		}
	}
	l.conn.Close()
}

// 「[Opus 5.6] goOnWithin is how long an asker has to say it has what was sent. One that is gone says」
// 「[Opus 5.6] nothing, and its answer would hold its place among atOnce.」
var goOnWithin = 30 * time.Second

// 「[Opus 5.6] semver is version as a service of NATS says one: v0.57.0-12-gabc is 0.57.0-12-gabc. A」
// 「[Opus 5.6] build that has a word or a commit for its version is 0.0.0 under that, and what follows」
// 「[Opus 5.6] the numbers is one word: NATS takes no other form, and a node starts whatever it was built from.」
func semver(version string) string {
	version = strings.TrimPrefix(version, "v")
	core, after, isAfter := strings.Cut(version, "-")
	numbers := strings.Split(core, ".")
	isRelease := len(numbers) == 3
	for _, number := range numbers {
		n, err := strconv.ParseUint(number, 10, 64)
		isRelease = isRelease && err == nil && strconv.FormatUint(n, 10) == number
	}
	if isRelease && !isAfter {
		return version
	}
	if !isRelease {
		core, after = "0.0.0", "build-"+version
	}
	after = strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '-'
	}, after)
	if strings.Trim(after, "0123456789") == "" {
		after = "build-" + after
	}
	return core + "-" + after
}

// 「[Opus 5.6] Serve has what is asked of this node answered by served, which holds the gate.」
func (l *Link) Serve(version string, served http.Handler) error {
	if _, err := l.conn.Subscribe(left+l.key, func(m *nats.Msg) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if leave, waiting := l.leaving[string(m.Data)]; waiting {
			leave()
		}
	}); err != nil {
		return errors.Wrap(err, "the node does not hear who left on NATS")
	}
	service, err := micro.AddService(l.conn, micro.Config{
		Name:         serviceName,
		Version:      semver(version),
		Description:  "A QNTX node, asked by another as it is asked over HTTP.",
		Metadata:     map[string]string{"did": "did:key:" + l.key},
		StatsHandler: func(*micro.Endpoint) any { return l.Stats() },
		ErrorHandler: func(_ micro.Service, err *micro.NATSError) {
			l.logger.Errorw("The node's service on NATS said an error", "subject", err.Subject, "error", err)
		},
	})
	if err != nil {
		return errors.Wrap(err, "the node is no service on NATS")
	}
	l.service = service
	room := make(chan struct{}, atOnce)
	err = service.AddEndpoint("get", micro.HandlerFunc(func(m micro.Request) { l.take(m, room, served) }),
		micro.WithEndpointSubject(asked+l.key))
	return errors.Wrap(err, "the node does not answer on NATS")
}

// 「[Opus 5.6] Stats is what the node answered over NATS until now.」
func (l *Link) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

// 「[Opus 5.6] take has m answered beside what else is being answered, as soon as there is room.」
func (l *Link) take(m micro.Request, room chan struct{}, served http.Handler) {
	if m.Reply() == "" {
		l.logger.Errorw("Something was asked over NATS with nowhere to answer it", "path", m.Headers().Get(pathHeader))
		return
	}
	// 「[Opus 5.6] The asker's time runs from here, not from when its turn comes.」
	var ctx context.Context
	var leave context.CancelFunc
	if within, err := time.ParseDuration(m.Headers().Get(withinHeader)); err == nil {
		ctx, leave = context.WithTimeout(l.open, within)
	} else {
		ctx, leave = context.WithCancel(l.open)
	}
	l.mu.Lock()
	if l.isClosed {
		l.mu.Unlock()
		leave()
		if err := m.Error(leavingCode, "the node is leaving", nil); err != nil {
			l.logger.Errorw("An asker was not told that the node is leaving", "error", err)
		}
		return
	}
	l.leaving[m.Reply()] = leave
	l.answers.Add(1)
	l.stats.Now++
	l.mu.Unlock()
	go func() {
		defer l.answers.Done()
		began, isWell := time.Now(), true
		defer func() {
			l.mu.Lock()
			delete(l.leaving, m.Reply())
			l.stats.Now--
			l.stats.Ended++
			l.stats.Took += time.Since(began)
			if !isWell {
				l.stats.Errors++
			}
			l.mu.Unlock()
			leave()
		}()
		select {
		case room <- struct{}{}:
			defer func() { <-room }()
		case <-ctx.Done():
			return
		}
		isWell = l.answer(ctx, m, served)
	}()
}

// 「[Opus 5.6] answer sends what served answers m, a part as soon as there is one, and says whether」
// 「[Opus 5.6] that was no error of the node. It stops when the asker left, and when it has sent all the」
// 「[Opus 5.6] asker reads.」
func (l *Link) answer(ctx context.Context, m micro.Request, served http.Handler) bool {
	path := m.Headers().Get(pathHeader)
	ctx, enough := context.WithCancel(ctx)
	defer enough()
	full, parts := partBytes, 0
	if takes := l.conn.MaxPayload(); takes > 0 {
		full = int(min(partBytes, takes/2))
	}
	out := &sent{header: http.Header{}, full: full, most: -1, enough: enough, send: func(part *nats.Msg) error {
		// 「[Opus 5.6] Who writes on after the asker left is told so, and nothing more is sent.」
		if err := ctx.Err(); err != nil {
			return err
		}
		part.Subject = m.Reply()
		parts++
		if parts%partsAhead != 0 || part.Header.Get(lastHeader) != "" {
			return l.conn.PublishMsg(part)
		}
		waiting, waited := context.WithTimeout(ctx, goOnWithin)
		defer waited()
		_, err := l.conn.RequestMsgWithContext(waiting, part)
		return errors.Wrapf(err, "the asker did not say within %s that it has what was sent", goOnWithin)
	}}
	if most, err := strconv.ParseInt(m.Headers().Get(mostHeader), 10, 64); err == nil {
		out.most = most + 1 // 「[Opus 5.6] One more, so the asker sees it is too much.」
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://nats"+path, nil)
	if err != nil {
		http.Error(out, "what was asked is no path: "+err.Error(), http.StatusBadRequest)
	} else {
		r.RequestURI, r.RemoteAddr = path, "nats"
		r.Header.Set("Authorization", m.Headers().Get("Authorization"))
		for _, traced := range otel.GetTextMapPropagator().Fields() {
			if said := m.Headers().Get(traced); said != "" {
				r.Header.Set(traced, said)
			}
		}
		l.serve(served, out, r)
	}
	if ctx.Err() != nil && !out.last {
		return true // 「[Opus 5.6] Nobody waits for it.」
	}
	if err := out.end(); err != nil && ctx.Err() == nil {
		l.logger.Errorw("An answer did not go onto NATS", "path", path, "error", err)
		return false
	}
	return !out.isBroken && out.status < http.StatusInternalServerError
}

// 「[Opus 5.6] serve is served's answer. One that breaks breaks alone, as it does under net/http.」
func (l *Link) serve(served http.Handler, out *sent, r *http.Request) {
	defer func() {
		if broke := recover(); broke != nil {
			l.logger.Errorw("What was asked over NATS broke as it was answered", "path", r.URL.Path, "error", broke)
			out.broke()
		}
	}()
	served.ServeHTTP(out, r)
}

// 「[Opus 5.6] Ask asks the node of did one GET of path under authorization, for as long as ctx lasts, and」
// 「[Opus 5.6] reads at most most bytes and one more. ErrNowhere when that node is not on NATS, or」
// 「[Opus 5.6] this one is not now: nothing was done with it then, and it can be asked another way.」
func (l *Link) Ask(ctx context.Context, did, path, authorization string, most int64) (Answer, error) {
	if !l.conn.IsConnected() {
		return Answer{}, ErrNowhere
	}
	inbox := l.conn.NewInbox()
	answers, err := l.conn.SubscribeSync(inbox)
	if err != nil {
		return Answer{}, errors.Wrap(err, "nothing to be answered on")
	}
	defer func() { _ = answers.Unsubscribe() }()
	out := &nats.Msg{Subject: asked + keyOf(did), Reply: inbox, Header: nats.Header{}}
	out.Header.Set(pathHeader, path)
	out.Header.Set("Authorization", authorization)
	out.Header.Set(mostHeader, strconv.FormatInt(most, 10))
	otel.GetTextMapPropagator().Inject(ctx, tracing(out.Header))
	if until, bounded := ctx.Deadline(); bounded {
		out.Header.Set(withinHeader, time.Until(until).String())
	}
	if err := l.conn.PublishMsg(out); err != nil {
		return Answer{}, errors.Wrap(err, "it was not asked over NATS")
	}
	var got Answer
	for {
		part, err := answers.NextMsgWithContext(ctx)
		if errors.Is(err, nats.ErrNoResponders) || (err == nil && len(part.Data) == 0 && part.Header.Get("Status") == "503") {
			return Answer{}, ErrNowhere
		}
		if err != nil {
			if told := l.conn.Publish(left+keyOf(did), []byte(inbox)); told != nil {
				l.logger.Errorw("A node was not told that nobody waits for its answer", "node", did, "error", told)
			}
			return Answer{}, errors.Wrap(err, "no whole answer came over NATS")
		}
		status, code := part.Header.Get(statusHeader), part.Header.Get(micro.ErrorCodeHeader)
		switch {
		case status != "":
			if got.Status, err = strconv.Atoi(status); err != nil {
				return Answer{}, errors.Newf("it answered with the status %q", status)
			}
		case code == leavingCode && got.Status == 0:
			return Answer{}, ErrNowhere
		case code != "":
			return Answer{}, errors.Newf("%s (%s)", part.Header.Get(micro.ErrorHeader), code)
		}
		// 「[Opus 5.6] One past most, and no more of it is held.」
		got.Body = append(got.Body, part.Data[:min(int64(len(part.Data)), most+1-int64(len(got.Body)))]...)
		if int64(len(got.Body)) > most || part.Header.Get(lastHeader) != "" {
			return got, nil
		}
		if part.Reply != "" {
			if err := part.Respond(nil); err != nil {
				return Answer{}, errors.Wrap(err, "it was not told to go on")
			}
		}
	}
}

// 「[Opus 5.6] sent is an answer as it goes onto NATS: a full part is sent as it fills, so the node」
// 「[Opus 5.6] holds one part of an answer and never the whole.」
type sent struct {
	header http.Header
	status int
	part   []byte
	full   int   // 「[Opus 5.6] how much one part holds」
	most   int64 // 「[Opus 5.6] The most the asker reads; below 0 it named none.」
	size   int64
	begun  bool // 「[Opus 5.6] a part went, and the status with it」
	last   bool // 「[Opus 5.6] the last part went」
	failed error
	enough context.CancelFunc
	send   func(*nats.Msg) error

	isBroken bool
}

var _ http.ResponseWriter = (*sent)(nil)

func (w *sent) Header() http.Header { return w.header }

func (w *sent) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *sent) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	if w.failed != nil {
		return 0, w.failed
	}
	if w.last {
		return 0, errTooMuch
	}
	wrote := 0
	for len(b) > 0 {
		n := min(len(b), w.full-len(w.part))
		if w.most >= 0 {
			n = int(min(int64(n), w.most-w.size))
		}
		w.part = append(w.part, b[:n]...)
		w.size += int64(n)
		wrote, b = wrote+n, b[n:]
		if w.most >= 0 && w.size == w.most {
			if err := w.put(nats.Header{lastHeader: {"1"}}); err != nil {
				return wrote, err
			}
			w.last = true
			w.enough()
			if len(b) > 0 {
				return wrote, errTooMuch
			}
			return wrote, nil
		}
		if len(w.part) == w.full {
			if err := w.put(nats.Header{}); err != nil {
				return wrote, err
			}
		}
	}
	return wrote, nil
}

// 「[Opus 5.6] errTooMuch is told to whoever writes on after the asker has all it reads.」
var errTooMuch = errors.New("the asker reads no more than this")

// 「[Opus 5.6] put sends the part. The first has the status, and an error is said in the headers NATS」
// 「[Opus 5.6] has for one too, so what is no QNTX reads it.」
func (w *sent) put(header nats.Header) error {
	if !w.begun {
		w.WriteHeader(http.StatusOK)
		header.Set(statusHeader, strconv.Itoa(w.status))
		if w.status >= http.StatusBadRequest {
			header.Set(micro.ErrorHeader, http.StatusText(w.status))
			header.Set(micro.ErrorCodeHeader, strconv.Itoa(w.status))
		}
	}
	w.failed = w.send(&nats.Msg{Header: header, Data: w.part})
	w.begun, w.part = true, nil
	return w.failed
}

// 「[Opus 5.6] end sends what is left, as the last part.」
func (w *sent) end() error {
	if w.last || w.failed != nil {
		return w.failed
	}
	w.last = true
	return w.put(nats.Header{lastHeader: {"1"}})
}

// 「[Opus 5.6] broke answers 500 when nothing went yet. What the asker has part of cannot be taken」
// 「[Opus 5.6] back, so it is told the rest does not come.」
func (w *sent) broke() {
	w.isBroken = true
	if w.last || w.failed != nil {
		return
	}
	w.part = nil
	if w.begun {
		w.last = true
		w.failed = w.put(nats.Header{micro.ErrorHeader: {brokeWords}, micro.ErrorCodeHeader: {"500"}, lastHeader: {"1"}})
		return
	}
	w.header, w.status, w.size = http.Header{}, 0, 0
	http.Error(w, brokeWords, http.StatusInternalServerError)
}
