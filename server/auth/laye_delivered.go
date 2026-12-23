package auth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/governance"
)

// "yeah, because right now, i dont even see the outgoing towards node agent in ag right? yeah thats fucked up as well"
//
// What is said to this node's own agent is collected by laye, where the person
// sees it, beside everything else waiting on them. Released, or due, laye
// hands it back here, and the node runs it as the agent's turn.

// layeDeliveredPath is where laye hands what was released for this node's agent.
const layeDeliveredPath = "/auth/laye/delivered"

// LayeDelivered is one delivery laye hands: whose, by whom, and what is said,
// as the one thing laye made of what was collected.
type LayeDelivered struct {
	DID   string   `json:"did"`
	To    string   `json:"to"`
	From  string   `json:"from"`
	Says  string   `json:"says"`
	Tasks []string `json:"tasks"`
}

// SetLayeDelivered has the node run what laye hands for its agent, answering
// the Task its turn is.
func (h *Handler) SetLayeDelivered(run func(ctx context.Context, delivered LayeDelivered) (string, error)) {
	h.layeDelivered = run
}

// "no, laye should be the only way"
//
// 「[Fable 5.2] SetLayeHandedTo has the node take back what the laye it hands to released:」
// 「[Fable 5.2] key answers that laye's did:key, as the laye says it at its own origin.」
func (h *Handler) SetLayeHandedTo(key func(ctx context.Context) (string, error)) {
	h.layeHandedTo = key
}

// 「[Fable 5.2] layeHandingBack is whether a delivery is signed by the laye that collects」
// 「[Fable 5.2] for this node: the laye in front of it, or, with none in front, the laye」
// 「[Fable 5.2] am.toml names to hand to.」
func (h *Handler) layeHandingBack(r *http.Request, now time.Time) error {
	if h.laye != "" {
		return h.layeAsking(r, now)
	}
	if h.layeHandedTo == nil {
		return errors.New("no laye is in front of this node (laye.did), and it hands what is said to its agent to none (laye.origin)")
	}
	laye, err := h.layeHandedTo(r.Context())
	if err != nil {
		return err
	}
	return h.signedByLaye(r, now, laye)
}

func (h *Handler) handleLayeDelivered(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.writeError(w, r, http.StatusMethodNotAllowed, governance.Say("answers-post-2", "laye-delivered-path", layeDeliveredPath), nil)
		return
	}
	if err := h.layeHandingBack(r, time.Now()); err != nil {
		h.writeError(w, r, http.StatusUnauthorized, err.Error(), nil)
		return
	}
	if h.layeDelivered == nil {
		h.writeError(w, r, http.StatusServiceUnavailable, governance.Say("this-node-runs-no-agent-laye-delivers"), nil)
		return
	}
	var delivered LayeDelivered
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&delivered); err != nil {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("laye-hands-did-to-from-says-tasks"), shown{err})
		return
	}
	if delivered.DID == "" || strings.TrimSpace(delivered.Says) == "" {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("did-and-says-are-each-named"), nil)
		return
	}
	task, err := h.layeDelivered(r.Context(), delivered)
	if err != nil {
		h.writeError(w, r, http.StatusBadGateway, err.Error(), nil)
		return
	}
	h.logger.Infow("What laye released for this node's agent is said to it, as a Task", "to", delivered.To, "by", delivered.From, "task", task)
	h.writeJSON(w, http.StatusOK, map[string]string{"task": task})
}
