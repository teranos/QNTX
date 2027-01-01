package auth

import (
	"context"
	"net/http"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	errors "github.com/teranos/sacred-error"
)

// "that's like where errors end up. No matter what like node you address."
//
// 「[Opus 5.6] The errors of every node are kept by one. A peer asked for them asks its primary, signing as」
// 「[Opus 5.6] its did:key, as it does for GitHub (github_for_peers.go), and shows what it is told to whom it」
// 「[Opus 5.6] let in itself.」

// 「[Opus 5.6] errorsForPeersPath is where a peer asks its primary for the errors it keeps.」
const errorsForPeersPath = "/auth/errors"

// 「[Opus 5.6] ErrorsForPeer answers one read of errors, by its path on this node.」
type ErrorsForPeer func(w http.ResponseWriter, r *http.Request, path string)

// 「[Opus 5.6] SetErrorsForPeers hands this node how it answers a peer's read of its errors.」
func (h *Handler) SetErrorsForPeers(answer ErrorsForPeer) { h.errorsForPeers = answer }

// 「[Opus 5.6] handleErrorsForPeers answers a peer, signing as its did:key, with the errors this node keeps.」
func (h *Handler) handleErrorsForPeers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-form-did-not-read"), shown{err})
		return
	}
	if r.PostForm.Get("client_assertion_type") != clientAssertionType {
		h.writeError(w, r, http.StatusUnauthorized, governance.Say("a-node-asks-by-signing-as-its"), nil)
		return
	}
	asked, err := h.assertedClient(r.PostForm, time.Now())
	if err != nil {
		h.writeError(w, r, http.StatusUnauthorized, governance.Say("the-asking-node-did-not-prove-itself"), err)
		h.logger.Infow("An ask for errors was refused", "client", r.PostFormValue("client_id"), "error", err)
		return
	}
	asker, ok := h.clientByDID(asked.GetID())
	if !ok || !asker.Node || h.errorsForPeers == nil {
		h.writeError(w, r, http.StatusUnauthorized, governance.Say("only-a-node-asks-for-errors"), nil)
		return
	}
	if !h.withinBudget(w, r, &h.errorAsks, asker) {
		return
	}
	h.errorsForPeers(w, r, r.PostForm.Get("url"))
}

// 「[Opus 5.6] AskErrorsOfThePrimary is the primary's answer to one read of its errors, its status and its」
// 「[Opus 5.6] body, this node signing as itself. An answer longer than most is an error, not one cut short.」
func (h *Handler) AskErrorsOfThePrimary(ctx context.Context, path string, most int64) (int, []byte, error) {
	if !h.logsInElsewhere {
		return 0, nil, errors.New("this node has no primary to ask for errors")
	}
	status, _, body, err := h.askThePrimaryOnce(ctx, h.loginAt+errorsForPeersPath, path, most)
	return status, body, err
}
