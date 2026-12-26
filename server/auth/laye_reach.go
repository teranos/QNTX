package auth

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/governance"
)

// 「[Fable 5.2] here is this node, as the layer that makes and receives Errors in auth.」
var here = errors.From("qntx")

// "i dont want to do it. i am pleasing begging for it to be via ag and live activity via laye"
//
// A reach line on a peer is ROOT's decision. Asked for by an agent, it waits
// on the person in laye's collection; once the person approves it there, laye
// asks this node, its primary, to write it on the peer as that person. The
// peer admits the primary's word for them (signed.go, carriedGrant).

// layeReachPath is where laye asks this node to write an approved reach line on a peer.
const layeReachPath = "/auth/laye/reach"

// layeReachWithin is how long the peer is given to write the line.
var layeReachWithin = 15 * time.Second

// layeReach is what laye asks: who approved it, the peer, and the line.
type layeReach struct {
	Person string `json:"person"`
	Peer   string `json:"peer"`
	Path   string `json:"path"`
	To     string `json:"to"`
}

func (h *Handler) handleLayeReach(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.writeError(w, r, http.StatusMethodNotAllowed, governance.Say("answers-post-3", "laye-reach-path", layeReachPath), nil)
		return
	}
	now := time.Now()
	if err := h.layeAsking(r, now); err != nil {
		h.writeError(w, r, http.StatusUnauthorized, err.Error(), nil)
		return
	}
	var asked layeReach
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<14)).Decode(&asked); err != nil {
		h.writeErrorWhole(w, r, http.StatusBadRequest, governance.Say("laye-asks-person-peer-path-to"), shown{err})
		return
	}
	if asked.Person == "" || asked.Peer == "" || strings.TrimSpace(asked.Path) == "" || strings.TrimSpace(asked.To) == "" {
		h.writeErrorWhole(w, r, http.StatusBadRequest, governance.Say("person-peer-path-and-to-are-each"), nil)
		return
	}
	// 「[Opus 5.5] laye may name who approved it by the id it keeps for them (routeSaid).」
	if route, err := h.routeSaid(asked.Person); err != nil {
		h.writeErrorWhole(w, r, http.StatusServiceUnavailable, governance.Say("who-approved-it-was-not-read"), shown{err})
		return
	} else {
		asked.Person = route
	}
	// A reach line is ROOT's to write, here and on the peer.
	if h.levelOf(asked.Person) != LevelRoot {
		h.writeErrorWhole(w, r, http.StatusForbidden, governance.Say("is-not-root-here-and-a-reach", "person", asked.Person), nil)
		return
	}
	if own, err := h.ownDID(); err == nil && own == asked.Peer {
		h.writeErrorWhole(w, r, http.StatusNotFound, governance.Say("this-node-is-no-peer-of-its-own"), nil)
		return
	}
	peer, known := h.peerNamed(asked.Peer)
	if !known {
		h.writeErrorWhole(w, r, http.StatusNotFound, governance.Say("no-peer-is-called-2", "peer", asked.Peer), nil)
		return
	}
	// SUPER, minted by ROOT: what a peer lets write a reach line (roles.go, MayGrantRoles).
	signed, err := h.carriedSignature(asked.Person, "", LevelSuper, peer, peer.Namespaces, now)
	if err != nil {
		h.writeErrorWhole(w, r, http.StatusInternalServerError, err.Error(), nil)
		return
	}
	status, said, err := h.writeOnPeer(r, peer, signed, asked)
	if err != nil {
		h.attest(PredicateUnanswered, peer.Label, map[string]any{
			"asked": peer.Origin.String(), "doing": "write a reach line laye's person approved", "error": err.Error(),
		})
		h.writeErrorWhole(w, r, http.StatusBadGateway, governance.Say("did-not-answer-2", "label", peer.Label), shown{err})
		return
	}
	h.logger.Infow("A reach line approved at laye was written on a peer",
		"by", asked.Person, "peer", peer.Label, "path", asked.Path, "to", asked.To, "status", status)
	// "it means threaded through"
	// "each adding things only they can now"
	// 「[Fable 5.2] What the peer refused is received as the peer made it and passed on with」
	// 「[Fable 5.2] this node's one line. This is every hop: Receive, Pass, write.」
	if status >= http.StatusBadRequest {
		passed := errors.Pass(
			here.Receive(peer.Label+" POST /api/reach", string(said)),
			"carried the reach line "+asked.Person+" approved to "+peer.Label)
		said, err = json.Marshal(passed)
		if err != nil {
			// 「[agent] An Error that is not written is not dropped: it is kept whole in the」
			// 「[agent] log, and the person is answered with its id.」
			h.logger.Errorw("A peer's refusal was not passed on to laye",
				"peer", peer.Label, "passed", passed.Error(), "error", err)
			h.writeErrorWhole(w, r, http.StatusInternalServerError, governance.Say("what-refused-was-not-passed-on", "label", peer.Label, "id", passed.ID()), shown{err})
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(said); err != nil {
		h.logger.Errorw("laye was not told what the peer answered", "peer", peer.Label, "error", err)
	}
}

// writeOnPeer posts the line to the peer's reach, carried as the person.
func (h *Handler) writeOnPeer(r *http.Request, peer Client, signed string, asked layeReach) (int, []byte, error) {
	body, err := json.Marshal(map[string]string{"path": asked.Path, "to": asked.To})
	if err != nil {
		return 0, nil, errors.Wrap(err, "the line did not serialize")
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, strings.TrimSuffix(peer.Origin.String(), "/")+"/api/reach", bytes.NewReader(body))
	if err != nil {
		return 0, nil, errors.Wrap(err, "the request to the peer was not made")
	}
	req.Header.Set("Authorization", signed)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: layeReachWithin}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	said, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return 0, nil, errors.Wrap(err, "the peer's answer did not arrive")
	}
	return resp.StatusCode, said, nil
}
