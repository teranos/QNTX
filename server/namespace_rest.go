package server

import (
	"time"

	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/server/namespaces"
)

// "I wonder if there is a way to make non system non default namespaces chill out sometimes if there isnt any activity for it, or make it share the process"
// "yes"

// 「[Opus 5.5] keepStanding registers a namespace's standing observer, taking off the one a」
// 「[Opus 5.5] start before registered, so a namespace started again watches once.」
func (s *QNTXServer) keepStanding(namespace string, here *standingObserver) {
	s.standingInMu.Lock()
	before := s.standingIn[namespace]
	if s.standingIn == nil {
		s.standingIn = map[string]*standingObserver{}
	}
	s.standingIn[namespace] = here
	s.standingInMu.Unlock()
	if before != nil {
		storage.UnregisterObserver(namespace, before)
	}
	storage.RegisterObserver(namespace, here)
}

// 「[Opus 5.5] stopNamespace stops what startNamespace started: its watcher engine and its」
// 「[Opus 5.5] standing observer. Called as a namespace closes, before what it holds is」
// 「[Opus 5.5] closed, so nothing it started reads a store that is gone.」
func (s *QNTXServer) stopNamespace(u *namespaces.Universe) {
	if u == nil {
		return
	}
	name := u.Name()
	s.enginesMu.Lock()
	engine := s.engines[name]
	delete(s.engines, name)
	s.enginesMu.Unlock()
	if engine != nil {
		storage.UnregisterObserver(name, engine)
		engine.Stop()
	}
	s.standingInMu.Lock()
	standing := s.standingIn[name]
	delete(s.standingIn, name)
	s.standingInMu.Unlock()
	if standing != nil {
		storage.UnregisterObserver(name, standing)
	}
	s.logger.Infow("A namespace stopped", "namespace", name)
}

// 「[Opus 5.5] restIdleNamespaces closes, once a minute, each namespace no door named for」
// 「[Opus 5.5] longer than idle, until the node stops. The next caller that names one」
// 「[Opus 5.5] opens and starts it again.」
func (s *QNTXServer) restIdleNamespaces(idle time.Duration) {
	every := time.Minute
	if idle < every {
		every = idle
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
			for _, name := range s.held.Rest(idle) {
				s.logger.Infow("A namespace rests: no door named it", "namespace", name, "idle", idle.String())
			}
		}
	}
}

// 「[Opus 5.5] startResting reads server.namespace_idle and, when it names a duration,」
// 「[Opus 5.5] rests the namespaces idle for that long. Unset, every namespace stays open.」
func (s *QNTXServer) startResting(said string) {
	if said == "" {
		s.logger.Infow("Namespaces do not rest: server.namespace_idle is not set")
		return
	}
	idle, err := time.ParseDuration(said)
	if err != nil || idle <= 0 {
		s.logger.Errorw("Namespaces do not rest: server.namespace_idle is not a duration above zero",
			"namespace_idle", said, "error", err)
		return
	}
	s.logger.Infow("Namespaces rest when idle", "namespace_idle", idle.String())
	s.wg.Go("server.restIdleNamespaces", func() { s.restIdleNamespaces(idle) })
}
