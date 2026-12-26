package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"html"
	"net/http"
	"strings"
	"sync"
	"time"

	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/governance"
)

// A ceremony is a person waiting in front of a provider. Ten minutes is long
// enough to read a consent screen and short enough that an abandoned flow is
// not a key sitting in memory for the life of the process.
const bindingFlowTTL = 10 * time.Minute

// callbackPath is where a redirect provider sends the person back. It is part
// of the app registration, so it must be a stable server route.
const callbackPath = "/auth/binding/callback"

// ceremonyCookieName carries the ticket the starting browser gets. Linking
// happens before anyone can log in, so this is not a session — it is the only
// thing saying who asked for the ceremony that is now finishing.
const ceremonyCookieName = "qntx_ceremony"

const ceremonyCookiePath = "/auth/binding"

// flow is one ceremony in progress: which provider, what it needs at callback,
// and which key the resulting binding is about.
type flow struct {
	provider      string
	peerPubkeyHex string
	ceremony      string // the ticket the starting browser holds
	state         providerState
	redirectURI   string
	// door is where the person arrived, read at the start where the page is
	// still on the request. The provider redirects back to this node's own
	// origin, so by the callback there is nothing left to read it from.
	door string
	// returnTo is where to send the person when it is over, set only when the
	// ceremony began as a navigation. A popup has an opener to close instead.
	returnTo string
	// name is what the provider said the person is called on the way back,
	// when it says it there rather than at the exchange. Apple posts it once,
	// on the first authorization, and never puts it in the token.
	name string
	// cloud is ROOT connecting the node to Google Cloud, in project when named.
	cloud   bool
	project string
	// 「[Opus 5.5] thing is what ROOT's yes is for, beyond connecting the node: "costs", "agy".」
	thing string
	// 「[Opus 5.5] namespace is whose key the yes makes, when thing is "key".」
	namespace string
	startedAt time.Time
}

type bindingFlows struct {
	pending sync.Map // state -> flow
}

func (f *bindingFlows) open(fl flow) (string, error) {
	state, err := randomTicket()
	if err != nil {
		return "", errors.Wrap(err, "failed to generate a ceremony state")
	}
	fl.startedAt = time.Now()
	f.pending.Store(state, fl)
	return state, nil
}

// close consumes a ceremony. A second callback with the same state finds
// nothing, so a replayed redirect cannot produce a second binding.
func (f *bindingFlows) close(state string) (flow, bool) {
	val, ok := f.pending.LoadAndDelete(state)
	if !ok {
		return flow{}, false
	}
	fl, ok := val.(flow)
	if !ok || time.Since(fl.startedAt) > bindingFlowTTL {
		return flow{}, false
	}
	return fl, true
}

// name records what a provider said the person is called on its way back.
// Only the state names the ceremony, and only the browser Apple sent back
// holds it; a ceremony that is not open takes no name.
func (f *bindingFlows) name(state, name string) {
	val, ok := f.pending.Load(state)
	if !ok {
		return
	}
	fl, ok := val.(flow)
	if !ok {
		return
	}
	fl.name = name
	f.pending.Store(state, fl)
}

// sweep drops ceremonies nobody came back for. Starting one is unauthenticated,
// so without this the map is somewhere anyone can write for the life of the
// process.
func (f *bindingFlows) sweep() {
	f.pending.Range(func(key, val any) bool {
		fl, ok := val.(flow)
		if !ok || time.Since(fl.startedAt) > bindingFlowTTL {
			f.pending.Delete(key)
		}
		return true
	})
}

// randomTicket is 32 bytes of unguessable, which is what both the ceremony
// state and the ceremony cookie are.
func randomTicket() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", errors.Wrap(err, "failed to read random bytes")
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// heldBinding is a signed binding waiting to be collected, with when it was
// signed so an uncollected one does not sit in memory forever.
type heldBinding struct {
	binding SignedBinding
	// What the provider said this person is called and what they look like.
	// Unsigned, because neither is a claim anybody should act on.
	name     string
	picture  string
	signedAt time.Time
}

