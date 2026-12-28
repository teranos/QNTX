package auth

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/teranos/QNTX/internal/governance"
)

// First-time setup: what an unclaimed node says about itself.

// Every provider lookup here names the default namespace, because claiming is
// claiming the node. The door onto default is the node's own relying party and
// names no OAuth client of its own, so this is the node's client — which is the
// only one there can be before anybody owns the node.

// A node with root identities listed and no User yet belongs to nobody. The
// loader will not let anyone past that, so this is what it asks to find out.

// What is public is how, never who. A stranger learns that this node takes a
// Mastodon account; which account, and at which instance, stays here. Naming
// the owner would put them on a page anyone can load.

// setupIdentity is a listed route this node can prove without asking for
// anything. It never leaves the server: the handle and the host in it are who
// owns the node, and an unclaimed node says nothing about that.
type setupIdentity struct {
	route    string
	provider string
	host     string
}

// SetupMethod is a way in, named by how rather than by whom. Mastodon, not
// @someone@somewhere — a stranger learns that this node takes a Mastodon
// account and nothing about which one.
type SetupMethod struct {
	Provider string `json:"provider"`
	Label    string `json:"label"`
}

// SetupState is what the loader asks before it lets anyone through.
type SetupState struct {
	// Claimed is whether this node has a User. Once true, nothing else here
	// is answered — an owned node does not publish how it is entered either.
	Claimed bool `json:"claimed"`
	// Governed is whether auth.root_identities names anyone at all. False is a
	// node that cannot be claimed rather than one waiting to be, and it is
	// absent entirely once claimed.
	Governed bool          `json:"governed,omitempty"`
	Methods  []SetupMethod `json:"methods,omitempty"`
}

// claimable reads a root identity entry into something a person can press.

// Only a redirect provider can be proven without typing. Where the ceremony
// happens comes from the route when the route carries it, and from the
// provider when it does not.

// An entry this cannot read is still a valid way in; it just is not one the
// setup can offer as a single press.
func (h *Handler) claimable(route string) (setupIdentity, bool) {
	// A qualified entry names the provider it belongs to, which is the whole
	// reason it is written that way. google: carries no host because Google is
	// never asked for one, so the provider says where its ceremony happens.
	if colon := strings.Index(route, ":"); colon > 0 {
		if p, known := h.providerAt(NamespaceDefault(), route[:colon]); known {
			if route[colon+1:] == "" || p.Kind != kindRedirect || p.HostDefault == "" {
				return setupIdentity{}, false
			}
			return setupIdentity{route: route, provider: p.ID, host: p.HostDefault}, true
		}
	}

	const scheme = "https://"
	if !strings.HasPrefix(route, scheme) {
		return setupIdentity{}, false
	}

	rest := route[len(scheme):]
	slash := strings.Index(rest, "/")
	if slash < 1 {
		return setupIdentity{}, false
	}

	host := rest[:slash]
	path := rest[slash+1:]
	if !strings.HasPrefix(path, "@") || strings.Contains(path, "/") {
		return setupIdentity{}, false
	}

	return setupIdentity{route: route, provider: "mastodon", host: host}, true
}

// claimed reports whether any User exists. A store that cannot be read counts
// as claimed: refusing to open the door is better than opening it on a guess.
func (h *Handler) claimed() bool {
	held, err := h.users.List()
	if err != nil {
		h.logger.Errorw("could not read the Users, so the node is treated as claimed", "error", err)
		return true
	}
	return len(held) > 0
}

// HandleSetup says whether this node has been claimed, and if not, which
// identities can claim it.
// GET /setup
func (h *Handler) HandleSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.writeError(w, r, http.StatusMethodNotAllowed, governance.Say("method-not-allowed"), nil)
		return
	}

	// A claimed node answers the one question and stops. Whether it is governed
	// is still a fact about the owner's configuration, and an owned node says
	// nothing about that to whoever is asking.
	if h.claimed() {
		h.writeJSON(w, http.StatusOK, SetupState{Claimed: true})
		return
	}

	state := SetupState{Governed: h.identitiesGovern()}
	if !state.Governed {
		h.writeJSON(w, http.StatusOK, state)
		return
	}

	// One entry per provider, not per identity. Two accounts at the same
	// provider are still one way in, and counting them would say how many
	// people this node lists.
	seen := map[string]bool{}
	for _, route := range h.identities.roots() {
		identity, ok := h.claimable(route)
		if !ok || seen[identity.provider] {
			continue
		}
		p, known := h.providerAt(NamespaceDefault(), identity.provider)
		if !known {
			continue
		}
		seen[identity.provider] = true
		state.Methods = append(state.Methods, SetupMethod{Provider: p.ID, Label: p.Label})
	}
	h.writeJSON(w, http.StatusOK, state)
}

