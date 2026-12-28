package auth

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/teranos/QNTX/internal/answered"
	"github.com/teranos/QNTX/internal/governance"
	errors "github.com/teranos/sacred-error"
)

// legacyUserHandle is the user handle every passkey made before per-User
// handles was made under (migration 078).
const legacyUserHandle = "qntx-owner"

// maxCeremonyBodyBytes bounds a ceremony response. An attestation object plus
// a DID proof is kilobytes; anything past this is not a ceremony.
const maxCeremonyBodyBytes = 256 << 10

// passkeyUser is the user account a ceremony is for, as WebAuthn names it
// (§5.4.3): the User's id as the handle, and what the person reads it by.
type passkeyUser struct {
	handle      []byte
	name        string
	credentials []webauthn.Credential
}

func (u *passkeyUser) WebAuthnID() []byte                         { return u.handle }
func (u *passkeyUser) WebAuthnName() string                       { return u.name }
func (u *passkeyUser) WebAuthnDisplayName() string                { return u.name }
func (u *passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

// passkeyName is what a passkey manager lists the account as: the first
// address the person gave, and the account they came by after it (§5.4.1).
func passkeyName(u User, route string) string {
	return append(slices.Clone(u.EmailAddresses), route)[0]
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	// A node whose people log in elsewhere has no login of its own to show.
	if h.logsInElsewhere {
		http.Redirect(w, r, elsewherePath+"?return="+url.QueryEscape(r.URL.Query().Get("return")), http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if _, err := w.Write(loginHTML); err != nil {
		h.logger.Warnw("The login page was not delivered", "error", err)
	}
}

func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}
	registered, err := h.creds.exists()
	if err != nil {
		h.logger.Errorw("Failed to check credential status", "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-store-did-not-answer"), err)
		return
	}

	// Empty means a passkey exists but no identity was established — the
	// pre-#577 state. Reporting it lets the UI say so instead of implying one.
	ownerDID, err := h.creds.owner()
	if err != nil {
		h.logger.Errorw("Failed to read the registered owner", "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-store-did-not-answer"), err)
		return
	}

	// Public keys, and laye needs them to know whose signature on a binding
	// counts. Without the list the browser believes any peer that signs its
	// own claim, which is the Go path's binding_signers check going missing.
	signers := h.identities.trustedSigners()
	if signers == nil {
		signers = []string{}
	}

	// Who this session is, to the session that holds it. A refresh loses what
	// login returned, and without this the browser cannot say which of the
	// identities it holds is the one am.toml admitted.
	p := h.presented(r)
	identity, _ := p.Admitted()

	// A token speaks for whoever minted it, and the door is drawn on
	// this field alone. Reporting nobody sent a caller Middleware already
	// grants SUPER to a passkey prompt no token can answer.
	if identity == "" && p.Bearer != nil && h.stillAdmitted(p.Bearer.MintedBy) {
		identity = p.Bearer.MintedBy
	}

	// The rung, so a door on another origin can tell ROOT from anybody else
	// without a second call. Person carries it too, on /i/, but that is
	// a request a page makes to learn one word it already had reason to ask.
	// Empty for a caller nothing admits, which is what nobody looks like.
	level := ""
	if identity != "" {
		level = string(h.levelOf(identity))
	}

	// A half-admission waiting on a device, and which step the device is.
	// A door sent home with one carried already proved its route; drawing
	// the fingerprint as a login would ask for the provider a second time.
	halfAdmitted, next := "", ""
	if pending, live := p.HalfAdmitted(); live {
		hasDevice, err := h.hasDevice(pending)
		if err != nil {
			h.logger.Errorw("could not check for a device behind a half-admission", "identity", pending, "error", err)
			h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-store-did-not-answer"), err)
			return
		}
		halfAdmitted, next = pending, "enrol"
		if hasDevice {
			next = "assert"
		}
	}

	h.writeJSON(w, http.StatusOK, map[string]any{
		"registered":      registered,
		"owner_did":       ownerDID,
		"binding_signers": signers,
		"identity":        identity,
		"level":           level,
		"half_admitted":   halfAdmitted,
		"next":            next,
		// "qntx should keep the picture": a door that lost what the ceremony
		// handed it draws the person again from here.
		"picture": h.pictureOf(p),
	})
}

