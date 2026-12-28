package auth

import (
	"net/http"
	"slices"
	"time"

	"github.com/teranos/QNTX/internal/governance"
)

// Introspection (RFC 7662): a node asks this node whether a token it was
// handed is live, and who and where it is. Only a node may ask, signing as
// its did:key, and only about tokens that act in a namespace it serves.

// introspectPath is where a node asks.
const introspectPath = "/auth/introspect"

// introspection is RFC 7662 §2.2, the members this node has an answer for, and
// what the gate admits the token as.
type introspection struct {
	Active     bool     `json:"active"`
	Issuer     string   `json:"iss,omitempty"`
	Subject    string   `json:"sub,omitempty"`
	ClientID   string   `json:"client_id,omitempty"`
	TokenType  string   `json:"token_type,omitempty"`
	Level      string   `json:"level,omitempty"`
	Namespaces []string `json:"namespaces,omitempty"`
	Label      string   `json:"label,omitempty"`
	DID        string   `json:"did,omitempty"`
	User       string   `json:"user,omitempty"`
	Name       string   `json:"name,omitempty"`
	// 「[Fable 5.2] Connector and Instructions are an issuer's to say, of a connector it」
	// 「[Fable 5.2] keeps itself: that the token came through one, and what its MCP server」
	// 「[Fable 5.2] tells the agent on initialize (ADR-038). This node says neither.」
	Connector    bool   `json:"connector,omitempty"`
	Instructions string `json:"instructions,omitempty"`
}

// handleIntrospect answers POST /auth/introspect: token, and the asking
// node's client assertion. A token the node may not know of is not active to
// it (§2.2), the same answer as a token nobody issued.
func (h *Handler) handleIntrospect(w http.ResponseWriter, r *http.Request) {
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
		h.logger.Infow("Introspection refused", "client", r.PostFormValue("client_id"), "error", err)
		h.writeError(w, r, http.StatusUnauthorized, governance.Say("the-asking-node-did-not-prove-itself"), err)
		return
	}
	// The assertion verified against a client, so the token store answered.
	asker, ok := h.clientByDID(asked.GetID())
	if !ok || !asker.Node {
		h.writeError(w, r, http.StatusUnauthorized, governance.Say("only-a-node-asks-about-tokens"), nil)
		return
	}
	grant, live := h.tokens.Lookup(sha256Hex(r.PostForm.Get("token")))
	if !live || !throughAClient(grant) {
		h.writeJSON(w, http.StatusOK, introspection{})
		return
	}
	admitted, ok := h.admissionOf(Presented{Bearer: &grant, bearerPresented: true})
	if !ok {
		h.writeJSON(w, http.StatusOK, introspection{})
		return
	}
	// A namespace the asking node serves, or every namespace by level (ADR-027).
	if !slices.ContainsFunc(asker.Namespaces, admitted.MayActIn) {
		h.logger.Infow("Introspection answered inactive",
			"asker", asker.DID, "asker_namespaces", asker.Namespaces, "token_namespaces", admitted.Namespaces)
		h.writeJSON(w, http.StatusOK, introspection{})
		return
	}
	h.writeJSON(w, http.StatusOK, introspection{
		Active:     true,
		Issuer:     h.publicOrigin(),
		Subject:    admitted.Identity,
		ClientID:   grant.ClientDID,
		TokenType:  "Bearer",
		Level:      admitted.LevelName(),
		Namespaces: admitted.Namespaces,
		Label:      grant.Label,
		DID:        grant.DID,
		User:       h.userSaidOn(admitted),
		Name:       admitted.DisplayName,
	})
}

// "laye owns identity, laye owns login, laye owns A2A"
// "all other nodes are peers of the primary"
//
// 「[Fable 5.2] userSaidOn is the User a node is told a token speaks for. One human is one」
// 「[Fable 5.2] User where the logins start, which is laye. A node whose own people log in」
// 「[Fable 5.2] elsewhere keeps the id its issuer said for somebody (User.AtIssuer), and says」
// 「[Fable 5.2] that id on, so a peer behind it keeps the same human by the same id and not」
// 「[Fable 5.2] by this node's. A node that was told none says its own, as it did.」
func (h *Handler) userSaidOn(admitted Admission) string {
	if admitted.UserID == "" {
		return ""
	}
	here, found, err := h.users.ByRoute(admitted.Identity)
	if err != nil {
		h.logger.Errorw("The User store did not answer for who a token speaks for, so this node's own id is said",
			"identity", quoteIdentity(admitted.Identity), "user", admitted.UserID, "error", err)
		return admitted.UserID
	}
	if found && here.ID == admitted.UserID && here.AtIssuer != "" {
		return here.AtIssuer
	}
	// 「[Fable 5.2] A node whose own people log in elsewhere is not where a human's id is」
	// 「[Fable 5.2] made. Until its issuer has said one, it says none: a peer that was told」
	// 「[Fable 5.2] this node's own id would keep it, and an id once kept is not written over.」
	if h.logsInElsewhere {
		return ""
	}
	return admitted.UserID
}
