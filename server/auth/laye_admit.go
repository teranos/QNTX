package auth

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/governance"
)

// "CAN WE PLEASE STOP EXPECTING AN AGENT TO REQUEST IT OWN PERMISSIONS AND ALSO BE PERFECT?"
// "yeah, it jus tfeels like this should happen for sure"
//
// A key a peer holds nothing for waits on the person in laye's collection;
// once the person approves it there, laye asks this node, its primary, to
// admit it on the peer as that person. The peer admits the primary's word
// for them (admit.go, admitter).

// layeAdmitPath is where laye asks this node to admit an approved key on a peer.
const layeAdmitPath = "/auth/laye/admit"

// layeAdmit is what laye asks: who approved it, the peer, and the key.
type layeAdmit struct {
	Person string `json:"person"`
	Peer   string `json:"peer"`
	DID    string `json:"did"`
	Label  string `json:"label"`
}

func (h *Handler) handleLayeAdmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.writeError(w, r, http.StatusMethodNotAllowed, governance.Say("answers-post", "laye-admit-path", layeAdmitPath), nil)
		return
	}
	now := time.Now()
	if err := h.layeAsking(r, now); err != nil {
		h.writeError(w, r, http.StatusUnauthorized, err.Error(), nil)
		return
	}
	var asked layeAdmit
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<14)).Decode(&asked); err != nil {
		h.writeErrorWhole(w, r, http.StatusBadRequest, governance.Say("laye-asks-person-peer-did-label"), shown{err})
		return
	}
	if asked.Person == "" || asked.Peer == "" || strings.TrimSpace(asked.DID) == "" || strings.TrimSpace(asked.Label) == "" {
		h.writeErrorWhole(w, r, http.StatusBadRequest, governance.Say("person-peer-did-and-label-are-each"), nil)
		return
	}
	// 「[Opus 5.5] laye may name who approved it by the id it keeps for them (routeSaid).」
	if route, err := h.routeSaid(asked.Person); err != nil {
		h.writeErrorWhole(w, r, http.StatusServiceUnavailable, governance.Say("who-approved-it-was-not-read"), shown{err})
		return
	} else {
		asked.Person = route
	}
	if h.levelOf(asked.Person) != LevelRoot {
		h.writeErrorWhole(w, r, http.StatusForbidden, governance.Say("is-not-root-here-and-admitting-a-2", "person", asked.Person), nil)
		return
	}
	peer, known := h.peerNamed(asked.Peer)
	if !known {
		own, err := h.ownDID()
		if err != nil {
			h.writeErrorWhole(w, r, http.StatusInternalServerError, err.Error(), nil)
			return
		}
		if own == asked.Peer {
			h.admitHere(w, r, asked)
			return
		}
		h.writeErrorWhole(w, r, http.StatusNotFound, h.noPeer(asked.Peer), nil)
		return
	}
	// 「[Opus 5.5] The person is carried at their own level, ROOT; the peer holds the key as them.」
	signed, err := h.carriedSignature(asked.Person, "", LevelRoot, peer, peer.Namespaces, now)
	if err != nil {
		h.writeErrorWhole(w, r, http.StatusInternalServerError, err.Error(), nil)
		return
	}
	status, said, err := admitOnPeer(r, peer, signed, asked)
	if err != nil {
		h.attest(PredicateUnanswered, peer.Label, map[string]any{
			"asked": peer.Origin.String(), "doing": "admit a key laye's person approved", "error": err.Error(),
		})
		h.writeErrorWhole(w, r, http.StatusBadGateway, governance.Say("did-not-answer-2", "label", peer.Label), shown{err})
		return
	}
	// 「[Opus 5.6] A peer that holds the key already answers 409, and laye reads that as done. Any other no of」
	// 「[Opus 5.6] the peer is received as it made it and passed on with this node's one line, as a reach line's is.」
	if status >= http.StatusBadRequest && status != http.StatusConflict {
		passed := errors.Pass(
			here.Receive(peer.Label+" POST "+admitPath, string(said)),
			"carried to "+peer.Label+" the key "+asked.Person+" approved")
		said, err = json.Marshal(passed)
		if err != nil {
			h.logger.Errorw("A peer's refusal was not passed on to laye",
				"peer", peer.Label, "passed", passed.Error(), "error", err)
			h.writeErrorWhole(w, r, http.StatusInternalServerError, governance.Say("what-refused-was-not-passed-on", "label", peer.Label, "id", passed.ID()), shown{err})
			return
		}
	} else {
		h.logger.Infow("A key approved at laye was admitted on a peer",
			"by", asked.Person, "peer", peer.Label, "did", asked.DID, "label", asked.Label, "status", status)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(said); err != nil {
		h.logger.Errorw("laye was not told what the peer answered", "peer", peer.Label, "error", err)
	}
}