func (h *Handler) handleRegisterBegin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}

	p := h.presented(r)
	if err := h.mayRegister(p); err != nil {
		h.logger.Warnw("Passkey enrolment refused", "error", err)
		h.writeError(w, r, http.StatusUnauthorized, err.Error(), nil)
		return
	}

	arrived, ok := h.atDoor(w, r)
	if !ok {
		return
	}

	// The passkey is made for the User this enrolment speaks for, under their
	// own id: a handle shared by two accounts makes the second evict the first.
	route, ok := p.Enrolling()
	if !ok {
		h.writeError(w, r, http.StatusUnauthorized, errRefused.Error(), nil)
		return
	}
	person, found, err := h.users.ByRoute(route)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-user-store-did-not-answer"), err)
		h.logger.Errorw("could not read the User a passkey is enrolled for", "route", route, "error", err)
		return
	}
	if !found {
		h.refusePasskey(w, r, "enrolment", route, "no User holds this route",
			"nobody is reached by this account", governance.Say("no-user-holds", "route", route))
		return
	}
	// Every passkey this person already holds at this door, so an authenticator
	// holding one makes no second (§5.4 excludeCredentials).
	held, err := h.devicesOf(arrived.namespace, route)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-store-did-not-answer"), err)
		h.logger.Errorw("could not read the passkeys a User already holds", "route", route, "error", err)
		return
	}

	user := &passkeyUser{handle: []byte(person.ID), name: passkeyName(person, route)}
	options, session, err := arrived.rp.BeginRegistration(user,
		// Enrolment makes a passkey on the device enrolling. Firefox 156 below
		// macOS 26.4 sends a PRF enrolment that does not ask for the platform to
		// its security-key stack. Set before the resident key, which it replaces.
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{AuthenticatorAttachment: protocol.Platform}),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementDiscouraged),
		webauthn.WithExclusions(webauthn.Credentials(held).CredentialDescriptors()),
	)
	if err != nil {
		h.logger.Errorw("WebAuthn BeginRegistration failed", "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-ceremony-was-not-started"), err)
		return
	}

	h.ceremonies.begin(enrolling(p), session)
	h.writeJSON(w, http.StatusOK, options)
}

