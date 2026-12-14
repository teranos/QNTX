package auth

import (
	"sort"
	"strings"
	"sync"
)

// "i say no two Nodes may hold the same name"
// "A node's name is tied to it's identity"
//
// 「[Opus 5.5] A peer's name is what its own card says, signed by its key. A name said by two」
// 「[Opus 5.5] keys is held by neither: each peer saying it is refused here, and a peer saying」
// 「[Opus 5.5] this node's own name is refused while this node holds it.」

// peerNames is what each peer's signed card says it is called, by did:key,
// and this node's own name and key.
type peerNames struct {
	mu      sync.Mutex
	ownName string
	ownDID  string
	said    map[string]string // did:key → the name its card says
}

// SetOwnName is this node's own name and key: a peer saying the name is refused.
func (h *Handler) SetOwnName(name, did string) {
	h.peerNames.mu.Lock()
	defer h.peerNames.mu.Unlock()
	h.peerNames.ownName, h.peerNames.ownDID = strings.TrimSpace(name), did
}

// PeerSays records the name a peer's card, signed by did, says.
func (h *Handler) PeerSays(did, name string) {
	h.peerNames.mu.Lock()
	defer h.peerNames.mu.Unlock()
	if h.peerNames.said == nil {
		h.peerNames.said = map[string]string{}
	}
	h.peerNames.said[did] = strings.TrimSpace(name)
}

// PeerNameHeldBy is why the peer did may not be reached by the name it says,
// or "" when no other key says it. Names are compared as written.
func (h *Handler) PeerNameHeldBy(did string) string {
	h.peerNames.mu.Lock()
	defer h.peerNames.mu.Unlock()
	name := h.peerNames.said[did]
	if name == "" {
		return ""
	}
	if name == h.peerNames.ownName && did != h.peerNames.ownDID {
		return "the card of " + did + " says it is " + name + ", which is this node's own name: no two nodes hold one name"
	}
	var others []string
	for other, said := range h.peerNames.said {
		if other != did && said == name {
			others = append(others, other)
		}
	}
	if len(others) == 0 {
		return ""
	}
	sort.Strings(others)
	return "the cards of " + did + " and " + strings.Join(others, ", ") + " each say " + name + ": no two nodes hold one name, so neither is reached by it"
}