// "i tried to approve"
//
// 「[Opus 5.6] admitHere holds the key on this node as the person who approved it, until it is revoked. It is its」
// 「[Opus 5.6] own client, as a key said yes to at the passkey is (device.go), so it does again what it did before.」
func (h *Handler) admitHere(w http.ResponseWriter, r *http.Request, asked layeAdmit) {
	did, label := strings.TrimSpace(asked.DID), strings.TrimSpace(asked.Label)
	if _, err := DecodeUserDID(did); err != nil {
		h.writeErrorWhole(w, r, http.StatusBadRequest, governance.Say("did-is-no-did-key"), shown{err})
		return
	}
	if did == asked.Peer {
		h.writeErrorWhole(w, r, http.StatusBadRequest, governance.Say("a-key-does-not-admit-itself"), nil)
		return
	}
	if h.tokens == nil {
		h.writeErrorWhole(w, r, http.StatusServiceUnavailable, governance.Say("token-store-not-configured"), nil)
		return
	}
	person, _, err := h.users.ByRoute(asked.Person)
	if err != nil {
		h.writeErrorWhole(w, r, http.StatusServiceUnavailable, governance.Say("who-approved-it-was-not-read"), shown{err})
		return
	}
	if was, already := h.tokenOf(did); already {
		if err := h.tokens.Revoke(was.ID); err != nil {
			h.writeErrorWhole(w, r, http.StatusInternalServerError, governance.Say("what-was-held-as-was-not-let", "did", did), shown{err})
			return
		}
	}
	until := NeverEnds()
	id, err := h.tokens.Issue(IssuedToken{
		Hash:                signedOnly(did),
		DID:                 did,
		Label:               label,
		MintedBy:            asked.Person,
		MintedByUser:        person.ID,
		MintedByDisplayName: person.Name(),
		Level:               LevelRoot,
		ExpiresAt:           until,
		ClientDID:           did,
	})
	if err != nil {
		h.attest(PredicateUnanswered, asked.Person, map[string]any{
			"asked": "token store", "doing": "issue", "label": label, "error": err.Error(),
		})
		h.writeErrorWhole(w, r, http.StatusInternalServerError, governance.Say("the-yes-was-not-written"), shown{err})
		return
	}
	h.attest(PredicateMinted, asked.Person, map[string]any{
		"token": id, "label": label, "level": string(LevelRoot), "did": did, "approved_at": "laye",
	})
	h.logger.Infow("A key approved at laye was admitted on this node",
		"by", asked.Person, "did", did, "label", label, "grant", id)
	h.writeJSON(w, http.StatusOK, map[string]any{
		"did":        did,
		"token_type": strings.TrimSpace(signedScheme),
		"expires_in": int(time.Until(*until) / time.Second),
	})
}

// 「[Opus 5.6] noPeer is what laye is told of a peer this node has none of by that name. Asked of the node」
// 「[Opus 5.6] itself, it says that, and not the key laye called it by.」
func (h *Handler) noPeer(called string) string {
	if own, err := h.ownDID(); err == nil && own == called {
		return governance.Say("this-node-is-no-peer-of-its-own")
	}
	return governance.Say("no-peer-is-called-2", "peer", called)
}

// admitOnPeer posts the key to the peer's /auth/admit, carried as the person.
func admitOnPeer(r *http.Request, peer Client, signed string, asked layeAdmit) (int, []byte, error) {
	form := url.Values{"did": {asked.DID}, "label": {asked.Label}}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, strings.TrimSuffix(peer.Origin.String(), "/")+admitPath, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, errors.Wrap(err, "the request to the peer was not made")
	}
	req.Header.Set("Authorization", signed)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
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