// describedProvider is what the element needs to draw a provider's form without
// knowing which providers exist.
type describedProvider struct {
	ID               string `json:"id"`
	Label            string `json:"label"`
	Kind             string `json:"kind"`
	HostPrompt       string `json:"host_prompt"`
	HostPlaceholder  string `json:"host_placeholder"`
	HostDefault      string `json:"host_default"`
	IdentifierPrompt string `json:"identifier_prompt"`
	SecretPrompt     string `json:"secret_prompt"`
}

// handleBindingProviders lists what can be linked at the door this request
// reached. The element renders from this, so a provider appears in the UI by
// existing here — and a door with its own client is what puts it there.
func (h *Handler) handleBindingProviders(w http.ResponseWriter, r *http.Request) {
	offered := h.offeredAt(h.doorNamespace(r))
	described := make([]describedProvider, 0, len(offered))
	for _, p := range offered {
		described = append(described, describedProvider{
			ID:               p.ID,
			Label:            p.Label,
			Kind:             string(p.Kind),
			HostPrompt:       p.HostPrompt,
			HostPlaceholder:  p.HostPlaceholder,
			HostDefault:      p.HostDefault,
			IdentifierPrompt: p.IdentifierPrompt,
			SecretPrompt:     p.SecretPrompt,
		})
	}
	// The node owns the deadline, so it says what it is. A browser counting to
	// a number it was never told drifts from this the moment it changes.
	h.writeJSON(w, http.StatusOK, map[string]any{
		"providers":  described,
		"timeout_ms": bindingFlowTTL.Milliseconds(),
	})
}

type startBindingRequest struct {
	Provider      string `json:"provider"`
	PeerPubkeyHex string `json:"peer_pubkey_hex"`
	Host          string `json:"host"`
	Identifier    string `json:"identifier"`
	Secret        string `json:"secret"`
}

// handleBindingStart begins a ceremony. A redirect provider answers with the
// URL to send the person to; a credential provider is already finished and
// answers with the binding.
func (h *Handler) handleBindingStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}
	if h.nodeKey == nil {
		h.writeError(w, r, http.StatusServiceUnavailable, governance.Say("no-node-key"), nil)
		return
	}

	// Unauthenticated by design — linking happens before anyone can log in — so
	// the body is bounded. A provider id and a pubkey are bytes, not megabytes.
	var req startBindingRequest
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
	// Where they arrived, read before the provider is resolved: which OAuth
	// client this ceremony is spent with is the door's answer, so a provider
	// resolved without one would be the node's client wearing the door's name.
	//
	// This is the only request in the ceremony the page is still on; the
	// provider redirects back to this node's own origin.
	arrivedAtDoor := h.doorNamespace(r)

	p, known := h.providerAt(arrivedAtDoor, req.Provider)
	if !known {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("no-provider-called", "provider", req.Provider), nil)
		return
	}
	if _, err := decodePeerPubkey(req.PeerPubkeyHex); err != nil {
		h.writeError(w, r, http.StatusBadRequest, err.Error(), nil)
		return
	}

	host, err := normalizeHost(hostFor(p, req.Host))
	if err != nil {
		h.writeError(w, r, http.StatusBadRequest, err.Error(), nil)
		return
	}

	// The ticket is minted before anything is contacted, so the browser that
	// asked is on record before a provider can answer.
	ceremony, err := randomTicket()
	if err != nil {
		h.logger.Errorw("could not mint a ceremony ticket for a binding",
			"provider", p.ID, "host", host, "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-ceremony-ticket-was-not-made"), err)
		return
	}
	h.setCeremonyCookie(w, ceremony)

	switch p.Kind {
	case kindCredential:
		acct, err := p.confirm(r.Context(), host, req.Identifier, req.Secret)
		if err != nil {
			h.logger.Infow("binding refused: provider did not confirm the account",
				"provider", p.ID, "host", host, "error", err)
			h.writeError(w, r, http.StatusUnauthorized, governance.Say("did-not-confirm-the-account", "host", host), err)
			return
		}
		h.finishBinding(w, r, ceremony, p.ID, req.PeerPubkeyHex, acct, arrivedAtDoor)

	case kindRedirect:
		redirectURI := h.publicOrigin() + callbackPath
		authorizeURL, st, err := p.authorize(r.Context(), host, redirectURI)
		if err != nil {
			h.logger.Infow("ceremony could not start", "provider", p.ID, "host", host, "error", err)
			h.writeError(w, r, http.StatusBadGateway, governance.Say("did-not-answer-3", "host", host), err)
			return
		}
		state, err := h.bindingFlows.open(flow{
			provider:      p.ID,
			peerPubkeyHex: req.PeerPubkeyHex,
			ceremony:      ceremony,
			state:         st,
			redirectURI:   redirectURI,
			door:          arrivedAtDoor,
		})
		if err != nil {
			h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-ceremony-was-not-recorded"), err)
			return
		}
		h.writeJSON(w, http.StatusOK, map[string]string{
			"authorize_url": authorizeURL + "&state=" + urlEncode(state),
		})
	}
}

