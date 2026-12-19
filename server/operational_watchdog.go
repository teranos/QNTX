package server

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/teranos/QNTX/internal/sacred"
	"github.com/teranos/QNTX/internal/sqlclose"
	"github.com/teranos/QNTX/plugin/grpc/services"
	errors "github.com/teranos/sacred-error"
)

// How often the node asks whether it can still read what it cannot run without.
const operationalCheckInterval = 5 * time.Second

// operationalPatience is how long the node waits on the operational store, and
// what it says while it waits.
//
// "make it so that we can take up to a minute before it decides to die,
// But 3+ sec is sentry, and QNTX should send an email at 10 sec, 20 sec, 30 sec
// up to a minute. And also an email if it recovered back to below 3 sec and how
// long it took."
// "its not indicated to me, which node its talking about"
// nodeNamed is which node a mail about this one is about: auth.rp_id, the
// name the mail is already sent from.
func (s *QNTXServer) nodeNamed() string {
	if s.nodeName == "" {
		return "a node with no rp_id"
	}
	return s.nodeName
}

type operationalPatience struct {
	every     time.Duration // How often the store is asked.
	sentry    time.Duration // A wait this long is an issue in Sentry.
	mailEvery time.Duration // ROOT is mailed each time the wait grows by this.
	// "i dont think i need to receive it more often than once per 20 min"
	mailAtMost time.Duration // No second mail about a wait within this of the last.
	die        time.Duration // A wait this long ends the process.
	lastWords  time.Duration // How long the mail saying so may take before it does.
}

var operationalPatienceDefault = operationalPatience{
	every:      operationalCheckInterval,
	sentry:     3 * time.Second,
	mailEvery:  10 * time.Second,
	mailAtMost: 20 * time.Minute,
	die:        time.Minute,
	lastWords:  10 * time.Second,
}

// WatchOperationalStore ends the process when the operational store stops being
// readable. Passkeys, jobs, schedules and the canvas live there, so a node that
// cannot read it is a port that answers rather than a node.
//
// A store that answers slowly is still one the node runs on, and a restart
// serves nothing while it boots, so a slow store is waited on for up to a
// minute before it is given up on.
func (s *QNTXServer) WatchOperationalStore(stop func(reason error)) {
	var root atomic.Pointer[services.MailRecipient]
	s.watchOperationalStore(stop, operationalPatienceDefault, wallClock{}, &root)
}

// watchClock is the time the watch reads and waits on.
type watchClock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// wallClock is the time the node runs on.
type wallClock struct{}

func (wallClock) Now() time.Time                         { return time.Now() }
func (wallClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// watchOperationalStore keeps the ROOT User it mails in root, once read.
func (s *QNTXServer) watchOperationalStore(stop func(reason error), p operationalPatience, clock watchClock, root *atomic.Pointer[services.MailRecipient]) {
	// ROOT is read while the store answers: the Users are in the store that is
	// being waited on, so reading them when it does not answer waits too.
	sacred.Go("operational.root", func() { s.rememberRoot(root, p.every, clock) })

	own := s.watchConnection()
	if own != nil {
		defer func() { sqlclose.Log(own.conn.Close(), s.logger, "the watch's connection to the operational store") }()
		s.storeOwn.Store(own)
		defer s.storeOwn.Store(nil)
	}
	var queued bool                // What asks the store waits for a connection to it, and that was said.
	var waitedBefore time.Duration // What the pool's callers had waited in all at the last tick.

	var stalled time.Time // When the store stopped answering within p.sentry; zero while it does.
	var longest time.Duration
	var told bool            // ROOT was mailed that the store is not answering, so is mailed when it does.
	var lastMailed time.Time // When ROOT was last mailed about a wait; the next is p.mailAtMost on.
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-clock.After(p.every):
		}

		asked := clock.Now()
		took, mailed, err := s.askOperationalStore(p, clock, asked, own, root.Load, &lastMailed)
		told = told || mailed
		if s.ctx.Err() != nil {
			return
		}

		if err != nil {
			s.logger.Errorw("the operational store is unreadable; QNTX cannot function",
				"error", err,
				"waited", took,
				"holds", "passkeys, jobs, schedules, canvas",
			)
			if errors.Is(err, context.DeadlineExceeded) {
				s.lastWords(p, root.Load(), stalledMail(s.nodeNamed(), took, p, s.operationalPool(), s.turnedAway(), true))
			}
			stop(err)
			return
		}

		if own != nil {
			queued, waitedBefore = s.sayTheQueue(p, queued, waitedBefore)
		}

		if took >= p.sentry {
			if stalled.IsZero() {
				stalled = asked
			}
			longest = max(longest, took)
			continue
		}
		var lifted []string
		if s.shed != nil {
			lifted = s.shed.Lift()
		}
		if !stalled.IsZero() {
			answered := asked.Add(took)
			s.logger.Infow("The operational store answers within the time again",
				"within", p.sentry, "since", stalled, "took", answered.Sub(stalled), "longest_wait", longest,
				"let_back_in", lifted)
			if told {
				s.mailRoot(root.Load(), recoveredMail(s.nodeNamed(), stalled, answered, longest, lifted, p))
			}
			stalled, longest, told = time.Time{}, 0, false
		}
	}
}

