package auth

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/teranos/QNTX/internal/governance"
)

// "It's for our side to be diligent about."
//
// 「[Opus 5.6] A peer was answered as much as it asked for, and only this node's own pace at GitHub held it」
// 「[Opus 5.6] (githubPace, server/ci_pulse.go). One peer took every turn of that pace, 100 asks each five」
// 「[Opus 5.6] minutes from 15:35 to 17:15 UTC on 2026-12-30, and this node's own ci.watch waits for the same turns.」

// 「[Opus 5.6] peerAsksEvery is how often a peer may ask once peerAsksAtOnce are spent: under a third of githubPace,」
// 「[Opus 5.6] and three times what LinesEvery asks. A comet's build asks a few times at once, and then not.」
const (
	peerAsksEvery  = 10 * time.Second
	peerAsksAtOnce = 10
)

// 「[Opus 5.6] peerBudget is what each peer may still ask, by its did:key. It is asked only once a peer has」
// 「[Opus 5.6] proven itself, so nobody spends another's, and it holds no more than nodes.peers declares.」
type peerBudget struct {
	mu    sync.Mutex
	peers map[string]*rate.Limiter
}

// 「[Opus 5.6] spend takes one ask from did's budget at now, or answers how long until there is one. A」
// 「[Opus 5.6] refused ask takes nothing.」
func (b *peerBudget) spend(did string, now time.Time) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.peers == nil {
		b.peers = map[string]*rate.Limiter{}
	}
	left, known := b.peers[did]
	if !known {
		left = rate.NewLimiter(rate.Every(peerAsksEvery), peerAsksAtOnce)
		b.peers[did] = left
	}
	if left.AllowN(now, 1) {
		return 0
	}
	return time.Duration((1 - left.TokensAt(now)) * float64(peerAsksEvery))
}

// 「[Opus 5.6] withinBudget is whether asker may ask now; or the refusal written, a 429 that says when to」
// 「[Opus 5.6] come back, and false.」
func (h *Handler) withinBudget(w http.ResponseWriter, r *http.Request, budget *peerBudget, asker Client) bool {
	wait := budget.spend(asker.DID, time.Now())
	if wait <= 0 {
		return true
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	h.writeError(w, r, http.StatusTooManyRequests, governance.Say("this-peer-asks-more-than-its-budget"), nil)
	return false
}
