package auth

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/go-webauthn/webauthn/protocol"

	"github.com/teranos/QNTX/internal/governance"
)

// Walking back out of the door, and taking the device with you.

// Logging out ends a session. This ends the device: the credential is deleted,
// the keys it stood on come off the User, and the next arrival here is a
// stranger. Destructive, so the credential itself is what says which one.

// handleForgetBegin starts the ceremony that names the credential to drop. A
// session is the gate: forgetting is something the person at the device does.
// POST /auth/forget/begin
func (h *Handler) handleForgetBegin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}
	route, ok := h.presented(r).Admitted()
	if !ok {
		h.writeError(w, r, http.StatusForbidden, governance.Say("no-session"), nil)
		return
	}

	arrived, ok := h.atDoor(w, r)
	if !ok {
		return
	}

	// Forgetting is asserting the key first, so it runs at the door that made
	// it, and is offered this person's devices alone (§7.2 step 6). Another
	// account's passkey is neither named to them nor theirs to delete.
	creds, err := h.devicesOf(arrived.namespace, route)
	if err != nil {
		h.logger.Errorw("could not read the credentials for a forget", "door", arrived.namespace, "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-store-did-not-answer"), shown{err})
		return
	}
	if len(creds) == 0 {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("no-credentials"), nil)
		return
	}

	options, session, err := arrived.rp.BeginLogin(&passkeyUser{credentials: creds})
	if err != nil {
		h.logger.Errorw("WebAuthn BeginLogin failed for a forget", "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-ceremony-was-not-started"), shown{err})
		return
	}

	h.ceremonies.begin(forgetting(h.presented(r)), session)
	h.writeJSON(w, http.StatusOK, options)
}

// forgetRequest carries the browser's own key alongside the assertion, because
// a device that has forgotten you should not still know this tab.
type forgetRequest struct {
	LayeDID string `json:"laye_did"`
}

// handleForget deletes the credential that just answered, and everything on the
// User that stood on it.
// POST /auth/forget
func (h *Handler) handleForget(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}

	p := h.presented(r)
	route, ok := p.Admitted()
	if !ok {
		h.writeError(w, r, http.StatusForbidden, governance.Say("no-session"), nil)
		return
	}

	session, held := h.ceremonies.finish(forgetting(p))
	if !held {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("no-forget-ceremony"), nil)
		return
	}

	arrived, ok := h.atDoor(w, r)
	if !ok {
		return
	}

	creds, err := h.devicesOf(arrived.namespace, route)
	if err != nil {
		h.logger.Errorw("could not read the credentials for a forget", "route", route, "door", arrived.namespace, "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-store-did-not-answer"), shown{err})
		return
	}
	if len(creds) == 0 {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("no-credentials"), nil)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxCeremonyBodyBytes))
	if err != nil {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-body-was-not-read"), err)
		return
	}

	parsed, err := protocol.ParseCredentialRequestResponseBody(bytes.NewReader(body))
	if err != nil {
		h.logger.Errorw("the forget response did not parse", "error", err)
		h.writeError(w, r, http.StatusUnauthorized, governance.Say("the-assertion-did-not-parse"), err)
		return
	}

	credential, err := h.validateAssertion(arrived.rp, *session, parsed, creds)
	if err != nil {
		h.logger.Errorw("the forget assertion did not validate", "error", err)
		h.writeError(w, r, http.StatusUnauthorized, governance.Say("the-assertion-did-not-validate"), err)
		return
	}

	// Which devices this passkey stood on, read before they are deleted.
	owners, err := h.creds.ownersOf(credential.ID)
	if err != nil {
		h.logger.Errorw("could not read the devices a credential being forgotten stood on", "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-store-did-not-answer"), shown{err})
		return
	}

	if err := h.creds.forget(credential.ID); err != nil {
		h.logger.Errorw("could not delete a credential", "route", route, "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-was-not-deleted"), shown{err})
		return
	}

	var wanted forgetRequest
	if err := json.Unmarshal(body, &wanted); err != nil {
		h.logger.Warnw("a forget body carried no browser key", "route", route, "error", err)
	}
	h.dropKeys(route, append(owners, wanted.LayeDID)...)

	// The session stood on the credential that is gone.
	h.sessions.invalidate(p.sessionToken)
	h.clearSessionCookie(w)
	h.spend(p, w)

	h.logger.Infow("device forgotten", "route", route, "owner_dids", owners)
	h.attest(PredicateLoggedOut, route, map[string]any{"by": "forget"})
	h.writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// dropKeys takes the keys a forgotten device stood on off the User. Recording
// never fails the thing it records, so a device that is gone stays gone even
// when the User cannot be written.
func (h *Handler) dropKeys(route string, dids ...string) {
	u, found, err := h.users.ByRoute(route)
	if err != nil || !found {
		h.logger.Warnw("could not read the User a forgotten device belonged to",
			"route", route, "found", found, "error", err)
		return
	}

	kept := make([]UserKey, 0, len(u.Keys))
	for _, k := range u.Keys {
		drop := false
		for _, did := range dids {
			if did != "" && k.DID == did {
				drop = true
			}
		}
		if !drop {
			kept = append(kept, k)
		}
	}
	if len(kept) == len(u.Keys) {
		return
	}

	u.Keys = kept
	if err := h.users.Put(u); err != nil {
		h.logger.Errorw("could not drop the keys of a forgotten device",
			"user", u.ID, "route", route, "error", err)
	}
}