func (h *Handler) handleRegisterFinish(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}

	p := h.presented(r)

	session, ok := h.ceremonies.finish(enrolling(p))
	if !ok {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("no-registration-ceremony"), nil)
		return
	}

	// The body carries both the WebAuthn response and the user DID proof, and
	// the library consumes the request, so read it once and parse it twice.
	body, err := io.ReadAll(io.LimitReader(r.Body, maxCeremonyBodyBytes))
	if err != nil {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-body-was-not-read"), err)
		return
	}

	parsed, err := protocol.ParseCredentialCreationResponseBody(bytes.NewReader(body))
	if err != nil {
		h.logger.Errorw("WebAuthn registration response did not parse", "error", err)
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-attestation-did-not-parse"), err)
		return
	}

	arrived, ok := h.atDoor(w, r)
	if !ok {
		return
	}

	// Made under the handle the ceremony began with; who that is, is asked below.
	user := &passkeyUser{handle: session.UserID}
	credential, err := arrived.rp.CreateCredential(user, *session, parsed)
	if err != nil {
		h.logger.Errorw("WebAuthn FinishRegistration failed", "error", err)
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-attestation-did-not-validate"), err)
		return
	}
	if err := createdAsExpected(parsed, credential); err != nil {
		h.writeError(w, r, http.StatusBadRequest, err.Error(), nil)
		return
	}

	// §7.1 step 25.
	if len(credential.ID) > 1023 {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-credential-id-is-longer-than-1023"), nil)
		return
	}
	if len(credential.PublicKey) > 4096 {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-public-key-is-longer-than-4096"), nil)
		return
	}

	// #577: the browser derives this from the WebAuthn PRF output and signs
	// the ceremony challenge with it.
	ownerDID, err := verifiedOwnerDID(body, session.Challenge)
	if err != nil {
		h.logger.Errorw("User DID proof rejected", "error", err)
		h.writeError(w, r, http.StatusBadRequest, governance.Say("user-identity-proof-rejected"), err)
		return
	}
	// An authenticator that will not say which key it is has no provenance.
	if ownerDID == "" {
		h.logger.Warnw("Passkey enrolment refused: the browser proved no owner key",
			"reason", "WebAuthn PRF produced nothing")
		h.writeError(w, r, http.StatusBadRequest, governance.Say("no-owner-key-was-proven"), nil)
		return
	}

	// The session that authorized this enrolment says which account the new
	// passkey speaks for. Unconditional: a deployment listing nobody has
	// nobody to enrol on behalf of.
	admittedAs, enrolling := p.Enrolling()
	if !enrolling {
		h.logger.Warnw("Passkey enrolment refused: the session names no identity",
			"root_identities", len(h.identities.roots()))
		h.writeError(w, r, http.StatusForbidden, governance.Say("no-admission"), nil)
		return
	}

	// Asked again here, not carried from the gate. A ceremony takes as long as
	// a person takes, and am.toml can be rewritten inside that window — login
	// re-asks for the same reason (ADR-030).
	if !h.stillAdmitted(admittedAs) {
		h.refusePasskey(w, r, "enrolment", admittedAs, "no longer listed in auth.root_identities",
			"the identity this device would speak for is no longer listed", governance.Say("is-not-listed", "admitted-as", admittedAs))
		return
	}
	// An enrolment standing on a half-admission re-verifies what admitted it,
	// not only the name: the binding, its signer, and the list, asked now.
	if !p.SessionLive {
		if err := h.stillProven(p.pending); err != nil {
			h.refusePasskey(w, r, "enrolment", admittedAs, err.Error(),
				"what admitted this identity no longer verifies", governance.Say("the-admission-no-longer-holds"))
			return
		}
	}

	// The account this device will speak for was reached by a binding the
	// User keeps (ADR-031). Its signer is asked about again here.
	person := h.userFor(admittedAs)
	if err := h.heldBindingStillCounts(person, admittedAs); err != nil {
		h.refusePasskey(w, r, "enrolment", admittedAs, err.Error(),
			"the binding this account was reached by no longer verifies", governance.Say("the-admission-no-longer-holds"))
		return
	}

	// The ceremony began for one User and is finished by this session. A handle
	// that is not this session's User is a passkey made for somebody else.
	if string(session.UserID) != person.ID {
		h.refusePasskey(w, r, "enrolment", admittedAs, "the passkey was made for another User",
			"the ceremony was begun for somebody else", governance.Say("the-passkey-was-made-for", "user-id", string(session.UserID)))
		return
	}

	if err := h.creds.saveAt(*credential, ownerDID, admittedAs, arrived.namespace, person.ID); err != nil {
		h.logger.Errorw("Failed to save credential", "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-was-not-written"), err)
		return
	}

	// One more place this User can be reached from, and the only kind of key a
	// finger produces (ADR-031).
	h.joinDeviceKey(admittedAs, ownerDID)

	// The half-admission is spent here, so one laye signature buys one device.
	h.spend(p, w)

	// Resolved once, here, so no request after this has to scan for it. The
	// device key just joined is on the record now, not on the copy read above.
	token, err := h.sessions.create(admittedAs, h.userFor(admittedAs))
	if err != nil {
		h.logger.Errorw("a passkey enrolled but no session could be made for it",
			"admitted_as", admittedAs, "owner", ownerDID, "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-session-was-not-created"), err)
		return
	}
	h.setSessionCookie(w, token)

	h.attest(PredicateLoggedIn, admittedAs, map[string]any{
		"provider": "passkey",
		"device":   "enrolled",
		"owner":    ownerDID,
	})
	h.logger.Infow("WebAuthn credential registered and session created", "admitted_as", admittedAs)
	h.writeJSON(w, http.StatusOK, h.finished(w, r, token, admittedAs))
}

