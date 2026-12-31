package server

// "And make a start on Phase four"
//
// 「[Opus 5.5] The node follows each core that serves it on one feed of its events」
// 「[Opus 5.5] (herdr.Feed): what waits on a person is shown on ROOT's phone when the」
// 「[Opus 5.5] core says it began to wait, from root's core and from the agents'.」

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/teranos/QNTX/internal/herdr"
)

// 「[Opus 5.5] coreFeed is one core the node follows, and its feed.」
type coreFeed struct {
	core herdr.Core
	feed *herdr.Feed
}

// 「[Opus 5.5] coreFeeds is every core the node follows.」
type coreFeeds struct {
	sync.Mutex
	held []coreFeed
	// 「[Opus 5.5] changed is told when the sessions that wait on a person may have」
	// 「[Opus 5.5] changed; one telling stands for any number until it is heard.」
	changed chan struct{}
	once    sync.Once
	// "Phases 6 is really like the North Star here"
	//
	// 「[Opus 5.5] agentsChanged is told when what herdr here says of the node's agents」
	// 「[Opus 5.5] may have changed; one telling stands for any number until it is heard.」
	agentsChanged chan struct{}
	agentsOnce    sync.Once
}

func (c *coreFeeds) told() chan struct{} {
	c.once.Do(func() { c.changed = make(chan struct{}, 1) })
	return c.changed
}

func (c *coreFeeds) agentsTold() chan struct{} {
	c.agentsOnce.Do(func() { c.agentsChanged = make(chan struct{}, 1) })
	return c.agentsChanged
}

// 「[Opus 5.5] followCore follows core on a feed of its own, from now until the node」
// 「[Opus 5.5] stops, and tells what waits on ROOT whenever who waits on a person changes.」
func (s *QNTXServer) followCore(core herdr.Core) {
	// 「[Opus 5.5] The node's one feed of the core: Room reads the same.」
	feed := herdr.FeedOf(core)
	s.coreFeeds.Lock()
	s.coreFeeds.held = append(s.coreFeeds.held, coreFeed{core: core, feed: feed})
	s.coreFeeds.Unlock()
	told, agentsTold := s.coreFeeds.told(), s.coreFeeds.agentsTold()
	s.wg.Go("herdr.feed.waits", func() {
		waiting, agents := "", ""
		for {
			changed := feed.Changed()
			terminals, err := feed.Terminals()
			if err == nil {
				if now := whoWaits(terminals); now != waiting {
					waiting = now
					select {
					case told <- struct{}{}:
					default:
					}
				}
			}
			if now := agentsSaid(terminals, err); now != agents {
				agents = now
				select {
				case agentsTold <- struct{}{}:
				default:
				}
			}
			select {
			case <-s.ctx.Done():
				return
			case <-changed:
			}
		}
	})
}

// 「[Opus 5.5] whoWaits names each agent's session that waits on a person, and since」
// 「[Opus 5.5] when: one that begins to wait anew is a change.」
func whoWaits(terminals []herdr.Terminal) string {
	waits := []string{}
	for _, t := range terminals {
		if t.Labels["qntx-session"] != "" && t.Blocked() {
			waits = append(waits, t.Name+"@"+strconv.FormatInt(t.StatusMS, 10))
		}
	}
	sort.Strings(waits)
	return strings.Join(waits, ",")
}

// 「[Opus 5.5] blockedSession is an agent's session that waits on a person, and the core」
// 「[Opus 5.5] that holds it, where it is answered.」
type blockedSession struct {
	herdr.Terminal
	core herdr.Core
	// 「[Opus 5.5] agents is whether it is in the agents' core: an agent of a namespace or」
	// 「[Opus 5.5] an element, not the Node Agent.」
	agents bool
}

// 「[Opus 5.5] coresServing is every core whose sessions are shown: root's, once it」
// 「[Opus 5.5] serves, and the agents', where the node keeps one. Each with its feed,」
// 「[Opus 5.5] where the node follows it.」
func (s *QNTXServer) coresServing() []coreFeed {
	cores := []coreFeed{}
	if s.herdrCore != nil {
		if hc, arrived, err := s.herdrCore.Now(); arrived && err == nil {
			cores = append(cores, coreFeed{core: herdr.Core{HC: hc}})
		}
	}
	if s.agentsCore && herdr.AgentsServing() {
		cores = append(cores, coreFeed{core: herdr.AgentsCore()})
	}
	s.coreFeeds.Lock()
	defer s.coreFeeds.Unlock()
	for i := range cores {
		for _, followed := range s.coreFeeds.held {
			if followed.core == cores[i].core {
				cores[i].feed = followed.feed
			}
		}
	}
	return cores
}

// 「[Opus 5.5] terminalsOf is every terminal of one core: as its feed last heard it, or,」
// 「[Opus 5.5] where the node does not follow it or its feed does not hear it now, as」
// 「[Opus 5.5] the core answers asked.」
func terminalsOf(ctx context.Context, c coreFeed) ([]herdr.Terminal, error) {
	if c.feed != nil {
		if terminals, err := c.feed.Terminals(); err == nil {
			return terminals, nil
		}
	}
	return c.core.Terminals(ctx)
}

// 「[Opus 5.5] blockedIn is each agent's session of terminals that waits on a person.」
func blockedIn(terminals []herdr.Terminal, core herdr.Core, agents bool) []blockedSession {
	blocked := []blockedSession{}
	for _, t := range slices.DeleteFunc(terminals, func(t herdr.Terminal) bool {
		return t.Labels["qntx-session"] == "" || !t.Blocked()
	}) {
		blocked = append(blocked, blockedSession{Terminal: t, core: core, agents: agents})
	}
	return blocked
}
