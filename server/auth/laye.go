package auth

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/governance"
)

// Single-use and short-lived, so a signature proves possession now rather
// than proving someone once saw a signature.
const layeChallengeTTL = 2 * time.Minute

// A browser presents the bindings it holds — one per account it has linked.
// Sixteen is far past any real number and cheap to verify in full.
const maxPresentedBindings = 16

type layeChallenge struct {
	issuedAt time.Time
}

type layeChallenges struct {
	pending sync.Map
}

func (c *layeChallenges) issue() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	challenge := base64.RawURLEncoding.EncodeToString(raw)
	c.pending.Store(challenge, layeChallenge{issuedAt: time.Now()})
	return challenge, nil
}

// A second attempt with the same challenge fails, which is what stops a
// captured signature from being replayed.
func (c *layeChallenges) redeem(challenge string) bool {
	val, ok := c.pending.LoadAndDelete(challenge)
	if !ok {
		return false
	}
	issued, ok := val.(layeChallenge)
	if !ok {
		return false
	}
	return time.Since(issued.issuedAt) <= layeChallengeTTL
}

// sweep drops challenges nobody signed. Asking for one is unauthenticated and
// costs the asker nothing, so the only thing bounding this map is time.
func (c *layeChallenges) sweep() {
	c.pending.Range(func(key, val any) bool {
		issued, ok := val.(layeChallenge)
		if !ok || time.Since(issued.issuedAt) > layeChallengeTTL {
			c.pending.Delete(key)
		}
		return true
	})
}

type layeVerifyRequest struct {
	DID       string          `json:"did"`
	Signature string          `json:"signature"`
	Challenge string          `json:"challenge"`
	Bindings  []SignedBinding `json:"bindings"`
	// The token from the link ROOT's invitation mailed, carried by the
	// invitee's first sign-in.
	Invitation string `json:"invitation,omitempty"`
}

func (h *Handler) handleLayeChallenge(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}
	challenge, err := h.layeChallenges.issue()
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-challenge-was-not-made"), err)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]string{"challenge": challenge})
}