// handleBindingGo starts a redirect ceremony as a navigation, and is why the
// cookie set below survives.
//
// The POST above is a fetch. From a door on another domain that fetch is
// cross-site, and a browser will not keep a SameSite=Lax cookie set on one — so
// the callback found no ticket and refused every ceremony that started at a
// door of its own. A navigation to this node is first-party here, and so is the
// callback the provider returns to.
//
// GET /auth/binding/go?provider=x&peer_pubkey_hex=y
func (h *Handler) handleBindingGo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
		return
	}
	if h.nodeKey == nil {
		h.renderCeremonyPage(w, http.StatusServiceUnavailable, false, "This node has no key")
		return
	}

	q := r.URL.Query()
	// Where they arrived. A navigation carries no Origin, so this is the door's
	// Referer — the browser's word, not the page's.
	arrivedAtDoor := h.doorNamespace(r)

	p, known := h.providerAt(arrivedAtDoor, q.Get("provider"))
	if !known {
		h.renderCeremonyPage(w, http.StatusBadRequest, false,
			"This door offers no provider called "+html.EscapeString(q.Get("provider")))
		return
	}
	if p.Kind != kindRedirect {
		h.renderCeremonyPage(w, http.StatusBadRequest, false,
			p.Label+" is not a provider you are sent to")
		return
	}
	if _, err := decodePeerPubkey(q.Get("peer_pubkey_hex")); err != nil {
		h.renderCeremonyPage(w, http.StatusBadRequest, false, err.Error())
		return
	}

	host, err := normalizeHost(hostFor(p, q.Get("host")))
	if err != nil {
		h.renderCeremonyPage(w, http.StatusBadRequest, false, err.Error())
		return
	}

	ceremony, err := randomTicket()
	if err != nil {
		h.logger.Errorw("could not mint a ceremony ticket for a binding",
			"provider", p.ID, "host", host, "error", err)
		h.renderCeremonyPage(w, http.StatusInternalServerError, false, "The ceremony ticket was not made")
		return
	}

	redirectURI := h.publicOrigin() + callbackPath
	authorizeURL, st, err := p.authorize(r.Context(), host, redirectURI)
	if err != nil {
		h.logger.Infow("ceremony could not start", "provider", p.ID, "host", host, "error", err)
		h.renderCeremonyPage(w, http.StatusBadGateway, false, host+" did not answer")
		return
	}

	state, err := h.bindingFlows.open(flow{
		provider:      p.ID,
		peerPubkeyHex: q.Get("peer_pubkey_hex"),
		ceremony:      ceremony,
		state:         st,
		redirectURI:   redirectURI,
		door:          arrivedAtDoor,
		returnTo:      onPage(h.returnableTo(r), q.Get("page")),
	})
	if err != nil {
		h.renderCeremonyPage(w, http.StatusInternalServerError, false, "The ceremony was not recorded")
		return
	}

	h.setCeremonyCookie(w, ceremony)
	http.Redirect(w, r, authorizeURL+"&state="+urlEncode(state), http.StatusFound)
}

