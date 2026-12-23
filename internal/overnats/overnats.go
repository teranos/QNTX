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
	left  = "qntx.left."  // 「[Opus 5.6] and the key of the node asked: whoever asked waits no more」

	pathHeader   = "Qntx-Path"
	withinHeader = "Qntx-Within"
	statusHeader = "Qntx-Status"
	lastHeader   = "Qntx-Last"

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

	mu      sync.Mutex
	leaving map[string]context.CancelFunc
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
	return &Link{conn: conn, key: keyOf(did), logger: logger, leaving: map[string]context.CancelFunc{}}, nil
}

// 「[Opus 5.6] Close takes the node off NATS.」
func (l *Link) Close() { l.conn.Close() }

// 「[Opus 5.6] Serve answers what is asked of this node with served, which holds the gate.」
func (l *Link) Serve(served http.Handler) error {
	room := make(chan struct{}, atOnce)
	if _, err := l.conn.Subscribe(asked+l.key, func(m *nats.Msg) {
		ctx, leave := context.WithCancel(context.Background())
		l.mu.Lock()
		l.leaving[m.Reply] = leave
		l.mu.Unlock()
		go func() {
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
	}); err != nil {
		return errors.Wrap(err, "the node does not answer on NATS")
	}
	if _, err := l.conn.Subscribe(left+l.key, func(m *nats.Msg) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if leave, waiting := l.leaving[string(m.Data)]; waiting {
			leave()
		}
	}); err != nil {
		return errors.Wrap(err, "the node does not hear who left on NATS")
	}
	return nil
}

func (l *Link) answer(ctx context.Context, m *nats.Msg, served http.Handler) {
	if within, err := time.ParseDuration(m.Header.Get(withinHeader)); err == nil {
		var done context.CancelFunc
		ctx, done = context.WithTimeout(ctx, within)
		defer done()
	}
	out := &written{header: http.Header{}}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://nats"+m.Header.Get(pathHeader), nil)
	if err != nil {
		http.Error(out, "what was asked is no path: "+err.Error(), http.StatusBadRequest)
	} else {
		r.RequestURI, r.RemoteAddr = m.Header.Get(pathHeader), "nats"
		r.Header.Set("Authorization", m.Header.Get("Authorization"))
		l.serve(served, out, r)
	}
	if ctx.Err() != nil {
		return // 「[Opus 5.6] Nobody waits for it.」
	}
	body := out.body
	for first := true; first || len(body) > 0; first = false {
		n := min(len(body), partBytes)
		part := &nats.Msg{Subject: m.Reply, Header: nats.Header{}, Data: body[:n]}
		body = body[n:]
		if first {
			part.Header.Set(statusHeader, strconv.Itoa(out.said()))
		}
		if len(body) == 0 {
			part.Header.Set(lastHeader, "1")
		}
		if err := l.conn.PublishMsg(part); err != nil {
			l.logger.Errorw("An answer did not go onto NATS", "path", r.URL.Path, "error", err)
			return
		}
	}
}

// 「[Opus 5.6] serve is served's answer. One that breaks breaks alone, as it does under net/http.」
func (l *Link) serve(served http.Handler, out *written, r *http.Request) {
	defer func() {
		if broke := recover(); broke != nil {
			l.logger.Errorw("What was asked over NATS broke as it was answered", "path", r.URL.Path, "error", broke)
			*out = written{header: http.Header{}}
			http.Error(out, "it broke as it was answered", http.StatusInternalServerError)
		}
	}()
	served.ServeHTTP(out, r)
}

// 「[Opus 5.6] Ask asks the node of did one GET of path under authorization, for as long as ctx lasts, and」
// 「[Opus 5.6] reads at most most bytes and one more. ErrNowhere when that node is not on NATS.」
func (l *Link) Ask(ctx context.Context, did, path, authorization string, most int64) (Answer, error) {
	inbox := l.conn.NewInbox()
	answers, err := l.conn.SubscribeSync(inbox)
	if err != nil {
		return Answer{}, errors.Wrap(err, "nothing to be answered on")
	}
	defer func() { _ = answers.Unsubscribe() }()
	out := &nats.Msg{Subject: asked + keyOf(did), Reply: inbox, Header: nats.Header{}}
	out.Header.Set(pathHeader, path)
	out.Header.Set("Authorization", authorization)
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
		got.Body = append(got.Body, part.Data...)
		if int64(len(got.Body)) > most || part.Header.Get(lastHeader) != "" {
			return got, nil
		}
	}
}

// 「[Opus 5.6] written is an answer held until it is sent.」
type written struct {
	header http.Header
	status int
	body   []byte
}

var _ http.ResponseWriter = (*written)(nil)

func (w *written) Header() http.Header { return w.header }

func (w *written) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *written) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	w.body = append(w.body, b...)
	return len(b), nil
}

func (w *written) said() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}
