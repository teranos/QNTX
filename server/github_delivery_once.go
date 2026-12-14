package server

import (
	"net"
	"net/http"
	"sync"
)

// "According to how sacred error defines it"
// 「[Opus 5.5] A delivery is handled once. GitHub names each delivery (X-GitHub-Delivery), and a node a」
// 「[Opus 5.5] delivery is forwarded to is handed the same name. A delivery this node took arriving again is」
// 「[Opus 5.5] answered and not handled a second time, and that it arrived again is said where it is measured:」
// 「[Opus 5.5] here, once for each sender that sends one, with who sent it.」

// 「[Opus 5.5] deliveriesHeld is how many deliveries the node remembers having taken, newest kept.」
const deliveriesHeld = 10000

// 「[Opus 5.5] deliveriesTaken is each delivery this node took since it started, while it is among the」
// 「[Opus 5.5] newest deliveriesHeld. A delivery whose handling did not answer 2xx is forgotten, so that the」
// 「[Opus 5.5] delivery sent again is handled.」
type deliveriesTaken struct {
	mu     sync.Mutex
	taken  map[string]uint64
	order  []takenDelivery
	next   uint64
	saidOf map[string]bool
}

type takenDelivery struct {
	id  string
	seq uint64
}

// 「[Opus 5.5] take says whether id is a delivery this node has not taken, and takes it.」
func (d *deliveriesTaken) take(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.taken == nil {
		d.taken = map[string]uint64{}
	}
	if _, already := d.taken[id]; already {
		return false
	}
	d.next++
	d.taken[id] = d.next
	d.order = append(d.order, takenDelivery{id: id, seq: d.next})
	for len(d.order) > deliveriesHeld {
		oldest := d.order[0]
		d.order = d.order[1:]
		if d.taken[oldest.id] == oldest.seq {
			delete(d.taken, oldest.id)
		}
	}
	return true
}

// 「[Opus 5.5] forget gives id back: its handling did not answer 2xx, and the delivery sent again is handled.」
func (d *deliveriesTaken) forget(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.taken, id)
}

// 「[Opus 5.5] firstFrom says whether a sender, by its User-Agent, has not been said to send a delivery again」
// 「[Opus 5.5] before. Its address is not part of it: GitHub sends from many.」
func (d *deliveriesTaken) firstFrom(sender string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.saidOf == nil {
		d.saidOf = map[string]bool{}
	}
	if d.saidOf[sender] {
		return false
	}
	d.saidOf[sender] = true
	return true
}

// 「[Opus 5.5] deliverySender is who sent r, as r says it: its User-Agent and the address it came from. GitHub」
// 「[Opus 5.5] says GitHub-Hookshot; a node forwarding says Go's own.」
func deliverySender(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return r.UserAgent() + " at " + host
}

// 「[Opus 5.5] answeredStatus is the status a handler answered with, 200 when it wrote none.」
type answeredStatus struct {
	http.ResponseWriter
	status int
}

func (a *answeredStatus) WriteHeader(status int) {
	if a.status == 0 {
		a.status = status
	}
	a.ResponseWriter.WriteHeader(status)
}

func (a *answeredStatus) Write(b []byte) (int, error) {
	if a.status == 0 {
		a.status = http.StatusOK
	}
	return a.ResponseWriter.Write(b)
}

func (a *answeredStatus) answered() int {
	if a.status == 0 {
		return http.StatusOK
	}
	return a.status
}