// setCeremonyCookie hands the browser its ticket. Lax rather than Strict
// because the provider's redirect is a cross-site navigation, and Strict would
// drop the cookie exactly when the callback needs it.
func (h *Handler) setCeremonyCookie(w http.ResponseWriter, ceremony string) {
	http.SetCookie(w, &http.Cookie{
		Name:     ceremonyCookieName,
		Value:    ceremony,
		Path:     ceremonyCookiePath,
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(bindingFlowTTL / time.Second),
	})
}

// heldCeremony is the ticket on the request, or "" when the browser has none.
func heldCeremony(r *http.Request) string {
	cookie, err := r.Cookie(ceremonyCookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}

// handleBindingCallback is where a redirect provider returns. Everything left
// in the ceremony happens here, so the page the person lands on carries no
// logic and no secret — it exists to say the window can be closed.
func (h *Handler) handleBindingCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		h.receivePostedReturn(w, r)
		return
	}
	if refused := r.URL.Query().Get("error"); refused != "" {
		h.renderCeremonyPage(w, http.StatusOK, false, "Authorization was refused: "+refused)
		return
	}
	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	if state == "" || code == "" {
		h.renderCeremonyPage(w, http.StatusBadRequest, false, "The provider returned without a code")
		return
	}

	fl, ok := h.bindingFlows.close(state)
	if !ok {
		h.renderCeremonyPage(w, http.StatusBadRequest, false,
			"This ceremony is unknown, already finished, or older than ten minutes")
		return
	}

	if fl.cloud {
		h.googleCloudCallback(w, r, fl, code)
		return
	}

	// The browser finishing has to be the browser that started. Without this a
	// stranger opens a ceremony, sends the URL to someone else, and the node
	// signs a binding saying the stranger's key holds that person's account.
	if subtle.ConstantTimeCompare([]byte(heldCeremony(r)), []byte(fl.ceremony)) != 1 {
		h.logger.Infow("ceremony refused: finished by a browser that did not start it",
			"provider", fl.provider)
		h.renderCeremonyPage(w, http.StatusForbidden, false,
			"This ceremony was started somewhere else. Start the link from your own window.")
		return
	}

	// The door the ceremony started at, not the one this callback arrived at:
	// the provider redirects to this node's own origin, so the callback has no
	// door of its own. The client the code is exchanged with is pinned in the
	// flow's state either way — this only has to find the exchange.
	p, known := h.providerAt(fl.door, fl.provider)
	if !known {
		h.renderCeremonyPage(w, http.StatusInternalServerError, false,
			"The ceremony names provider "+fl.provider+", which this node no longer has")
		return
	}

	acct, err := p.exchange(r.Context(), fl.state, code, fl.redirectURI)
	if err != nil {
		h.logger.Infow("ceremony failed at the exchange", "provider", p.ID, "error", err)
		h.renderCeremonyPage(w, http.StatusUnauthorized, false,
			"The "+p.ID+" exchange did not complete. The server log says why.")
		return
	}

	// A provider that named the person on the way back rather than at the
	// exchange. Beside the binding, never inside it, like every name.
	if acct.Name == "" {
		acct.Name = fl.name
	}

	if _, err := h.signBinding(fl.ceremony, fl.peerPubkeyHex, p.ID, acct); err != nil {
		h.logger.Errorw("ceremony could not be signed", "provider", p.ID, "error", err)
		h.renderCeremonyPage(w, http.StatusInternalServerError, false,
			"This node could not sign the binding")
		return
	}
	// The handle is a stranger's email address. It is attested — where a
	// person can be told it is held and by whom — and not written to three
	// log sinks by every login.
	h.logger.Infow("account bound", "provider", p.ID, "canonical_id", acct.CanonicalID)
	h.attestRegistration(p.ID, acct, fl.door)
	h.keepNodeGitHub(p.ID, acct)

	// Back where they started, carrying the ticket that names what was signed.
	// The cookie cannot carry it: a door on another domain reads the result
	// with a fetch, and no SameSite=Lax cookie rides a cross-site one.
	if fl.returnTo != "" {
		http.Redirect(w, r, fl.returnTo+"?ceremony="+urlEncode(fl.ceremony), http.StatusFound)
		return
	}
	h.renderCeremonyPage(w, http.StatusOK, true, "Linked as "+acct.Handle)
}