// finished is what a passkey ceremony answers. A browser that came from a door
// is also told where to take the session it just earned.
func (h *Handler) finished(w http.ResponseWriter, r *http.Request, token, admittedAs string) map[string]any {
	answer := map[string]any{"status": "ok"}
	if back := h.sentHome(w, r, token, admittedAs); back != "" {
		answer["return"] = back
	}
	return answer
}

func (h *Handler) handleLoginBegin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}

	// A passkey is the second half of an admission, never the whole of one.
	pending, ok := h.presented(r).HalfAdmitted()
	if !ok {
		h.writeError(w, r, http.StatusForbidden, governance.Say("no-half-admission"), nil)
		return
	}

	arrived, ok := h.atDoor(w, r)
	if !ok {
		return
	}

	// The devices of the person laye admitted, not every key at the door.
	creds, err := h.devicesOf(arrived.namespace, pending)
	if err != nil {
		h.logger.Errorw("could not read the credentials to begin a login", "door", arrived.namespace, "identity", pending, "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-store-did-not-answer"), err)
		return
	}
	if len(creds) == 0 {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("no-credentials"), nil)
		return
	}

	options, session, err := arrived.rp.BeginLogin(&passkeyUser{credentials: creds})
	if err != nil {
		h.logger.Errorw("WebAuthn BeginLogin failed", "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-ceremony-was-not-started"), err)
		return
	}

	h.ceremonies.begin(signingIn(h.presented(r)), session)
	h.writeJSON(w, http.StatusOK, options)
}

func (h *Handler) handleLoginFinish(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}

	p := h.presented(r)
	pending, ok := p.HalfAdmitted()
	if !ok {
		h.writeError(w, r, http.StatusForbidden, governance.Say("no-half-admission"), nil)
		return
	}

	session, ok := h.ceremonies.finish(signingIn(p))
	if !ok {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("no-login-ceremony"), nil)
		return
	}

	arrived, ok := h.atDoor(w, r)
	if !ok {
		return
	}

	creds, err := h.devicesOf(arrived.namespace, pending)
	if err != nil {
		h.logger.Errorw("could not read the credentials to finish a login", "door", arrived.namespace, "identity", pending, "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-store-did-not-answer"), err)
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
		h.logger.Errorw("WebAuthn login response did not parse", "error", err)
		h.writeError(w, r, http.StatusUnauthorized, governance.Say("the-assertion-did-not-parse"), err)
		return
	}

	credential, err := h.validateAssertion(arrived.rp, *session, parsed, creds)
	if err != nil {
		h.logger.Errorw("WebAuthn FinishLogin failed", "error", err)
		h.writeError(w, r, http.StatusUnauthorized, governance.Say("the-assertion-did-not-validate"), err)
		return
	}

	// The key this device derived from the passkey, and whether the passkey
	// has stood on this device before. Not yet is not a refusal: it is
	// recorded below, once everything that admits this login has held.
	proven, stands, err := h.ownerStands(credential.ID, body, session.Challenge)
	if err != nil {
		h.logger.Errorw("The owner key was not proven", "error", err)
		h.writeError(w, r, http.StatusUnauthorized, governance.Say("no-owner-key-was-proven"), err)
		return
	}

	// The passkey proved the authenticator. Which account that authenticator
	// speaks for is a question am.toml answers, and it answers it now rather
	// than at enrolment — so striking an account out revokes its devices.
	admittedAs, err := h.creds.admittedAs(credential.ID)
	if err != nil {
		h.logger.Errorw("Failed to read the credential's admitting identity", "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-store-did-not-answer"), err)
		return
	}

	// §7.2 step 22: a counter that did not advance is a sign the authenticator
	// was copied. This node does not sign in on one.
	if credential.Authenticator.CloneWarning {
		h.refusePasskey(w, r, "login", admittedAs, "the signature counter did not advance",
			"this passkey's counter went backwards, a sign it was copied", governance.Say("the-passkeys-counter-did-not-advance"))
		return
	}

	if !h.stillAdmitted(admittedAs) {
		// Who this passkey speaks for, and what the deployment is checking
		// against, are both answers to a caller who has not been admitted.
		// The log keeps them; the response says only that the door is shut.
		h.refusePasskey(w, r, "login", admittedAs, "not listed in auth.root_identities",
			"the identity this device speaks for is no longer listed", governance.Say("is-not-listed", "admitted-as", admittedAs))
		return
	}
	// The half-admission this login stands on is re-verified whole: the
	// binding that reached the list, its signer, and the list, asked now.
	if err := h.stillProven(p.pending); err != nil {
		h.refusePasskey(w, r, "login", admittedAs, err.Error(),
			"what admitted this identity no longer verifies", governance.Say("the-admission-no-longer-holds"))
		return
	}

	// The account this passkey speaks for was reached by a binding the User
	// keeps (ADR-031). Its signer is asked about again here, where the User
	// is read anyway.
	person := h.userFor(admittedAs)
	if err := h.heldBindingStillCounts(person, admittedAs); err != nil {
		h.refusePasskey(w, r, "login", admittedAs, err.Error(),
			"the binding this account was reached by no longer verifies", governance.Say("the-admission-no-longer-holds"))
		return
	}

	// Everything that admits this login has held. A key the passkey has not
	// stood on before is the same passkey on one more device, recorded under
	// the admission it just answered on.
	if !stands {
		if err := h.standOn(credential.ID, proven, admittedAs); err != nil {
			h.logger.Errorw("a passkey answered from a new device and the device was not recorded",
				"admitted_as", admittedAs, "owner_did", proven, "error", err)
			h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-device-was-not-recorded"), err)
			return
		}
	}

	// §7.2 step 24, after every check above held.
	if err := h.creds.answered(*credential); err != nil {
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-credential-store-did-not-answer"), err)
		h.logger.Errorw("what a passkey answered with was not recorded, so its next counter is read against a stale one", "error", err)
		return
	}

	// A half-admission from laye is spent by the device that answers it.
	h.spend(p, w)

	// Resolved once, here, so no request after this has to scan for it.
	token, err := h.sessions.create(admittedAs, person)
	if err != nil {
		h.logger.Errorw("a passkey answered but no session could be made for it",
			"admitted_as", admittedAs, "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-session-was-not-created"), err)
		return
	}
	h.setSessionCookie(w, token)

	h.attest(PredicateLoggedIn, admittedAs, map[string]any{
		"provider": "passkey",
		"device":   "asserted",
	})
	h.logger.Infow("WebAuthn authentication successful", "admitted_as", admittedAs)
	h.writeJSON(w, http.StatusOK, h.finished(w, r, token, admittedAs))
}