// Trades a signature over an outstanding challenge for a session. The key
// never leaves the browser, so possession is the whole of what the server
// can check — laye supplies the identity where WebAuthn PRF did.
func (h *Handler) handleLayeVerify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}

	// Nobody is known yet here, so the body is bounded before it is read. The
	// ceremony handlers next door already did this; this path did not.
	var req layeVerifyRequest
	// MaxBytesReader rather than LimitReader, so being too large and not being
	// JSON stay two answers instead of one.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCeremonyBodyBytes)).Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			h.writeError(w, r, http.StatusRequestEntityTooLarge, governance.Say("the-body-is-larger-than-256-kib"), err)
			return
		}
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-body-did-not-parse-as-json"), nil)
		return
	}
	if req.DID == "" {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("no-did"), nil)
		return
	}
	if req.Challenge == "" {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("no-challenge"), nil)
		return
	}
	if req.Signature == "" {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("no-signature"), nil)
		return
	}
	// admits runs an ed25519 verify per binding, for a request on no list yet.
	if len(req.Bindings) > maxPresentedBindings {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("bindings-presented-more-than-the-allowed", "bindings", fmt.Sprintf("%d", len(req.Bindings)), "max-presented-bindings", fmt.Sprintf("%d", maxPresentedBindings)), nil)
		return
	}

	if !h.layeChallenges.redeem(req.Challenge) {
		h.writeError(w, r, http.StatusUnauthorized, governance.Say("the-challenge-was-not-redeemed"), nil)
		return
	}

	signature, err := base64.RawURLEncoding.DecodeString(req.Signature)
	if err != nil {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-signature-is-not-base64url"), err)
		return
	}

	peerPubkey, err := DecodeUserDID(req.DID)
	if err != nil {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-did-is-not-a-did-key"), err)
		return
	}

	if err := VerifyUserDID(req.DID, []byte(req.Challenge), signature); err != nil {
		h.logger.Debugw("laye login rejected", "did", req.DID, "error", err)
		h.writeError(w, r, http.StatusUnauthorized, governance.Say("the-signature-did-not-verify"), err)
		return
	}

	// The signature proves the key. am.toml decides whether that key, or an
	// account it verifiably holds, is yours. An empty list admits nobody, so
	// forgetting to configure it closes the door rather than opening it.
	vouched := h.proves(peerPubkey, req.Bindings)
	admitted, matched, ok := h.admits(req.DID, vouched)
	// The invitee, arriving with the link and the account ROOT
	// named. Their User is made here, and the rest is the listed path.
	if !ok && req.Invitation != "" {
		admitted, matched, ok, err = h.acceptInvitation(req.Invitation, vouched)
		if err != nil {
			h.logger.Errorw("laye login: the invitation was not answered", "did", req.DID, "error", err)
			h.writeError(w, r, http.StatusServiceUnavailable, governance.Say("the-invitation-was-not-answered"), shown{err})
			return
		}
		if !ok {
			h.logger.Infow("laye login refused: the invitation does not admit what was presented",
				"did", req.DID, "bindings_presented", len(req.Bindings))
			h.attest(PredicateRefused, req.DID, map[string]any{
				"provider":           "laye",
				"bindings_presented": len(req.Bindings),
				"reason":             "the invitation is cancelled, used, or names another account",
			})
			h.writeError(w, r, http.StatusForbidden, governance.Say("this-invitation-is-for-another-account-or"), nil)
			return
		}
	}
	if !ok {
		// Nothing presented is listed, which is not the end of it. Anyone who
		// can click the register button for a provider gets to register: the
		// provider is the gate and the only one, and a signed binding is that
		// provider having spoken.
		if h.admitPublic(w, r, vouched) {
			return
		}
		// Naming the list tells a caller who was refused what governs the
		// door and what shape an answer would take. The log has the DID and
		// how many bindings were offered; the caller gets neither.
		h.logger.Infow("laye login refused", "did", req.DID, "bindings_presented", len(req.Bindings))
		h.attest(PredicateRefused, req.DID, map[string]any{
			"provider":           "laye",
			"bindings_presented": len(req.Bindings),
			"reason":             "no identity presented is listed in auth.root_identities",
		})
		h.writeError(w, r, http.StatusForbidden, governance.Say("nothing-presented-is-listed"), nil)
		return
	}
	// Who that route reaches, created here if this is the first time it proved
	// itself (ADR-031). No User, no admission: the first proof is the claim.
	user, err := h.joinUser(admitted, matched, req.DID)
	if err != nil {
		h.attest(PredicateUnanswered, admitted, map[string]any{
			"asked": "User store", "doing": "join", "error": err.Error(),
		})
		// The attestation goes to a store that has just failed, so the cause is
		// logged as well or it is lost with it.
		h.logger.Errorw("laye login: the User store did not answer",
			"admitted_as", admitted, "did", req.DID, "error", err)
		// joinUser reads before it writes, and a read is what usually fails
		// here. Naming a write was a guess, and it sent a reader of this to the
		// wrong half of the code.
		h.writeError(w, r, http.StatusServiceUnavailable, governance.Say("the-user-store-did-not-answer"), nil)
		return
	}

	// The signature proved a key in a tab. A root identity stands on a device,
	// so this is where laye's part ends: no session is issued here.
	hasDevice, err := h.hasDevice(admitted)
	if err != nil {
		h.attest(PredicateUnanswered, admitted, map[string]any{
			"asked": "credential store", "doing": "check for a device", "error": err.Error(),
		})
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-store-did-not-answer"), nil)
		return
	}

	// What admitted this rides with the half-admission, so the passkey can
	// re-verify it rather than trust that it once held.
	pending, err := h.pendingLogins.openWith(halfAdmission{identity: admitted, did: req.DID, binding: matched})
	if err != nil {
		h.logger.Errorw("could not open a half-admission, so a proven route cannot reach a device",
			"admitted_as", admitted, "did", req.DID, "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-half-admission-was-not-opened"), err)
		return
	}
	h.setPendingCookie(w, pending)

	// An account with no device enrols one now — the first login is the setup,
	// not a step someone can decline and come back to.
	next := "enrol"
	if hasDevice {
		next = "assert"
	}
	// What to call whoever just proved a route. Empty is a User who has said
	// nothing and is not ROOT, which is a person rather than a problem.
	name := user.Name()

	h.logger.Infow("laye admitted, awaiting a device",
		"did", req.DID, "admitted_as", admitted, "next", next, "user", user.ID, "name", name)

	h.writeJSON(w, http.StatusOK, map[string]any{
		"did":         req.DID,
		"admitted_as": admitted,
		"next":        next,
		"name":        name,
		// Which record this admission reached. Setting up a node is the one
		// time you need to see that a User was written, not infer it.
		"user": user.ID,
		// The half-admission itself, for a door that cannot hold the cookie
		// above: an app's page is at a scheme, and it carries this home so
		// the passkey there stands on what the app already proved.
		"pending": pending,
	})
}