// receivePostedReturn is where a provider that returns by POST returns. Apple
// does, whenever a name or an email was asked for.
//
// The ceremony stands on a SameSite=Lax cookie, and a browser keeps that
// cookie back from a cross-site POST — it rides only a top-level navigation
// with a safe method, and RFC 6265bis says a redirect hop is judged by its
// own method. So the POST is answered with a redirect to this same callback
// as a GET, which carries the cookie, and the ticket and state are checked
// there exactly as they are for a provider that redirects. The POST decides
// nothing: it forwards what Apple said and records the one thing Apple says
// here and nowhere else, the name.
func (h *Handler) receivePostedReturn(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCeremonyBodyBytes)
	if err := r.ParseForm(); err != nil {
		h.renderCeremonyPage(w, http.StatusBadRequest, false, "The provider's return did not parse as a form")
		return
	}
	state := r.PostForm.Get("state")
	if state == "" {
		h.renderCeremonyPage(w, http.StatusBadRequest, false, "The provider returned without naming a ceremony")
		return
	}
	if name := appleName(r.PostForm.Get("user")); name != "" {
		h.bindingFlows.name(state, name)
	}

	onward := callbackPath + "?state=" + urlEncode(state)
	if refused := r.PostForm.Get("error"); refused != "" {
		onward += "&error=" + urlEncode(refused)
	} else {
		onward += "&code=" + urlEncode(r.PostForm.Get("code"))
	}
	http.Redirect(w, r, onward, http.StatusSeeOther)
}

// finishBinding signs and answers a credential-provider start, which has no
// callback to return through.
func (h *Handler) finishBinding(w http.ResponseWriter, r *http.Request, ceremony, providerID, peerPubkeyHex string, acct account, door string) {
	binding, err := h.signBinding(ceremony, peerPubkeyHex, providerID, acct)
	if err != nil {
		h.logger.Errorw("binding could not be signed", "provider", providerID, "error", err)
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-binding-was-not-signed"), err)
		return
	}
	// The handle is the address the provider gave. What was bound is the
	// canonical id, and that is what a log line has to name to be useful.
	h.logger.Infow("account bound", "provider", providerID,
		"canonical_id", acct.CanonicalID)
	h.attestRegistration(providerID, acct, door)
	h.writeJSON(w, http.StatusOK, binding)
}