// createdAsExpected holds a registration to what the library leaves to the
// Relying Party.
func createdAsExpected(parsed *protocol.ParsedCredentialCreationData, credential *webauthn.Credential) error {
	// §7.1 step 10: the node never runs a ceremony framed by another origin.
	if parsed.Response.CollectedClientData.CrossOrigin {
		return errors.New("the passkey was made inside a frame of another origin, which this node never expects")
	}
	// §7.1 step 17: a passkey that cannot be backed up cannot be backed up.
	if !credential.Flags.BackupEligible && credential.Flags.BackupState {
		return errors.New("the authenticator says the passkey is backed up and cannot be")
	}
	return nil
}

// validateAssertion checks an assertion against the user handle the answering
// passkey was made under, which the authenticator hands back (§7.2 step 6).
func (h *Handler) validateAssertion(rp *webauthn.WebAuthn, session webauthn.SessionData, parsed *protocol.ParsedCredentialAssertionData, creds []webauthn.Credential) (*webauthn.Credential, error) {
	handle, held, err := h.creds.userHandleOf(parsed.RawID)
	if err != nil {
		return nil, err
	}
	if !held {
		return nil, errors.Newf("no passkey %x is held here", parsed.RawID)
	}
	// §7.2 step 13: the node never runs a ceremony framed by another origin.
	if parsed.Response.CollectedClientData.CrossOrigin {
		return nil, errors.New("the sign-in ran inside a frame of another origin, which this node never expects")
	}
	// A person's passkeys carry more than one handle, so the ceremony is bound
	// to the handle of the passkey that answered.
	session.UserID = []byte(handle)
	return rp.ValidateLogin(&passkeyUser{handle: []byte(handle), credentials: creds}, session, parsed)
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}

	p := h.presented(r)
	// Read who before invalidating: afterwards the token names nobody, which
	// is the point of invalidating it.
	if who, ok := p.Admitted(); ok {
		h.attest(PredicateLoggedOut, who, map[string]any{"by": "logout"})
	}
	h.sessions.invalidate(p.sessionToken)
	// Logging out of a session that is being a User is no longer being them.
	if p.BecomingBy != "" {
		h.unbecomeTheEnded()
	}

	h.clearSessionCookie(w)

	h.writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- Response helpers ---

