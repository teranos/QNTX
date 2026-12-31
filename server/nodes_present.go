package server

import (
	"encoding/json"
	"sync"
	"time"
)

// "lease based node presence ?"
// "yeah, go ahead."
//
// 「[Opus 5.5] A node holds /nodes/<name> in the etcd its peers share, under a lease it」
// 「[Opus 5.5] renews while it runs. Etcd deletes the key once the node stops renewing it,」
// 「[Opus 5.5] so a key there is a node there, and a peer without one is away.」

// 「[Opus 5.5] presenceTTL is how long a node is present after its last renewal.」
const presenceTTL = 30 * time.Second

// 「[Opus 5.5] presenceEvery is how often a node renews its presence, and reads its peers'.」
const presenceEvery = 10 * time.Second

// 「[Opus 5.5] presenceKeeper is the node's /nodes/ in etcd.」
type presenceKeeper interface {
	// 「[Opus 5.5] Hold keeps name present as value while lease lives, and answers the lease」
	// 「[Opus 5.5] it is held under.」
	Hold(name string, value []byte, lease int64) (int64, error)
	// 「[Opus 5.5] Leave ends lease, and name with it.」
	Leave(lease int64) error
	// 「[Opus 5.5] Present is every node present, each by its name, as its value.」
	Present() (map[string][]byte, error)
}

// 「[Opus 5.5] nodePresence is what a node holding its presence says of itself.」
type nodePresence struct {
	DID       string `json:"did"`
	Origin    string `json:"origin,omitempty"`
	Ephemeral bool   `json:"ephemeral,omitempty"`
}

// 「[Opus 5.5] presentDIDs is the dids /nodes/ held at the last read, and when that was.」
type presentDIDs struct {
	mu   sync.Mutex
	dids map[string]bool
	// 「[Fable 5.2] names is the node each did was present as, at that read.」
	names map[string]string
	at    time.Time
}

// 「[Opus 5.5] known says whether did was present at a read within presenceTTL; known is」
// 「[Opus 5.5] false when no such read was made.」
func (p *presentDIDs) known(did string, now time.Time) (present, known bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dids == nil || now.Sub(p.at) > presenceTTL {
		return false, false
	}
	return p.dids[did], true
}

func (p *presentDIDs) read(held map[string][]byte, now time.Time) {
	dids := make(map[string]bool, len(held))
	names := make(map[string]string, len(held))
	for name, value := range held {
		var said nodePresence
		if json.Unmarshal(value, &said) == nil && said.DID != "" {
			dids[said.DID] = true
			names[said.DID] = name
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dids, p.names, p.at = dids, names, now
}

// "A new machine should not need this by hand."
//
// 「[Fable 5.2] nodeOf is the node did was present as at a read within presenceTTL, and whether」
// 「[Fable 5.2] it was present as one.」
func (p *presentDIDs) nodeOf(did string, now time.Time) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.names == nil || now.Sub(p.at) > presenceTTL {
		return "", false
	}
	name, present := p.names[did]
	return name, present && name != ""
}

// 「[Opus 5.5] keepPresent holds this node present while it runs, and reads who else is,」
// 「[Opus 5.5] every presenceEvery; when it stops, its presence goes with it.」
//
// 「[Opus 5.6] What it answers is closed once etcd was first asked who is present.」
func (s *QNTXServer) keepPresent(keeper presenceKeeper) <-chan struct{} {
	asked := make(chan struct{})
	cfg := s.deps.cfg
	name, did := "", ""
	if cfg != nil {
		name = cfg.Node.Name
	}
	if s.nodeDID != nil {
		did = s.nodeDID.DID
	}
	var value []byte
	if name != "" && did != "" {
		said := nodePresence{DID: did}
		if cfg != nil {
			said.Origin, said.Ephemeral = cfg.Auth.PublicOrigin, cfg.Node.Ephemeral
		}
		value, _ = json.Marshal(said)
	}
	var lease int64
	failing := false
	pass := func() {
		if value != nil {
			held, err := keeper.Hold(name, value, lease)
			switch {
			case err != nil && !failing:
				failing = true
				s.logger.Warnw("This node's presence was not kept in etcd; it is asked again", "node", name, "error", err)
			case err == nil && failing:
				failing = false
				s.logger.Infow("This node's presence is kept in etcd again", "node", name)
			}
			if err == nil {
				lease = held
			}
		}
		held, err := keeper.Present()
		if err != nil {
			return
		}
		s.present.read(held, time.Now())
	}
	s.wg.Go("nodes.present", func() {
		pass()
		close(asked)
		ticker := time.NewTicker(presenceEvery)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				if lease != 0 {
					if err := keeper.Leave(lease); err != nil {
						s.logger.Warnw("This node's presence was not ended as it stopped; etcd ends it within its lease", "node", name, "error", err)
					}
				}
				return
			case <-ticker.C:
				pass()
			}
		}
	})
	return asked
}

// 「[Opus 5.5] peerPresent says whether the peer of did holds its presence; known is false」
// 「[Opus 5.5] while /nodes/ was not read within presenceTTL.」
func (s *QNTXServer) peerPresent(did string) (present, known bool) {
	return s.present.known(did, time.Now())
}
