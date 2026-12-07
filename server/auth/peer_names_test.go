package auth

import (
	"strings"
	"testing"
)

// "i say no two Nodes may hold the same name"
func TestNoTwoKeysHoldOneName(t *testing.T) {
	h := &Handler{}
	h.SetOwnName("Q", "did:key:z6MkQ")
	h.PeerSays("did:key:z6MkL", "l")
	h.PeerSays("did:key:z6MkK", "K")
	if why := h.PeerNameHeldBy("did:key:z6MkK"); why != "" {
		t.Fatalf("a name one key says was refused: %s", why)
	}

	h.PeerSays("did:key:z6MkOther", "K")
	for _, did := range []string{"did:key:z6MkK", "did:key:z6MkOther"} {
		if why := h.PeerNameHeldBy(did); !strings.Contains(why, "no two nodes hold one name") {
			t.Errorf("%s says K beside another key, and was not refused: %q", did, why)
		}
	}
	if why := h.PeerNameHeldBy("did:key:z6MkL"); why != "" {
		t.Errorf("l was refused for a clash it is not in: %s", why)
	}

	h.PeerSays("did:key:z6MkL", "Q")
	if why := h.PeerNameHeldBy("did:key:z6MkL"); !strings.Contains(why, "this node's own name") {
		t.Errorf("a peer saying this node's own name was not refused: %q", why)
	}
}