// Methods, not package functions, so a failed write has a logger in scope:
// the status line cannot be resent, but the failure can exist somewhere.

func (h *Handler) writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		h.logger.Errorw("Auth response failed to send after its status was written",
			"status", status, "error", err)
	}
}

// 「[Opus 5.5] The Error of the answer stays on the node: it names the line that said no,」
// 「[Opus 5.5] and a refused caller gets the outcome.」
// "The error should never claim more than it can know"
// 「[Sonnet 5.5] cause is the error the refusal came of, when the code holds one: its own words are」
// 「[Sonnet 5.5] the Error's why, as they came. Nil is no cause held, and the why stays empty.」
func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, status int, message string, cause error) {
	_, told := h.refusalOf(r, status, message, cause)
	h.writeJSON(w, status, map[string]string{"error": told})
}

// 「[Opus 5.6] writeErrorWhole answers with the Error itself, the sentence of writeError beside it. It is for」
// 「[Opus 5.6] laye and for this node's primary, once their signature stands: what they are told goes on to the」
// 「[Opus 5.6] person who pressed. Given the sentence alone, laye told that person that a field was missing.」
func (h *Handler) writeErrorWhole(w http.ResponseWriter, r *http.Request, status int, message string, cause error) {
	made, told := h.refusalOf(r, status, message, cause)
	body, err := answered.Body(made, told)
	if err != nil {
		h.logger.Errorw("A refusal is answered with its sentence alone", "error_id", made.ID(), "error", err)
		h.writeJSON(w, status, map[string]string{"error": told})
		return
	}
	h.writeJSON(w, status, json.RawMessage(body))
}

// 「[Opus 5.6] refusalOf is the Error of a refusal, said on this node, and the sentence its caller is told.」
func (h *Handler) refusalOf(r *http.Request, status int, message string, cause error) (errors.Error, string) {
	said := errors.New(message)
	told := message
	if cause != nil {
		said = errors.WithDetail(said, cause.Error())
		var shownCause shown
		if errors.As(cause, &shownCause) {
			told = message + ": " + cause.Error()
		}
	}
	made := answered.With("login", said, status, "refusalOf", "writeError", "writeErrorWhole", "refuse", "refusePasskey")
	// 「[Opus 5.5] What is said of an answer never stands in the way of it. The access log the」
	// 「[Opus 5.5] request came through says it, with the request (answered.Held); a request that」
	// 「[Opus 5.5] came through none is said here, with what this line knows of it.」
	if !answered.Hold(r.Context(), made) && h.logger != nil {
		h.logger.Debugw(made.Title(),
			"method", r.Method, "path", r.URL.Path, "status", status,
			"why", made.Why(), "error_id", made.ID())
	}
	return made, told
}

// 「[Sonnet 5.5] shown is a cause the caller is told as well as the Error: the refusal says the title,」
// 「[Sonnet 5.5] a colon and the cause, as it did when the two were one sentence. A cause not marked」
// 「[Sonnet 5.5] shown stays on the node, as it has since #1950.」
type shown struct{ error }

func (s shown) Unwrap() error { return s.error }

// setSessionCookie writes the passkey session cookie. Handler.secureCookies is
// true when auth.rp_origins says a browser reaches this deployment over https;
// forcing Secure over plain http://localhost would drop the cookie silently.
func (h *Handler) setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteLaxMode,
	})
}

// clearSessionCookie writes an expiry cookie matching setSessionCookie's flags
// so browsers accept the deletion.
func (h *Handler) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteLaxMode,
	})
}