// 「[Fable 5.2, Opus 5.5] storeConnection is a connection to the operational store that only questions」
// 「[Fable 5.2, Opus 5.5] of whether it answers are asked on, one at a time.」
type storeConnection struct {
	conn  *sql.Conn
	asked chan struct{}
}

// 「[Fable 5.2, Opus 5.5] watchConnection is the connection the watch asks the store on, one more than」
// 「[Fable 5.2, Opus 5.5] the pool had, so that what used the pool has what it had.」
//
// 「[Fable 5.2] On k, 2026-12-18, the node ended itself seven times in forty minutes with the」
// 「[Fable 5.2] store answering. Its four connections were held by keepIssues, keepErrors, the」
// 「[Fable 5.2] room comments' outbox and the watcher queue, each waiting for the one write a」
// 「[Fable 5.2] build on the same disk had made slow, and the watch's question waited for a」
// 「[Fable 5.2] connection behind 40 others for the minute (k.sbvh.nl k-down-h006). The store」
// 「[Fable 5.2] was never asked: the question ended at the pool.」
//
// 「[Fable 5.2, Opus 5.5] A store opened with one connection has none to spare, and is asked through」
// 「[Fable 5.2, Opus 5.5] the pool as before.」
func (s *QNTXServer) watchConnection() *storeConnection {
	had := s.nodeDB.Stats().MaxOpenConnections
	if had == 1 {
		return nil
	}
	if had > 1 {
		s.nodeDB.SetMaxOpenConns(had + 1)
	}
	own, err := s.nodeDB.Conn(s.ctx)
	if err != nil {
		s.logger.Errorw("The watch has no connection of its own to the operational store, and asks through the pool",
			"error", err, "pool", s.operationalPool().String())
		return nil
	}
	// 「[Opus 5.5] A connection of the pool's is not one of the store's: the driver reads every one through」
	// 「[Opus 5.5] the store's read connections. This one reads through the one nothing else does.」
	if err := own.Raw(func(c any) error {
		if r, ok := c.(interface{ Reserve() }); ok {
			r.Reserve()
		}
		return nil
	}); err != nil {
		s.logger.Errorw("The watch's connection to the operational store was not reserved, and waits behind every read", "error", err)
	}
	return &storeConnection{conn: own, asked: make(chan struct{}, 1)}
}

// 「[Fable 5.2, Opus 5.5] askTheStore asks the operational store what it holds, which opens a read on」
// 「[Fable 5.2, Opus 5.5] it. Through the pool the question is whether a connection comes free: the」
// 「[Fable 5.2, Opus 5.5] driver has no ping, and nothing is asked of the store.」
func (s *QNTXServer) askTheStore(ctx context.Context, own *storeConnection) error {
	if own == nil {
		return s.nodeDB.PingContext(ctx)
	}
	// 「[Fable 5.2, Opus 5.5] One question at a time: health asks on this connection too.」
	select {
	case own.asked <- struct{}{}:
		defer func() { <-own.asked }()
	case <-ctx.Done():
		return ctx.Err()
	}
	var tables int
	return own.conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master").Scan(&tables)
}

