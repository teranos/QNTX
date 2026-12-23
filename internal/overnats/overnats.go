// 「[Opus 5.6] Package overnats is how one node asks another: over the NATS they share.」
//
// "everything QNTX does that NATS could do instead"
//
// "should be done by NATS, and not QNTX"
//
// 「[Opus 5.6] A node answers under its own key. NATS finds where that is, and says at once when it」
// 「[Opus 5.6] is nowhere. Who asks is signed as it was over HTTP, and the node asked checks it at」
// 「[Opus 5.6] the same gate.」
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
	"github.com/nats-io/nkeys"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

const (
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
	brokeHeader  = "Qntx-Broke"

	// 「[Opus 5.6] NATS takes a message of 1 MB at most, its headers in it. An answer goes in as many as it takes.」
	partBytes = 512 << 10
	// 「[Opus 5.6] The most a node answers at one time; the next waits.」
	atOnce = 16
)

// 「[Opus 5.6] Link is a node's place on NATS.」
type Link struct {
	conn   *nats.Conn
	key    string
	logger *zap.SugaredLogger

	open     context.Context // 「[Opus 5.6] ends as the node leaves, and with it every answer still being made」
	leave    context.CancelFunc
	answers  sync.WaitGroup
	hearing  []*nats.Subscription
	mu       sync.Mutex
	leaving  map[string]context.CancelFunc
	isClosed bool
}

// 「[Opus 5.6] Answer is what a node answered.」
type Answer struct {
	Status int
	Body   []byte
}

// 「[Opus 5.6] ErrNowhere is a node that is not on NATS now.」
var ErrNowhere = errors.New("it is not on NATS")

func keyOf(did string) string { return strings.TrimPrefix(did, "did:key:") }

// 「[Opus 5.6] Open puts the node on the NATS at url under did, signing with key. A NATS that is off is」
// 「[Opus 5.6] dialed again until it answers: a node starts without it.」
func Open(url, did string, key ed25519.PrivateKey, logger *zap.SugaredLogger) (*Link, error) {
	public, ok := key.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("the node's key holds no public half")
	}
	named, err := nkeys.Encode(nkeys.PrefixByteUser, public)
	if err != nil {
		return nil, errors.Wrap(err, "the node's key is not one NATS writes")
	}
	conn, err := nats.Connect(url,
		nats.Name("QNTX "+did),
		nats.Nkey(string(named), func(nonce []byte) ([]byte, error) { return ed25519.Sign(key, nonce), nil }),
		nats.CustomInboxPrefix(answered+keyOf(did)),
		nats.RetryOnFailedConnect(true), nats.MaxReconnects(-1),
		nats.ConnectHandler(func(c *nats.Conn) { logger.Infow("The node is on NATS", "at", c.ConnectedUrlRedacted()) }),
		nats.ReconnectHandler(func(c *nats.Conn) { logger.Infow("The node is on NATS again", "at", c.ConnectedUrlRedacted()) }),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) { logger.Errorw("The node is off NATS", "error", err) }),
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

// 「[Opus 5.6] closeWithin is how long an answer being made may take to stop once the node leaves.」
const closeWithin = 5 * time.Second

// 「[Opus 5.6] Close takes the node off NATS: it hears nothing more, what it was answering is stopped,」
// 「[Opus 5.6] and what reads the node's stores has let go of them when Close returns.」
func (l *Link) Close() {
	l.mu.Lock()
	l.isClosed = true
	l.mu.Unlock()
	for _, sub := range l.hearing {
		if err := sub.Unsubscribe(); err != nil && !errors.Is(err, nats.ErrConnectionClosed) {
			l.logger.Errorw("The node still hears on NATS as it leaves", "subject", sub.Subject, "error", err)
		}
	}
	l.leave()
	stopped := make(chan struct{})
	go func() { l.answers.Wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(closeWithin):
		l.logger.Errorw("An answer over NATS went on after the node left", "waited", closeWithin)
	}
	l.conn.Close()
}

