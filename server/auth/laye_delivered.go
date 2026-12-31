package auth

import (
	"context"
	"encoding/json"
	stderrors "errors"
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
	// 「[Opus 5.6] Laye is the did:key of the laye that handed it, as its signature says, and never as the body does.」
	Laye string `json:"-"`
}

// SetLayeDelivered has the node run what laye hands for its agent, answering
// the Task its turn is.
func (h *Handler) SetLayeDelivered(run func(ctx context.Context, delivered LayeDelivered) (string, error)) {
	h.layeDelivered = run
}

// "no, laye should be the only way"
//
// 「[Fable 5.2] SetLayeHandedTo has the node take back what a laye it hands to released:」
// 「[Fable 5.2] keys answers each such laye's did:key, as the laye says it at its own origin.」
func (h *Handler) SetLayeHandedTo(keys func(ctx context.Context) ([]string, error)) {
	h.layeHandedTo = keys
}

// 「[Fable 5.2] layeHandingBack is the laye that signed a delivery, where it collects for this」
// 「[Fable 5.2] node: the laye in front of it, or one am.toml names to hand to.」
// 「[Opus 5.6] The laye in front of this node carries here what another laye signed, as it carries a session's, and」
// 「[Opus 5.6] says whose it is.」
func (h *Handler) layeHandingBack(r *http.Request, now time.Time) (string, error) {
	var not error
	if h.laye != "" {
		if not = h.layeAsking(r, now); not == nil {
			return h.laye, nil
		}
	}
	if h.layeHandedTo == nil {
		if not != nil {
			return "", not
		}
		return "", errors.New("no laye is in front of this node (laye.did), and it hands what is said to its agent to none (laye.origin)")
	}
	// 「[Opus 5.6] Before any laye is asked its key: what nobody signed is no laye's.」
	if _, signed := signedAssertion(r); !signed {
		return "", errors.New("laye signs what it asks of this node")
	}
	layes, unknown := h.layeHandedTo(r.Context())
	if len(layes) == 0 && unknown == nil {
		return "", errors.New("this node hands what is said to its agent to no laye")
	}
	for _, laye := range layes {
		err := h.signedByLaye(r, now, laye, laye)
		if err != nil && h.laye != "" {
			err = h.signedByLaye(r, now, h.laye, laye)
		}
		if err == nil {
			return laye, nil
		}
		not = stderrors.Join(not, err)
	}
	return "", stderrors.Join(not, unknown)
}

func (h *Handler) handleLayeDelivered(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.writeError(w, r, http.StatusMethodNotAllowed, governance.Say("answers-post-2", "laye-delivered-path", layeDeliveredPath), nil)
		return
	}
	laye, err := h.layeHandingBack(r, time.Now())
	if err != nil {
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
	delivered.Laye = laye
	task, err := h.layeDelivered(r.Context(), delivered)
	if err != nil {
		h.writeError(w, r, http.StatusBadGateway, err.Error(), nil)
		return
	}
	h.logger.Infow("What laye released for this node's agent is said to it, as a Task", "to", delivered.To, "by", delivered.From, "task", task)
	h.writeJSON(w, http.StatusOK, map[string]string{"task": task})
}