// 「[Fable 5.2, Opus 5.5] sayTheQueue says when what asks the store has waited p.sentry or more for a」
// 「[Fable 5.2, Opus 5.5] connection since the last tick, and when that is over. The store answering」
// 「[Fable 5.2, Opus 5.5] the watch says nothing of them, and they are who a request waits behind.」
func (s *QNTXServer) sayTheQueue(p operationalPatience, queued bool, before time.Duration) (bool, time.Duration) {
	pool := s.operationalPool()
	waited := pool.stats.WaitDuration - before
	switch {
	case waited >= p.sentry && !queued:
		s.logger.Errorw("What asks the operational store waits for a connection to it",
			"waited_since_last_asked", waited, "pool", pool.String(), "in_the_pool", inThePool())
		return true, pool.stats.WaitDuration
	case waited == 0 && queued:
		s.logger.Infow("What asks the operational store has a connection again", "pool", pool.String())
		return false, pool.stats.WaitDuration
	}
	return queued, pool.stats.WaitDuration
}

// 「[Fable 5.2, Opus 5.5] askOperationalStore asks the operational store and waits up to p.die for」
// the answer, saying so at p.sentry and mailing ROOT every p.mailEvery. It says
// whether ROOT was mailed.
func (s *QNTXServer) askOperationalStore(p operationalPatience, clock watchClock, asked time.Time, own *storeConnection, root func() *services.MailRecipient, lastMailed *time.Time) (time.Duration, bool, error) {
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()

	answered := make(chan error, 1)
	sacred.Go("operational.ping", func() {
		var err error
		defer func() { answered <- err }()
		defer sacred.Recovered("operational.ping", &err)
		err = s.askTheStore(ctx, own)
	})

	die := clock.After(p.die)
	sentry := clock.After(p.sentry)
	mail := clock.After(p.mailEvery)
	mailed := false
	for {
		select {
		case err := <-answered:
			return clock.Now().Sub(asked), mailed, err
		case <-die:
			return clock.Now().Sub(asked), mailed, errors.Wrapf(context.DeadlineExceeded, "the operational store did not answer in %s", p.die)
		case <-sentry:
			s.turnAwayHeaviest()
			s.logger.Errorw("The operational store has not answered for "+p.sentry.String(),
				"asked_at", asked, "pool", s.operationalPool().String(), "dies_at", p.die,
				"turned_away", s.turnedAway(), "in_the_pool", inThePool())
		case <-mail:
			mail = clock.After(p.mailEvery)
			waited := clock.Now().Sub(asked)
			if waited >= p.die {
				continue
			}
			s.turnAwayHeaviest()
			// A wait inside the window of the last mail is logged above and
			// turned away here; it is not another mail.
			if !lastMailed.IsZero() && clock.Now().Sub(*lastMailed) < p.mailAtMost {
				continue
			}
			s.mailRoot(root(), stalledMail(s.nodeNamed(), waited, p, s.operationalPool(), s.turnedAway(), false))
			*lastMailed = clock.Now()
			mailed = true
		}
	}
}

// turnAwayHeaviest has the gate turn away the token that sent the most since
// the store last answered in time, and says who.
func (s *QNTXServer) turnAwayHeaviest() {
	if s.shed == nil {
		return
	}
	label, sent, found := s.shed.Heaviest()
	if !found {
		return
	}
	s.logger.Warnw("The operational store is slow; the token that sends the most is turned away until it is not",
		"token", label, "requests", sent)
}

// turnedAway is who the gate is turning away, by label.
func (s *QNTXServer) turnedAway() []string {
	if s.shed == nil {
		return nil
	}
	return s.shed.Turned()
}

// operationalPool is where the connections to the operational store are, and
// who holds its write lock. Neither asks the store anything.
type operationalPool struct {
	stats  sql.DBStats
	holder string
	held   time.Duration
}

func (s *QNTXServer) operationalPool() operationalPool {
	pool := operationalPool{stats: s.nodeDB.Stats()}
	if s.writeLockInspector != nil {
		pool.holder, pool.held = s.writeLockInspector.WriteHolderInfo()
	}
	return pool
}

func (p operationalPool) String() string {
	said := fmt.Sprintf("%d of %d connections in use, %d idle; %d waits for one, %s waited in all",
		p.stats.InUse, p.stats.MaxOpenConnections, p.stats.Idle, p.stats.WaitCount, p.stats.WaitDuration.Round(time.Millisecond))
	if p.holder != "" {
		said += fmt.Sprintf("; the write lock held by %s for %s", p.holder, p.held.Round(time.Millisecond))
	}
	return said
}