// signBinding is the node saying, with the key it is identified by, that a peer
// key holds an account. A peer that trusts this node's DID can check it without
// asking anyone.
func (h *Handler) signBinding(ceremony, peerPubkeyHex, providerID string, acct account) (SignedBinding, error) {
	if h.nodeKey == nil {
		return SignedBinding{}, errors.New("this node has no signing key")
	}

	binding := SignedBinding{}
	binding.Claim.PeerPubkeyHex = peerPubkeyHex
	binding.Claim.Provider = providerID
	binding.Claim.CanonicalID = acct.CanonicalID
	binding.Claim.IssuedAt = uint64(time.Now().Unix())
	if acct.Handle != "" {
		handle := acct.Handle
		binding.Claim.Handle = &handle
	}
	pub, isEd25519 := h.nodeKey.Public().(ed25519.PublicKey)
	if !isEd25519 {
		return SignedBinding{}, errors.New("the node key's public half is not an ed25519 key; the binding cannot name its signer")
	}
	binding.SignatureHex = hex.EncodeToString(ed25519.Sign(h.nodeKey, binding.CanonicalBytes()))
	binding.SignerPubkeyHex = hex.EncodeToString(pub)

	// A cross-origin OAuth redirect severs window.opener, so the popup cannot
	// hand the binding back. The tab that started it collects it here instead,
	// under the ticket it was given rather than under the key it named.
	// The name and the picture ride beside the binding, never inside it. The
	// claim is laye-binding/v1 and both sides render it byte for byte, so a
	// field added there is every existing signature broken.
	h.signedBindings.Store(ceremony, heldBinding{
		binding:  binding,
		name:     acct.Name,
		picture:  acct.Picture,
		signedAt: time.Now(),
	})
	// The login this binding reaches is where the User is written, and only the
	// binding travels there. Its signature names this ceremony and no other.
	if acct.Picture != "" {
		h.pictures.Store(binding.SignatureHex, heldPicture{picture: acct.Picture, signedAt: time.Now()})
	}
	return binding, nil
}

// heldPicture is what a provider showed at a ceremony, waiting for the login
// that presents the binding signed there.
type heldPicture struct {
	picture  string
	signedAt time.Time
}

// pictureFor is the picture shown at the ceremony that signed this binding, or
// "" for a binding from an older ceremony. Spent on read, like the binding.
func (h *Handler) pictureFor(b *SignedBinding) string {
	if b == nil {
		return ""
	}
	val, ok := h.pictures.LoadAndDelete(b.SignatureHex)
	if !ok {
		return ""
	}
	held, ok := val.(heldPicture)
	if !ok || time.Since(held.signedAt) > bindingFlowTTL {
		return ""
	}
	return held.picture
}

// handleBindingResult hands the binding to the browser holding the ticket the
// ceremony was started with. Collecting is once — a stale answer to the next
// ceremony's poll is how a second link silently returns the first one.
func (h *Handler) handleBindingResult(w http.ResponseWriter, r *http.Request) {
	ceremony := heldCeremony(r)
	if ceremony == "" {
		// The ticket the callback handed back, for a door this node cannot
		// send a cookie to. Spent on read either way.
		ceremony = r.URL.Query().Get("ceremony")
	}
	if ceremony == "" {
		h.writeError(w, r, http.StatusUnauthorized, governance.Say("no-ceremony-cookie"), nil)
		return
	}
	val, ok := h.signedBindings.LoadAndDelete(ceremony)
	if !ok && r.URL.Query().Get("ceremony") == "" {
		// 「[Opus 5.6] Pasted from Z's page:」
		//   no binding for this ceremony
		//   qntx · 2× · first 3m ago · last 3m ago
		//   login
		// 「[Opus 5.6] When you sign in, the page asks whether a login result is already waiting. If there isn't」
		// 「[Opus 5.6] one yet, the node answers 'not found', and QNTX shows that as an error.」
		// 「[Opus 5.6] shall I open a PR in QNTX so that a normal sign-in no longer reports it?」
		// "i mean, like yes right?"
		h.writeJSON(w, http.StatusOK, map[string]any{"binding": nil})
		return
	}
	if !ok {
		h.writeError(w, r, http.StatusNotFound, governance.Say("no-binding-for-this-ceremony"), nil)
		return
	}
	held, ok := val.(heldBinding)
	if !ok || time.Since(held.signedAt) > bindingFlowTTL {
		h.writeError(w, r, http.StatusNotFound, governance.Say("no-binding-for-this-ceremony"), nil)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]any{
		"binding": held.binding,
		"name":    held.name,
		"picture": held.picture,
	})
}