// 「[Opus 5.6] Serve answers what is asked of this node with served, which holds the gate.」
func (l *Link) Serve(served http.Handler) error {
	room := make(chan struct{}, atOnce)
	hears, err := l.conn.Subscribe(asked+l.key, func(m *nats.Msg) {
		if m.Reply == "" {
			l.logger.Errorw("Something was asked over NATS with nowhere to answer it", "path", m.Header.Get(pathHeader))
			return
		}
		// 「[Opus 5.6] The asker's time runs from here, not from when its turn comes.」
		ctx, leave := context.WithCancel(l.open)
		if within, err := time.ParseDuration(m.Header.Get(withinHeader)); err == nil {
			ctx, leave = context.WithTimeout(l.open, within)
		}
		l.mu.Lock()
		if l.isClosed {
			l.mu.Unlock()
			leave()
			return
		}
		l.leaving[m.Reply] = leave
		l.answers.Add(1)
		l.mu.Unlock()
		go func() {
			defer l.answers.Done()
			defer func() {
				l.mu.Lock()
				delete(l.leaving, m.Reply)
				l.mu.Unlock()
				leave()
			}()
			select {
			case room <- struct{}{}:
				defer func() { <-room }()
			case <-ctx.Done():
				return
			}
			l.answer(ctx, m, served)
		}()
	})
	if err != nil {
		return errors.Wrap(err, "the node does not answer on NATS")
	}
	l.hearing = append(l.hearing, hears)
	leaves, err := l.conn.Subscribe(left+l.key, func(m *nats.Msg) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if leave, waiting := l.leaving[string(m.Data)]; waiting {
			leave()
		}
	})
	if err != nil {
		return errors.Wrap(err, "the node does not hear who left on NATS")
	}
	l.hearing = append(l.hearing, leaves)
	return nil
}

// 「[Opus 5.6] answer sends what served answers m, a part as soon as there is one. It stops when the」
// 「[Opus 5.6] asker left, and when it has sent all the asker reads.」
func (l *Link) answer(ctx context.Context, m *nats.Msg, served http.Handler) {
	path := m.Header.Get(pathHeader)
	ctx, enough := context.WithCancel(ctx)
	defer enough()
	out := &sent{header: http.Header{}, most: -1, enough: enough, send: func(part *nats.Msg) error {
		part.Subject = m.Reply
		return l.conn.PublishMsg(part)
	}}
	if most, err := strconv.ParseInt(m.Header.Get(mostHeader), 10, 64); err == nil {
		out.most = most + 1 // 「[Opus 5.6] One more, so the asker sees it is too much.」
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://nats"+path, nil)
	if err != nil {
		http.Error(out, "what was asked is no path: "+err.Error(), http.StatusBadRequest)
	} else {
		r.RequestURI, r.RemoteAddr = path, "nats"
		r.Header.Set("Authorization", m.Header.Get("Authorization"))
		l.serve(served, out, r)
	}
	if ctx.Err() != nil && !out.last {
		return // 「[Opus 5.6] Nobody waits for it.」
	}
	if err := out.end(); err != nil {
		l.logger.Errorw("An answer did not go onto NATS", "path", path, "error", err)
	}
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
// 「[Opus 5.6] this one is not now: nothing was sent then, and it can be asked another way.」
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
		if said := part.Header.Get(statusHeader); said != "" {
			if got.Status, err = strconv.Atoi(said); err != nil {
				return Answer{}, errors.Newf("it answered with the status %q", said)
			}
		}
		if part.Header.Get(brokeHeader) != "" {
			return Answer{}, errors.New("it broke as it was answered, part of the way through")
		}
		// 「[Opus 5.6] One past most, and no more of it is held.」
		got.Body = append(got.Body, part.Data[:min(int64(len(part.Data)), most+1-int64(len(got.Body)))]...)
		if int64(len(got.Body)) > most || part.Header.Get(lastHeader) != "" {
			return got, nil
		}
	}
}

// 「[Opus 5.6] sent is an answer as it goes onto NATS: a full part is sent as it fills, so the node」
// 「[Opus 5.6] holds one part of an answer and never the whole.」
type sent struct {
	header http.Header
	status int
	part   []byte
	most   int64 // 「[Opus 5.6] The most the asker reads; below 0 it named none.」
	size   int64
	begun  bool // 「[Opus 5.6] a part went, and the status with it」
	last   bool // 「[Opus 5.6] the last part went」
	failed error
	enough context.CancelFunc
	send   func(*nats.Msg) error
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
		n := min(len(b), partBytes-len(w.part))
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
		if len(w.part) == partBytes {
			if err := w.put(nats.Header{}); err != nil {
				return wrote, err
			}
		}
	}
	return wrote, nil
}

// 「[Opus 5.6] errTooMuch is told to whoever writes on after the asker has all it reads.」
var errTooMuch = errors.New("the asker reads no more than this")

func (w *sent) put(header nats.Header) error {
	if !w.begun {
		w.WriteHeader(http.StatusOK)
		header.Set(statusHeader, strconv.Itoa(w.status))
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
	if w.last || w.failed != nil {
		return
	}
	w.part = nil
	if w.begun {
		w.last = true
		w.failed = w.put(nats.Header{brokeHeader: {"1"}, lastHeader: {"1"}})
		return
	}
	w.header, w.status, w.size = http.Header{}, 0, 0
	http.Error(w, "it broke as it was answered", http.StatusInternalServerError)
}