// rememberRoot reads the ROOT User every tick until there is one to mail.
func (s *QNTXServer) rememberRoot(root *atomic.Pointer[services.MailRecipient], every time.Duration, clock watchClock) {
	for {
		if s.authHandler != nil {
			u, found, err := s.authHandler.RootUser()
			if err == nil && found {
				recipient := services.UserRecipient(u)
				root.Store(&recipient)
				return
			}
		}
		select {
		case <-s.ctx.Done():
			return
		case <-clock.After(every):
		}
	}
}

// mailRoot mails ROOT off the watch, so a slow transport does not hold the
// watch up; a mail that cannot go says why.
func (s *QNTXServer) mailRoot(root *services.MailRecipient, m services.NodeMail) {
	if root == nil {
		s.logger.Errorw("The operational store is not answering in time and ROOT is not mailed: no ROOT is known",
			"mail", m.Subject)
		return
	}
	to := *root
	sacred.Go("operational.mail", func() {
		if _, _, err := s.nodeMailer.SendAsNodeTo(s.ctx, to, m); err != nil {
			s.logger.Errorw("ROOT was not mailed about the operational store", "mail", m.Subject, "user", to.ID, "error", err)
		}
	})
}

// lastWords mails ROOT that the node stops, and waits at most p.lastWords for
// it: past that the process ends with the mail unsent.
func (s *QNTXServer) lastWords(p operationalPatience, root *services.MailRecipient, m services.NodeMail) {
	if root == nil {
		s.mailRoot(root, m)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), p.lastWords)
	defer cancel()
	sent := make(chan error, 1)
	to := *root
	sacred.Go("operational.last_words", func() {
		var err error
		defer func() { sent <- err }()
		defer sacred.Recovered("operational.last_words", &err)
		_, _, err = s.nodeMailer.SendAsNodeTo(ctx, to, m)
	})
	select {
	case err := <-sent:
		if err != nil {
			s.logger.Errorw("ROOT was not mailed that the node stops", "user", to.ID, "error", err)
		}
	case <-ctx.Done():
		s.logger.Errorw("ROOT was not mailed that the node stops: the mail took too long",
			"user", to.ID, "waited", p.lastWords)
	}
}

// stalledMail is the mail a wait on the operational store is, to ROOT.
func stalledMail(node string, waited time.Duration, p operationalPatience, pool operationalPool, turned []string, dies bool) services.NodeMail {
	waited = waited.Truncate(time.Second)
	var text strings.Builder
	subject := fmt.Sprintf("%s: The operational store has not answered for %s", node, waited)
	if dies {
		subject = fmt.Sprintf("%s: QNTX stops: the operational store has not answered for %s", node, waited)
		fmt.Fprintf(&text, "On %s, the operational store has not answered for %s, so the node stops.\n\n", node, waited)
	} else {
		fmt.Fprintf(&text, "On %s, the operational store has not answered for %s.\n", node, waited)
		fmt.Fprintf(&text, "The node stops if it has not answered at %s.\n", p.die)
		fmt.Fprintf(&text, "Another wait within %s of this mail is not mailed.\n\n", p.mailAtMost)
	}
	fmt.Fprintf(&text, "It holds the passkeys, jobs, schedules and canvas.\n\n%s\n", pool)
	if len(turned) > 0 {
		fmt.Fprintf(&text, "\nTurned away until it answers in time: %s\n", strings.Join(turned, ", "))
	}
	return services.DrawnNodeMail("operational.stalled", subject, text.String())
}

// recoveredMail is the mail saying the operational store answers in time again.
func recoveredMail(node string, stalled, answered time.Time, longest time.Duration, lifted []string, p operationalPatience) services.NodeMail {
	took := answered.Sub(stalled).Round(time.Second)
	var text strings.Builder
	fmt.Fprintf(&text, "On %s, the operational store answers within %s again.\n\n", node, p.sentry)
	fmt.Fprintf(&text, "It stopped doing so at %s and did again at %s: %s.\n",
		stalled.UTC().Format(time.RFC3339), answered.UTC().Format(time.RFC3339), took)
	fmt.Fprintf(&text, "The longest it kept the node waiting was %s.\n", longest.Round(time.Millisecond))
	if len(lifted) > 0 {
		fmt.Fprintf(&text, "\nLet back in: %s\n", strings.Join(lifted, ", "))
	}
	return services.DrawnNodeMail("operational.recovered", fmt.Sprintf("%s: The operational store answers again, after %s", node, took), text.String())
}
