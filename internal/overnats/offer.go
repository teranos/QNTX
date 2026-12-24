package overnats

import (
	"context"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/micro"
	"github.com/teranos/QNTX/internal/sacred"
	errors "github.com/teranos/sacred-error"
	"go.opentelemetry.io/otel"
)

const (
	offered = "qntx.offered." // 「[Opus 5.6] and the name of the work」
	// 「[Opus 5.6] Every node that offers the same work stands in one queue group: NATS gives each piece」
	// 「[Opus 5.6] of it to one of them.」
	offering = "qntx"
	// 「[Opus 5.6] handedWithin is how long a piece of work may take that says no time of its own.」
	handedWithin = 30 * time.Second
)

// 「[Opus 5.6] ErrNobody is work no node on NATS offers now: nothing was done with it.」
var ErrNobody = errors.New("no node on NATS offers it")

// 「[Opus 5.6] Work is what a node does for another: authorization is how that one signed for itself.」
type Work func(ctx context.Context, authorization string, handed []byte) ([]byte, error)

// "but i dont want nodes to matter"
//
// 「[Opus 5.6] Offer has the node do the work called name for whichever node hands it over. Serve comes」
// 「[Opus 5.6] first: what is offered is part of the service the node is.」
func (l *Link) Offer(name string, work Work) error {
	if l.service == nil {
		return errors.Newf("%s is offered by a node that is no service on NATS yet", name)
	}
	err := l.service.AddEndpoint(name, micro.HandlerFunc(func(m micro.Request) { l.work(name, m, work) }),
		micro.WithEndpointSubject(offered+name), micro.WithEndpointQueueGroup(offering))
	return errors.Wrapf(err, "the node does not offer %s on NATS", name)
}

// 「[Opus 5.6] work does one piece beside the others. A node that leaves ends it first (Close).」
func (l *Link) work(name string, m micro.Request, work Work) {
	refuse := func(code, words string, why []byte) {
		if err := m.Error(code, words, why); err != nil {
			l.logger.Errorw("Who handed work over was not told what became of it", "work", name, "why", string(why), "error", err)
		}
	}
	l.mu.Lock()
	if l.isClosed {
		l.mu.Unlock()
		refuse(leavingCode, "the node is leaving", nil)
		return
	}
	l.answers.Add(1)
	l.mu.Unlock()
	within, err := time.ParseDuration(m.Headers().Get(withinHeader))
	if err != nil {
		within = handedWithin
	}
	sacred.Go("overnats."+name, func() {
		defer l.answers.Done()
		ctx, leave := context.WithTimeout(l.open, within)
		defer leave()
		done, err := work(otel.GetTextMapPropagator().Extract(ctx, tracing(m.Headers())),
			m.Headers().Get("Authorization"), m.Data())
		if err != nil {
			refuse("500", name+" was not done", []byte(err.Error()))
			return
		}
		if err := m.Respond(done); err != nil {
			l.logger.Errorw("Who handed work over was not told it is done", "work", name, "error", err)
		}
	})
}

// 「[Opus 5.6] HandOver has some node that offers the work called name do it, and is what that one」
// 「[Opus 5.6] answered. An error is that node's own. One message holds it: what is larger than NATS」
// 「[Opus 5.6] takes is refused here, and says so.」
func (l *Link) HandOver(ctx context.Context, name, authorization string, handed []byte) ([]byte, error) {
	if !l.conn.IsConnected() {
		return nil, errors.Wrap(ErrNobody, "this node is not on NATS now")
	}
	ctx, leave := context.WithTimeout(ctx, handedWithin)
	defer leave()
	out := &nats.Msg{Subject: offered + name, Header: nats.Header{}, Data: handed}
	out.Header.Set("Authorization", authorization)
	out.Header.Set(withinHeader, handedWithin.String())
	otel.GetTextMapPropagator().Inject(ctx, tracing(out.Header))
	done, err := l.conn.RequestMsgWithContext(ctx, out)
	if errors.Is(err, nats.ErrNoResponders) {
		return nil, ErrNobody
	}
	if err != nil {
		return nil, errors.Wrapf(err, "whether %s was done is not known, %d bytes of it handed over on NATS", name, len(handed))
	}
	switch code := done.Header.Get(micro.ErrorCodeHeader); code {
	case "":
		return done.Data, nil
	case leavingCode:
		return nil, errors.Wrap(ErrNobody, done.Header.Get(micro.ErrorHeader))
	default:
		return nil, errors.Newf("%s: %s", done.Header.Get(micro.ErrorHeader), done.Data)
	}
}
