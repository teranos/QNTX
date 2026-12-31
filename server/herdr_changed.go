package server

// "Phases 6 is really like the North Star here"
//
// "1:OK, 2:OK, 3:OK, 4:AGREED_BUT_THIS_IS_BIGGER, 5:OK, 6:OK_BUT_NOT_YOURS"
//
// A node says on NATS when its agents changed, as its feed hears it, and hears
// its peers say the same (overnats.AgentsChanged). What is said is that they
// changed and nothing of what: what the agents do is read through the node's
// own gate (herdr here).

import (
	"encoding/json"
	"time"

	"github.com/teranos/QNTX/internal/herdr"
	"github.com/teranos/QNTX/internal/overnats"
)

// agentsChangedHeard is when a node was last heard to say its agents changed,
// and its count.
type agentsChangedHeard struct {
	seq uint64
	at  time.Time
}

// sayAndHearAgentsChanged has the node say on link each time its agents
// change, from now until it stops, and hear its peers say theirs.
func (s *QNTXServer) sayAndHearAgentsChanged(link *overnats.Link) error {
	changed := s.coreFeeds.agentsTold()
	s.wg.Go("nats.agents.changed", func() {
		var seq uint64
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-changed:
			}
			seq++
			if err := link.AgentsChanged(seq); err != nil {
				s.logger.Errorw("The node's agents changed, and that was not said on NATS", "seq", seq, "error", err)
			}
		}
	})
	return link.HearAgentsChanged(s.heardAgentsChanged)
}

// heardAgentsChanged keeps that the node of did said its agents changed.
func (s *QNTXServer) heardAgentsChanged(did string, seq uint64) {
	s.agentsChangedOf.Store(did, agentsChangedHeard{seq: seq, at: time.Now()})
}

// agentsChangedAt is when the node of did was last heard to say its agents
// changed, or empty when it was not heard to since this node started.
func (s *QNTXServer) agentsChangedAt(did string) string {
	held, heard := s.agentsChangedOf.Load(did)
	if !heard {
		return ""
	}
	return held.(agentsChangedHeard).at.UTC().Format(time.RFC3339)
}

// agentsSaid is what herdr here says of the agents among one core's
// terminals, as one string, or why the core is not heard: when it is another,
// the node's agents changed.
func agentsSaid(terminals []herdr.Terminal, err error) string {
	if err != nil {
		return "unheard: " + err.Error()
	}
	said, err := json.Marshal(agentsIn(terminals, "", agentHomes{}))
	if err != nil {
		return "unsaid: " + err.Error()
	}
	return string(said)
}