// claimRequest names how the claimer intends to prove themselves, and the key
// the resulting binding will be about. Which identity that means is the node's
// to decide — a browser that could name one would have to know it first.
type claimRequest struct {
	Provider      string `json:"provider"`
	PeerPubkeyHex string `json:"peer_pubkey_hex"`
}

// HandleClaim starts the ceremony for a listed identity, with the host read
// from the route rather than typed by whoever is claiming.
// POST /setup/claim
func (h *Handler) HandleClaim(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.writeError(w, r, http.StatusMethodNotAllowed, governance.Say("method-not-allowed"), nil)
		return
	}

	// A claimed node has an owner, and a second claim is not a thing that can
	// happen. The route is still a way in — through the auth element, not here.
	if h.claimed() {
		h.writeError(w, r, http.StatusConflict, governance.Say("a-user-exists"), nil)
		return
	}

	var req claimRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-body-did-not-parse-as-json"), err)
		return
	}

	// Chosen from the list, never supplied. A host a stranger writes down would
	// make this an open redirect signed by this node.
	identity, ok := h.claimableBy(req.Provider)
	if !ok {
		h.writeError(w, r, http.StatusForbidden, governance.Say("no-provider-matches"), nil)
		return
	}

	h.startClaim(w, r, identity, req.PeerPubkeyHex)
}

// startClaim runs the redirect ceremony for a listed identity. Same machinery
// as the element's ceremony — the only difference is where the host came from.
func (h *Handler) startClaim(w http.ResponseWriter, r *http.Request, identity setupIdentity, peerPubkeyHex string) {
	if h.nodeKey == nil {
		h.writeError(w, r, http.StatusServiceUnavailable, governance.Say("no-node-key"), nil)
		return
	}

	p, known := h.providerAt(NamespaceDefault(), identity.provider)
	if !known || p.Kind != kindRedirect {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("is-not-a-redirect-provider", "provider", identity.provider), nil)
		return
	}
	if _, err := decodePeerPubkey(peerPubkeyHex); err != nil {
		h.writeError(w, r, http.StatusBadRequest, err.Error(), nil)
		return
	}

	host, err := normalizeHost(identity.host)
	if err != nil {
		h.writeError(w, r, http.StatusBadRequest, err.Error(), nil)
		return
	}

	ceremony, err := randomTicket()
	if err != nil {
		h.logger.Errorw("could not mint a ceremony ticket for a claim",
			"route", identity.route, "provider", p.ID, "host", host, "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-ceremony-ticket-was-not-made"), err)
		return
	}
	h.setCeremonyCookie(w, ceremony)

	redirectURI := h.publicOrigin() + callbackPath
	authorizeURL, st, err := p.authorize(r.Context(), host, redirectURI)
	if err != nil {
		h.logger.Infow("claim could not start", "provider", p.ID, "host", host, "error", err)
		h.writeError(w, r, http.StatusBadGateway, governance.Say("did-not-answer-3", "host", host), err)
		return
	}

	state, err := h.bindingFlows.open(flow{
		provider:      p.ID,
		peerPubkeyHex: peerPubkeyHex,
		ceremony:      ceremony,
		state:         st,
		redirectURI:   redirectURI,
	})
	if err != nil {
		h.logger.Errorw("could not record a claim ceremony, so its callback would find nothing",
			"route", identity.route, "provider", p.ID, "host", host, "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-ceremony-was-not-recorded"), err)
		return
	}

	h.logger.Infow("claim started", "route", identity.route, "host", host)
	h.writeJSON(w, http.StatusOK, map[string]string{
		"authorize_url": authorizeURL + "&state=" + urlEncode(state),
	})
}

// claimableBy finds the first listed identity this provider can prove. The
// browser names the how; this is where the who stays.
func (h *Handler) claimableBy(provider string) (setupIdentity, bool) {
	for _, listed := range h.identities.roots() {
		identity, ok := h.claimable(listed)
		if ok && identity.provider == provider {
			return identity, true
		}
	}
	return setupIdentity{}, false
}