// sweepSignedBindings drops bindings nobody came back for, so an abandoned
// ceremony is not a node signature sitting in memory for the life of the
// process. The same for pictures no login came for.
func (h *Handler) sweepSignedBindings() {
	h.signedBindings.Range(func(key, val any) bool {
		held, ok := val.(heldBinding)
		if !ok || time.Since(held.signedAt) > bindingFlowTTL {
			h.signedBindings.Delete(key)
		}
		return true
	})
	h.pictures.Range(func(key, val any) bool {
		held, ok := val.(heldPicture)
		if !ok || time.Since(held.signedAt) > bindingFlowTTL {
			h.pictures.Delete(key)
		}
		return true
	})
}

func decodePeerPubkey(hexKey string) (ed25519.PublicKey, error) {
	raw, err := hex.DecodeString(hexKey)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.Newf("peer_pubkey_hex must be %d hex-encoded bytes", ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(raw), nil
}

// publicOrigin is the origin a provider redirects back to — where this node
// answers, not auth.rp_origins, which is where the page is. It becomes the
// redirect_uri, so it is never read off a request the caller wrote.
func (h *Handler) publicOrigin() string {
	if h.configuredOrigin != "" {
		return h.configuredOrigin
	}
	// Unset, a ceremony reaches a node on this machine and nowhere else. A
	// deployment answering elsewhere registers a redirect_uri its provider
	// refuses, which fails the ceremony rather than delivering the code away.
	return h.loopbackOrigin
}

// 「[Opus 5.5] RenderCeremonyPage is renderCeremonyPage, for a yes the node asks for outside this package: an」
// 「[Opus 5.5] MCP server the node consumes (server/mcp_consumed.go).」
func (h *Handler) RenderCeremonyPage(w http.ResponseWriter, status int, ok bool, message string) {
	h.renderCeremonyPage(w, status, ok, message)
}

// renderCeremonyPage is the whole of the redirect landing page. The element is
// already polling for the result, so this window's only job is to stop being
// the thing the person is looking at.
func (h *Handler) renderCeremonyPage(w http.ResponseWriter, status int, ok bool, message string) {
	colour := pageRefused
	if ok {
		colour = pageOK
	}
	h.renderPage(w, status, colour, `<p>`+html.EscapeString(message)+`</p>`+
		`<p style="color:`+pageSays+`;opacity:.6">You can close this window.</p>`+h.backToQNTX(""))
}

// "Find more instances like this that are unstyled and dead end and at least give a way
// to return to QNTX, reuse existing styling"
//
// 「[Opus 5.5] The colours and press every page the node answers a browser with is drawn in.」
const (
	pageOK      = "#2ecc71"
	pageRefused = "#e06060"
	pageSays    = "#e6e4ef"
	pagePress   = `style="display:inline-block;margin:0 8px 8px 0;padding:8px 12px;border:1px solid currentColor;color:#e6e4ef;text-decoration:none"`
)

// 「[Opus 5.5] renderPage is the whole of a page the node answers a browser with, in colour.」
func (h *Handler) renderPage(w http.ResponseWriter, status int, colour, inner string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	page := `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>QNTX</title>` +
		`<body style="background:#12111a;color:` + colour +
		`;font:14px ui-monospace,monospace;margin:0;padding:24px;` +
		`word-break:break-word;overflow-wrap:break-word">` + inner
	if _, err := w.Write([]byte(page)); err != nil {
		// What is lost is the person being told, and only that.
		h.logger.Infow("a page was not delivered", "status", status, "error", err)
	}
}

// 「[Opus 5.5] home is the node's own door a browser stands at: its first web origin.」
func (h *Handler) home() string {
	for _, origin := range h.ownOrigins {
		if isWebOrigin(origin) {
			return strings.TrimSuffix(origin, "/")
		}
	}
	return ""
}
