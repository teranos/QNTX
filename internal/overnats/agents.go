package overnats

// "Phases 6 is really like the North Star here"
//
// "1:OK, 2:OK, 3:OK, 4:AGREED_BUT_THIS_IS_BIGGER, 5:OK, 6:OK_BUT_NOT_YOURS"
//
// A node says on NATS when its agents changed, as it happens, so another node
// hears it without asking again on a timer. Every node on the NATS may hear
// it, and the tablet gates nothing there: what is said is that they changed,
// and how many times since the node started. What the agents do is read
// through the node's own gate (herdr here).

import (
	"strconv"
	"strings"

	"github.com/nats-io/nats.go"
	errors "github.com/teranos/sacred-error"
)

// agentsChanged is where a node says its agents changed: and the key of that node.
const agentsChanged = "qntx.agents."

// AgentsChanged says on NATS that this node's agents changed, as the seq'th
// change since it started. A node off NATS says it once it is on again.
func (l *Link) AgentsChanged(seq uint64) error {
	return errors.Wrap(l.conn.Publish(agentsChanged+l.key, []byte(strconv.FormatUint(seq, 10))),
		"the node did not say on NATS that its agents changed")
}

// HearAgentsChanged has heard told each time another node on the NATS says
// its agents changed: that node's did, and the seq it said. What this node
// says itself is not heard. heard is told on NATS's own goroutine, one at a
// time.
func (l *Link) HearAgentsChanged(heard func(did string, seq uint64)) error {
	_, err := l.conn.Subscribe(agentsChanged+"*", func(m *nats.Msg) {
		key := strings.TrimPrefix(m.Subject, agentsChanged)
		if key == l.key {
			return
		}
		seq, err := strconv.ParseUint(string(m.Data), 10, 64)
		if err != nil {
			l.logger.Errorw("A node said on NATS that its agents changed, with no count that reads",
				"subject", m.Subject, "said", string(m.Data), "error", err)
			return
		}
		heard("did:key:"+key, seq)
	})
	return errors.Wrap(err, "the node does not hear on NATS when another node's agents change")
}
