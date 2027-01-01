package auth

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/ory/fosite"
	"github.com/teranos/QNTX/internal/admission"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/measure"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"

	_ "embed"
)

//go:embed auth_login.html
var loginHTML []byte

const sessionCookieName = "qntx_session"

// SessionCookie is the cookie a passkey session is carried in, as the agent
// card declares it (A2A §13.3).
const SessionCookie = sessionCookieName

// Handler provides WebAuthn authentication endpoints and middleware.
type Handler struct {
	// 「[Opus 5.5] Present says of a peer, by its did, whether it holds its presence in etcd」
	// 「[Opus 5.5] (server/nodes_present.go); known is false while nobody can say. Nil asks」
	// 「[Opus 5.5] every peer.」
	Present func(did string) (present, known bool)

	webauthn *webauthn.WebAuthn
	// ownOrigins is rp_origins as am.toml gave it: the door onto default. The
	// relying party above holds only the web ones; an app's scheme is here.
	ownOrigins []string
	creds      *credentialStore
	// users is who the routes above reach (ADR-031). Nil on a backend with no
	// User store, which makes admission record nothing rather than fail.
	users UserStore
	// Held across the read-then-write that creates a User. One process only:
	// two nodes on one location still race, and nothing arbitrates that.
	creating sync.Mutex
	// 「[Opus 5.5] Held across the look-then-write that hands an agent its token, for the」
	// 「[Opus 5.5] same reason and with the same reach.」
	sessions       *sessionStore
	becomings      becomings
	layeChallenges layeChallenges
	bindingFlows   bindingFlows
	pendingLogins  pendingLogins
	// auth.root_identities and auth.binding_signers, re-read when am.toml
	// changes so revocation lands without a restart.
	identities identityLists
	// auth.provider.google, with the secret already resolved. Nil on a node
	// configured for no Google, which is what keeps it out of what the door
	// offers rather than drawing a button that could only fail.
	google *OperatorClient
	// googleCloud connects the node to Google Cloud on ROOT's yes.
	googleCloud GoogleCloudConnect
	// googleCloudProjects is what ROOT's account sees to select from, and
	// googleCloudLetGo lets ROOT's token go when no setup will.
	googleCloudProjects GoogleCloudProjects
	googleCloudLetGo    func(token string)
	googleCosts         GoogleThingConnect
	googleAgy           GoogleThingConnect
	googleKey           GoogleKeyConnect
	googleNext          func() []GoogleCloudPress
	cloudPicksMu        sync.Mutex
	cloudPicks          map[string]cloudPick
	// auth.provider.apple, the same way: the key already resolved, nil on a
	// node configured for no Apple.
	apple *OperatorClient
	// auth.provider.github, the same way as Google.
	github *OperatorClient
	// 「[Opus 5.6] auth.provider.azure: a client and its tenant, nil on a node configured for none.」
	azure *OperatorClient
	// 「[Opus 5.6] identityToken is the node saying who it is to an audience, as an OIDC issuer.」
	identityToken func(audience string) (string, error)
	// auth.provider.github's private_key with its client_id, resolved: the App
	// acting as itself. Nil on a node whose am.toml names no key.
	githubApp *OperatorClient
	nodeKey   ed25519.PrivateKey // the node DID key; this node signs bindings with it
	overNATS  AsksOverNATS       // 「[Opus 5.6] How a peer is asked over NATS. Nil on a node with none.」
	// auth.public_origin: where this node answers, which a ceremony's
	// redirect_uri is built from. Empty falls back to loopbackOrigin.
	configuredOrigin string
	// Where this node answers on the machine running it. A ceremony that has
	// been given no public origin can reach here and nowhere else.
	loopbackOrigin string
	signedBindings sync.Map // ceremony ticket -> the binding this node signed under it
	pictures       sync.Map // binding signature -> the picture the provider showed at that ceremony
	// The way home from a door: ticket -> the door a passkey login began at,
	// and ticket -> the session waiting for that door to collect it.
	homewards    sync.Map
	heldSessions sync.Map
	// The way home from a client (oauth.go): ticket -> the authorize request
	// parked while the passkey is done. fosite is built once, from what this
	// handler holds, the first time a client sends somebody.
	authorizings sync.Map
	// An agent's sign-in (device.go): device code -> the sign-in, and journey ticket -> its device code.
	devices        sync.Map
	deviceJourneys sync.Map
	oauthOnce      sync.Once
	oauthProvider  fosite.OAuth2Provider
	// Held atomically: the sweep goroutine reads it without ever calling
	// oauth(), so sync.Once orders nothing between them.
	oauthStore atomic.Pointer[oauthStore]
	// Every node's client assertion the token endpoint accepted, until it expires.
	assertions spentAssertions
	// nodes.primary: whose tokens this one also accepts, and what it said of each.
	issuers []string
	// The did:key each issuer says it signs as, asked once (signed.go).
	issuerDIDs sync.Map
	// laye.did: the laye in front of this node, whose signature carries a
	// session on the grant this node holds for it (laye.go).
	laye string
	// What laye's etcd says a key is: the person whose passkey said yes to it
	// (laye_says.go). Nil asks nobody.
	layeSays LayeSays
	// 「[Fable 5.2] laye's record of whose User a route is (laye_says.go).」
	layeUserOf LayeUserOf
	// outOfReach is told of each request refused for reach, the route and who
	// was refused, so the reach it lacked waits on a person (out_of_reach.go). Nil tells nobody.
	outOfReach func(admitted Admission, route string) string
	// unknownKey is told of each key that signed as itself for this node and
	// is held nothing for, so admitting it waits on a person (unknown_key.go). Nil tells nobody.
	unknownKey  func(did, label string)
	unknownKeys unknownKeys
	// layeDelivered runs what laye hands for this node's agent (laye_delivered.go). Nil runs nothing.
	layeDelivered func(ctx context.Context, delivered LayeDelivered) (string, error)
	// 「[Fable 5.2] layeHandedTo answers the did:key of the laye this node hands to, where none is in front of it. Nil knows none.」
	layeHandedTo func(ctx context.Context) (string, error)
	issued        issuedAnswers
	// nodes.primary: where this node's people log in, and who is on their way there.
	loginAt string
	// direct is where this node reaches a peer itself, by the name the primary calls it (nodes.direct).
	direct          map[string]string
	logsInElsewhere bool
	elsewhere       elsewhereJourneys
	// How this primary asks GitHub for a peer (github_for_peers.go).
	githubForPeers         GitHubGet
	githubLocationForPeers GitHubLocate
	// 「[Opus 5.6] What each peer may still ask of GitHub, and of the lines (peer_budget.go).」
	githubAsks peerBudget
	lineAsks   peerBudget
	errorAsks  peerBudget
	// 「[Opus 5.6] errorsForPeers answers a peer's read of the errors kept here (errors_for_peers.go).」
	errorsForPeers ErrorsForPeer
	// nodes.peers: this primary's peers, by did:key and by name.
	nodes map[string]Client
	// 「[Opus 5.5] What each peer's own signed card says it is called (peer_names.go).」
	peerNames peerNames
	// 「[Opus 5.5] auth.grants: a live grant for each key it lists, by did:key, re-read」
	// 「[Opus 5.5] when am.toml changes.」
	declared atomic.Pointer[map[string]TokenInfo]
	// 「[Opus 5.5] auth.grants' roles and auth.words: the lines ROOT says in am.toml, read」
	// 「[Opus 5.5] beside the store's, re-read with the grants.」
	declaredRoles atomic.Pointer[declaredLines]
	tokens        TokenStore // bearer token path; may be nil during init
	attestor      Attestor   // records admissions; nil until the store is up
	// roles is the read half attestor is not: who holds what in a namespace,
	// read back out of the system store. Nil until the store is up, and a nil
	// reader is a node where nobody holds a role.
	roles RoleReader
	// footing is where a person may stand, answered by the stores outside
	// this package. Nil lets nobody step.
	footing Footing
	// What roles has read, per namespace. The node is the only writer of a
	// grant, so a write is what drops it.
	held          heldRoles
	ceremonies    ceremonies
	secureCookies bool     // true when auth.rp_origins says a browser reaches this over https
	refused       refusals // what the status line reports about callers turned away
	shed          *Shed    // the callers turned away while the node is slow; nil turns nobody away
	// Every door this node answers, by the origin that reaches it.
	// The node's own relying party is the door onto default and is always in
	// here; am.toml adds the rest.
	doors doors
	// The friends ROOT invited (ADR-031), what the mail goes out with, and
	// the page the links open on. Nil invitations is a node with no db.
	invitations  *invitationTable
	inviteMailer InvitationMailer
	invitePage   string
	// kept is what an invitation's namespace is held against. Set whenever
	// auth is, by SetNamespaces.
	kept     NamespacesKept
	logger   *zap.SugaredLogger
	corsWrap func(http.HandlerFunc) http.HandlerFunc
}

// New creates an auth handler. corsWrap is the server's CORS middleware —
// auth routes need CORS headers but not auth checking.
//
// rpID and rpOrigins come from [auth] rp_id / rp_origins in am.toml. Empty
// rpID falls back to "localhost"; empty rpOrigins falls back to loopback URLs
// derived from serverPort/frontendPort — local dev works with no config.
// server/init.go enforces that rpID must be set when bind_address is non-
// loopback and auth.enabled is true (browsers reject any WebAuthn ceremony
// whose RPID isn't a registrable domain suffix of the origin).
func New(db *sql.DB, rpID string, rpOrigins []string, serverPort, frontendPort int, sessionExpiryHours int, logger *zap.SugaredLogger, corsWrap func(http.HandlerFunc) http.HandlerFunc, tokens TokenStore, users UserStore, secureCookies bool, rootIdentities, bindingSigners []string) (*Handler, error) {
	// A node with login keeps its Users in the operational db on every backend
	// (ADR-037): a handler given none is a wiring mistake, not a kind of node.
	if users == nil {
		return nil, errors.New("auth was given no User store")
	}
	if rpID == "" {
		rpID = "localhost"
	}
	if len(rpOrigins) == 0 {
		rpOrigins = []string{
			fmt.Sprintf("http://localhost:%d", serverPort),
		}
		if frontendPort != serverPort {
			rpOrigins = append(rpOrigins, fmt.Sprintf("http://localhost:%d", frontendPort))
		}
	}

	// rp_origins is the door onto default. An app's scheme stands there too,
	// as a return address; the relying party is told the web origins alone.
	w, err := webauthn.New(&webauthn.Config{
		RPDisplayName: "QNTX",
		RPID:          rpID,
		RPOrigins:     webOrigins(rpOrigins),
		Timeouts:      ceremonyTimeouts(),
	})
	if err != nil {
		return nil, errors.Wrap(err, "failed to create WebAuthn instance")
	}

	h := &Handler{
		webauthn:               w,
		ownOrigins:             rpOrigins,
		githubForPeers:         asksGitHubForNobody,
		githubLocationForPeers: locatesGitHubForNobody,
		creds:                  newCredentialStore(db, logger),
		sessions:               newSessionStore(sessionExpiryHours).kept(db, logger),
		invitations:            newInvitationTable(db),
		tokens:                 tokens,
		users:                  users,
		secureCookies:          secureCookies,
		loopbackOrigin:         fmt.Sprintf("http://127.0.0.1:%d", serverPort),
		logger:                 logger,
		corsWrap:               corsWrap,
	}
	h.SetIdentities(rootIdentities, bindingSigners)
	if err := h.becomings.kept(db, logger); err != nil {
		return nil, err
	}
	// The node's own relying party is the door onto default, open before
	// am.toml names any other. SetDoors with nothing to add cannot fail — it
	// only reads what webauthn.New already accepted above.
	if err := h.SetDoors(nil); err != nil {
		return nil, errors.Wrapf(err, "the door onto %s did not open (rp_id=%q)", NamespaceDefault(), rpID)
	}
	return h, nil
}

// SetIdentities replaces who may log in and whose bindings are trusted. The
// config watcher calls this, so striking an account out of am.toml revokes it
// and every device enrolled under it without waiting for a restart.
func (h *Handler) SetIdentities(rootIdentities, bindingSigners []string) {
	h.identities.set(rootIdentities, bindingSigners)
}

// SetGoogleClient hands the handler the OAuth client this node's operator
// registered with Google, or takes it away when either half is missing. The
// config watcher calls this, so adding [auth.provider.google] to am.toml puts
// Google on the door without waiting for a restart.
func (h *Handler) SetGoogleClient(id, secret string) {
	if id == "" || secret == "" {
		h.google = nil
		return
	}
	h.google = &OperatorClient{ID: id, Secret: secret}
}

// SetGitHubClient hands the handler the OAuth client this node's operator
// registered with GitHub, or takes it away when either half is missing. The
// config watcher calls this, so adding [auth.provider.github] to am.toml puts
// GitHub on the door without waiting for a restart.
func (h *Handler) SetGitHubClient(id, secret string) {
	if id == "" || secret == "" {
		h.github = nil
		return
	}
	h.github = &OperatorClient{ID: id, Secret: secret}
}

// 「[Opus 5.6] SetAzureClient hands the handler the client this node's operator registered」
// 「[Opus 5.6] with Azure and the tenant it signs in, or takes Azure away when either is」
// 「[Opus 5.6] missing. The config watcher calls this, as it does for the others.」
func (h *Handler) SetAzureClient(id, tenantID string) {
	client := OperatorClient{ID: id, TenantID: tenantID}
	if !client.inTenant() {
		h.azure = nil
		return
	}
	h.azure = &client
}

// 「[Opus 5.6] SetIdentityToken hands the handler the node's own word on who it is, which is」
// 「[Opus 5.6] what a client with no secret is spent with.」
func (h *Handler) SetIdentityToken(says func(audience string) (string, error)) {
	h.identityToken = says
}

// SetAppleClient hands the handler what this node's operator registered with
// Apple — a Services ID, the team it belongs to, and the key Apple issued
// under that team, by id and by value — or takes Apple away when any part is
// missing. The config watcher calls this, so adding [auth.provider.apple] to
// am.toml puts Apple on the door without waiting for a restart.
func (h *Handler) SetAppleClient(clientID, teamID, keyID, privateKey string) {
	client := OperatorClient{ID: clientID, Secret: privateKey, TeamID: teamID, KeyID: keyID}
	if !client.signs() {
		h.apple = nil
		return
	}
	h.apple = &client
}

// SetPublicOrigin fixes the origin a provider redirects back to. Unset, it is
// this machine's loopback origin (publicOrigin): it is never read off a request,
// so no header chooses where the authorization code is delivered.
func (h *Handler) SetPublicOrigin(origin string) {
	h.configuredOrigin = strings.TrimSuffix(strings.TrimSpace(origin), "/")
}

// SetNodeKey hands the handler the node DID's private key, which is what it
// signs account bindings with.
func (h *Handler) SetNodeKey(key ed25519.PrivateKey) {
	h.nodeKey = key
}

// Middleware gates a route on who is presenting and on what a line granted.

// API/WS requests without a valid session get 401. Page requests get
// redirected to /auth/login. An admission no line granted gets 403.
//
// route is the reach table's own pattern for the path this middleware guards
// (server/reach/table.go), not the request's r.URL.Path — it is what the
// admitted and refused metrics are sliced by.
func (h *Handler) Middleware(route string, reach Reach, next http.HandlerFunc) http.HandlerFunc {
	// TODO(#578): Verify user DID → node DID delegation instead of session cookie
	return func(w http.ResponseWriter, r *http.Request) {
		// The served request's span is named by its route, so what a caller
		// was answered is read in the trace and not in the node's log.
		span := trace.SpanFromContext(r.Context())
		span.SetName(r.Method + " " + route)
		span.SetAttributes(attribute.String("http.route", route))

		// The node asking itself in process presents nothing: it is admitted
		// as it asked, and held to the reach table as anyone is (in_process.go).
		if admitted, inside := inProcessAdmission(r.Context()); inside {
			if !reach.Admits(admitted) {
				refusedOn(r, "out-of-reach")
				h.rejectOutOfReach(w, r, admitted, route, reach)
				return
			}
			next(w, r.WithContext(WithAdmission(r.Context(), admitted)))
			return
		}
		p := h.presented(r)
		if p.turnedAway {
			refusedOn(r, "turned-away")
			h.rejectTurnedAway(w, r)
			return
		}

		admitted, ok := h.admissionOf(p)
		if !ok {
			h.rejectUnauthenticated(w, r, p)
			return
		}
		// The switch on the person, read here so it reaches every session and
		// every token already out there (ADR-031).
		by, err := h.switchedOff(admitted)
		if err != nil {
			refusedOn(r, "unanswered")
			h.rejectUnanswered(w, r, admitted, err)
			return
		}
		if by != "" {
			refusedOn(r, "switched-off")
			h.rejectSwitchedOff(w, r, admitted, by)
			return
		}
		if by, refused := h.notThemselves(p, admitted.UserID); refused {
			refusedOn(r, "become")
			h.rejectBecome(w, r, admitted.UserID, by)
			return
		}
		if !reach.Admits(admitted) {
			refusedOn(r, "out-of-reach")
			h.rejectOutOfReach(w, r, admitted, route, reach)
			return
		}
		measure.Count(measure.Admitted, 1,
			measure.String(measure.AttrLevel, admitted.LevelName()),
			measure.String(measure.AttrRoute, route),
		)
		span.SetAttributes(attribute.String("qntx.level", admitted.LevelName()))
		ctx := WithAdmission(r.Context(), admitted)
		ctx = context.WithValue(ctx, gatedKey{}, p)
		next(w, r.WithContext(ctx))
	}
}

// admissionOf is who a request is and how much, whichever way it came in.

// False is nobody: no credential, or one nothing admits any more. It never
// means the route is not theirs — that is the grant's answer, asked after.
func (h *Handler) admissionOf(p Presented) (Admission, bool) {
	// The token names its own namespace, so this is where a request is routed
	// rather than defaulted.
	if grant := p.Bearer; grant != nil {
		// A client authenticates at the token endpoint and nowhere else.
		// The secret an app holds is not a credential that reaches
		// a route, whoever minted it.
		if grant.Level == LevelOAuth {
			h.logger.Infow("Bearer token refused",
				"did", grant.DID,
				"reason", "a client is not a bearer")
			return Admission{}, false
		}
		// A refresh token is written down the way every token is, so a
		// restart keeps it and revocation reaches it. It is spent at the
		// token endpoint for an access token, and is not one.
		if grant.Level == LevelRefresh {
			h.logger.Infow("Bearer token refused",
				"did", grant.DID,
				"reason", "a refresh token is not a bearer")
			return Admission{}, false
		}
		// A namespace's GitHub token is spent at GitHub by the node (ADR-043).
		if grant.Level == LevelGitHub {
			h.logger.Infow("Bearer token refused",
				"minted_by", quoteIdentity(grant.MintedBy),
				"reason", "a GitHub token is not a bearer")
			return Admission{}, false
		}
		// "all other nodes are peers of the primary"
		// A peer node the primary vouched for is no person, and stands on no
		// list of people: on k, 2026-11-21 22:08:32, l's file was refused with
		// "the identity is not listed". What admits it is the primary's
		// signature, and it is admitted as a peer and nothing more: PEER
		// reaches what a line of the tablet names it for.
		if grant.Level == LevelPeer {
			if !h.signsForItsPeople(grant.DID) {
				h.logger.Infow("Bearer token refused",
					"did", grant.DID,
					"reason", "named a peer by a signer that is not this node's primary")
				return Admission{}, false
			}
			return admission.Granted(Admission{
				Namespaces:  grant.Namespaces,
				Identity:    grant.MintedBy,
				DisplayName: grant.MintedByDisplayName,
				Grant:       grant,
			}, LevelPeer, nil, false, h.WordsOf(nil)), true
		}
		// A token speaks for whoever minted it, so striking them out
		// of am.toml has to reach it too. An empty list strikes out everyone.
		if !h.stillAdmitted(grant.MintedBy) {
			h.logger.Infow("Bearer token refused",
				"minted_by", quoteIdentity(grant.MintedBy),
				"reason", "the identity that minted it is no longer listed")
			return Admission{}, false
		}
		// A token the flow issued through a client is the person who said yes
		// at the passkey: "my oauth should hjust have that permission". It is
		// admitted the way their session is, level and roles asked now.
		//
		// Unless nobody said yes: a token the client_credentials grant issued
		// is the client's own (RFC 6749 §4.4), written at TOKEN, and TOKEN is
		// no person's level. It falls through and is admitted as the token it
		// is — narrowed by what lines grant its label, never by what the
		// person who minted the door may do.
		if grant.ClientDID != "" && grant.Level != LevelToken {
			// Through a minted client it is a connector, and reaches what the
			// lines grant the client's label (ADR-038). A device sign-in is its
			// own client, and a peer is a node: both stay the person.
			client, minted := h.clientByDID(grant.ClientDID)
			// ROOT's client is ROOT, and nobody once its ROOT is not (ADR-038).
			//
			// "as ROOT, everything ROOT reaches"
			if minted && client.Root {
				if h.levelOf(grant.MintedBy) != LevelRoot {
					h.logger.Infow("Bearer token refused",
						"minted_by", quoteIdentity(grant.MintedBy),
						"reason", "issued through ROOT's client, to somebody who is not ROOT")
					return Admission{}, false
				}
				return h.admittedAsThePerson(*grant), true
			}
			if minted && !client.Node {
				return h.admittedAsConnector(*grant), true
			}
			// "laye owns identity, laye owns login, laye owns A2A"
			// "this is what i was trying to make easier in a way."
			//
			// 「[Fable 5.2] A connector the issuer keeps itself was minted by nobody here. The」
			// 「[Fable 5.2] issuer says it is one, and it is admitted as one: at CONNECTOR, in」
			// 「[Fable 5.2] the namespace the issuer names, reaching what the lines grant its」
			// 「[Fable 5.2] label. Taken at its word this only narrows: without it the same」
			// 「[Fable 5.2] token is the person.」
			if !minted && grant.ConnectorAtIssuer {
				return h.admittedAsConnector(*grant), true
			}
			return h.admittedAsThePerson(*grant), true
		}
		// 「[Opus 5.5] A token holds roles by its label, its name.」
		holder := grant.Label
		// What kind of token this is was decided when it was minted, so it is
		// read off the record rather than settled here for all of them.
		admitted := Admission{
			Namespaces: grant.Namespaces,
			Identity:   grant.MintedBy,
			// Recorded at minting, so a bearer names the person it speaks for
			// without a lookup on the request path.
			UserID:      grant.MintedByUser,
			DisplayName: grant.MintedByDisplayName,
			Grant:       grant,
			// Empty on a token nothing issued through a client. A client's own
			// token names the client here, so a connector is still known to be
			// one (ADR-038) when it comes for itself.
			ClientDID: grant.ClientDID,
		}
		// A token holds roles by its label, its name, so a grant is one kind of
		// line whether it names a person or a program. In every namespace the
		// token names, and in system.
		var roles []string
		for _, namespace := range grant.Namespaces {
			roles = append(roles, h.RolesOfToken(holder, namespace)...)
		}
		seesSystem := len(h.RolesOfToken(holder, NamespaceSystem)) > 0
		return admission.Granted(admitted, grant.Level, roles, seesSystem, h.WordsOf(roles)), true
	}

	identity, ok := p.Admitted()
	if !ok {
		return Admission{}, false
	}
	// How much, read from what admitted them rather than asserted here.
	// Whether they are still in and how far in are the same question, so it is
	// asked once: there is no way in that the level does not know about.

	// Login asks this, and so does every request after it. Otherwise a session
	// outlives whatever admitted it.
	level := h.levelOf(identity)
	if level == "" {
		h.logger.Infow("Session refused",
			"identity", quoteIdentity(identity),
			"reason", "nothing admits this identity")
		return Admission{}, false
	}
	admitted := Admission{
		Identity: identity,
		// Carried on the session since login, so this costs nothing.
		UserID:      p.UserID,
		DisplayName: p.DisplayName,
	}
	// A door names a namespace (ADR-032), so the door somebody registered at is
	// where their requests act. Carried on the session the same way, and for the
	// same reason: which door it was is settled at login and never re-asked.
	//
	// A User that walked up to no door names none, and reaches none. ROOT reaches
	// every namespace by its level (ADR-027).
	if p.Namespace != "" {
		admitted.Namespaces = []string{p.Namespace}
	}
	// What the person holds where they act, and whether they hold anything in
	// system. Read from the lines ROOT wrote; a node with no reader holds
	// nobody to anything, which is what nothing granted means.
	roles, seesSystem := h.holdingsOf(identity, p.Namespace)
	return admission.Granted(admitted, level, roles, seesSystem, h.WordsOf(roles)), true
}

// admittedAsThePerson is what a person's own session would be admitted as,
// built from the token that speaks for them. No Grant: a Grant is what makes
// an admission a token's, narrowed by lines, and this one is not.
func (h *Handler) admittedAsThePerson(grant Grant) Admission {
	admitted := Admission{
		Namespaces:  grant.Namespaces,
		Identity:    grant.MintedBy,
		UserID:      grant.MintedByUser,
		DisplayName: grant.MintedByDisplayName,
		ClientDID:   grant.ClientDID,
		TokenDID:    grant.DID,
		TokenLabel:  grant.Label,
	}
	roles, seesSystem := h.holdingsOf(grant.MintedBy, namespaceOf(grant))
	return admission.Granted(admitted, h.levelOf(grant.MintedBy), roles, seesSystem, h.WordsOf(roles))
}

// admittedAsConnector is a connector: the person who said yes is who it is,
// and what it reaches is what the lines grant its client's label (ADR-038).
//
// "DEFAULT DENY"
func (h *Handler) admittedAsConnector(grant Grant) Admission {
	admitted := Admission{
		Namespaces:  grant.Namespaces,
		Identity:    grant.MintedBy,
		UserID:      grant.MintedByUser,
		DisplayName: grant.MintedByDisplayName,
		ClientDID:   grant.ClientDID,
		TokenDID:    grant.DID,
		TokenLabel:  grant.Label,
	}
	// The token's label is its client's (CreateAccessTokenSession), so a grant
	// to the client is what it holds.
	var roles []string
	for _, namespace := range grant.Namespaces {
		roles = append(roles, h.RolesOfToken(grant.Label, namespace)...)
	}
	seesSystem := len(h.RolesOfToken(grant.Label, NamespaceSystem)) > 0
	// CONNECTOR is a rung no line names, so a label holding nothing is offered nothing.
	return admission.Granted(admitted, LevelConnector, roles, seesSystem, h.WordsOf(roles))
}

// holdingsOf is the roles an identity's User holds in a namespace, and
// whether that User holds any role in system. A User is reached by any number
// of routes and a grant names one of them, so it is the User that is asked.
func (h *Handler) holdingsOf(identity, namespace string) ([]string, bool) {
	if h.roles == nil {
		return nil, false
	}
	u, found, err := h.users.ByRoute(identity)
	if err != nil {
		h.logger.Errorw("could not read the User a route reaches, so what it holds is unknown",
			"route", quoteIdentity(identity), "error", err)
		return nil, false
	}
	if !found {
		return nil, false
	}
	var held []string
	if namespace != "" {
		held = h.RolesOf(u, namespace)
	}
	return held, len(h.RolesOf(u, NamespaceSystem)) > 0
}

// RegisterRoutes registers all /auth/* routes on the default mux.
// Ceremony routes use CORS middleware but bypass auth middleware.
// Token management routes require an authenticated passkey
// session — bearer tokens cannot mint new tokens.
// Routes is what this package can answer, by the path it answers on.

// It hands them back rather than registering them. A package that could put a
// route on the mux itself would be a second way onto it, and there is one way
// and it is a line in server/reach.
// MintedBy is who a token speaks for, by its DID. What a token
// wrote is filed under its DID; what is left for it on the row is filed
// under the person, so the person's other tokens and their session see it.
func (h *Handler) MintedBy(did string) (string, bool) {
	if h == nil || h.tokens == nil || did == "" {
		return "", false
	}
	// Found by its DID, and the list not read: a DID names one token.
	if found, known := h.tokenOf(did); known && found.MintedBy != "" {
		return found.MintedBy, true
	}
	return "", false
}

func (h *Handler) Routes() map[string]http.HandlerFunc {
	mux := answering{h: h, on: map[string]http.HandlerFunc{}}
	mux.answer("/auth/login", h.handleLogin)
	mux.answer("/auth/status", h.handleStatus)
	mux.answer("/auth/register/begin", h.handleRegisterBegin)
	mux.answer("/auth/register/finish", h.handleRegisterFinish)
	mux.answer("/auth/login/begin", h.handleLoginBegin)
	mux.answer("/auth/login/finish", h.handleLoginFinish)
	mux.answer("/auth/logout", h.handleLogout)
	// Walking back out and taking the device with you. Session-gated, and the
	// credential itself names which one is being dropped.
	mux.answer("/auth/forget/begin", h.handleForgetBegin)
	mux.answer("/auth/forget", h.handleForget)
	// laye as an identity provider: it holds the key, the server checks a
	// signature over a challenge it issued.
	mux.answer("/auth/laye/challenge", h.handleLayeChallenge)
	mux.answer("/auth/laye/verify", h.handleLayeVerify)
	// laye has the node mail an invitation laye holds (laye_mail.go).
	mux.answer(layeInvitedPath, h.handleLayeInvited)
	// laye has the node write a reach line its person approved on a peer (laye_reach.go).
	mux.answer(layeReachPath, h.handleLayeReach)
	// laye has the node admit a key its person approved on a peer (laye_admit.go).
	mux.answer(layeAdmitPath, h.handleLayeAdmit)
	// laye hands what was released for this node's agent (laye_delivered.go).
	mux.answer(layeDeliveredPath, h.handleLayeDelivered)
	// The ceremony: the element asks what can be linked, starts one, and collects
	// the result. Everything the provider requires happens on this side of the
	// wire, so no page holds a secret and no page holds logic.
	mux.answer("/auth/binding/providers", h.handleBindingProviders)
	mux.answer("/auth/binding/start", h.handleBindingStart)
	// A door on another domain sends people here rather than fetching, so the
	// ceremony cookie is set first-party and is still held at the callback.
	mux.answer("/auth/binding/go", h.handleBindingGo)
	mux.answer(callbackPath, h.handleBindingCallback)
	mux.answer("/auth/binding/result", h.handleBindingResult)
	// ROOT connects the node to Google Cloud, by its Google login's own client.
	mux.answer(googleCloudPath, h.handleGoogleCloud)
	mux.answer(googleCloudSelectedPath, h.handleGoogleCloud)
	// A root identity at a door does the passkey at home (ADR-030): the door
	// sends the person here, and the session goes back by ticket.
	mux.answer(homewardPath, h.handleHomeward)
	mux.answer(homewardResultPath, h.handleHomewardResult)
	// Who sent the person home, so the face can name them.
	mux.answer(journeyPath, h.handleJourney)
	// A client is a door: it sends the person here, the passkey is
	// done at home, and the code goes back by ticket through the done page.
	mux.answer(authorizePath, h.handleAuthorize)
	mux.answer(authorizeDonePath, h.handleAuthorizeDone)
	mux.answer(tokenPath, h.handleToken)
	// An agent asks to be signed in, and the person says yes at the passkey (RFC 8628).
	mux.answer(deviceAuthorizationPath, h.handleDeviceAuthorization)
	mux.answer(deviceApprovePath, h.handleDeviceApprove)
	mux.answer(deviceDonePath, h.handleDeviceDone)
	// A key that was said yes to admits a session's key, signing as itself (ADR-059).
	mux.answer(admitPath, h.handleAdmit)
	// A node asks whether a token this node issued is live, signing as itself.
	mux.answer(introspectPath, h.handleIntrospect)
	// 「[Opus 5.5] A node whose primary this is asks who the roots are, signing as itself.」
	mux.answer(rootsPath, h.handlePrimaryRoots)
	// A peer asks for the lines about the namespaces it serves, signing as itself.
	mux.answer(linesPath, h.handleLines)
	// A peer asks GitHub through this node, signing as itself.
	mux.answer(githubForPeersPath, h.handleGitHubForPeers)
	mux.answer(githubLocationForPeersPath, h.handleGitHubLocationForPeers)
	// 「[Opus 5.6] A peer asks for the errors kept here, signing as itself.」
	mux.answer(errorsForPeersPath, h.handleErrorsForPeers)
	// A peer hands this node a file for another peer, signing as itself.
	mux.answer(filesForPeersPath, h.handleFilesForPeers)
	// A node whose people log in at another sends them there and takes them back.
	mux.answer(elsewherePath, h.handleElsewhere)
	mux.answer(elsewhereBackPath, h.handleElsewhereBack)
	// The primary carries a request for a peer to it, and the peer decides who is in.
	mux.answer(peerPath, h.handlePeer)
	// Discovery documents: how a client that has never seen this node finds
	// its doors without being configured by hand.
	mux.answer(authorizationServerPath, h.handleAuthorizationServerMetadata)
	mux.answer(protectedResourcePath, h.handleProtectedResourceMetadata)
	// First-time setup. Public: a node nobody owns has nothing to protect but
	// the door, and seeing the ways in is not passing through one.
	mux.answer("/setup", h.HandleSetup)
	mux.answer("/setup/claim", h.HandleClaim)
	// Who the node thinks is asking (ADR-031): the User the admission resolved,
	// the accounts joined to it, the door it came in by, and the namespace it
	// acts in. Whoever is logged in reaches it, and reaches nobody else.
	// i's own path: an element's things are asked for on the element's own path,
	// rather than beside the ceremony that admitted the person.
	mux.answer("/i/", h.HandleTheUser)
	// Their picture, as the node's own image: the page's CSP lets images come
	// from the node alone.
	mux.answer("/i/picture", h.HandlePicture)
	// Arriving: a User an admission created has said nothing about itself,
	// and every User has a display_name and an email (ADR-031).
	mux.answer("/auth/user/arrival", h.HandleArrivalStatus)
	mux.answer("/auth/user/arrive", h.HandleArrive)
	// The switch on the person (ADR-031). Session-gated by the handler and not
	// by the table, because a person who is off is admitted at no gate and has
	// to reach the switch to turn themselves back on.
	mux.answer("/i/disable", h.HandleDisable)
	mux.answer("/i/enable", h.HandleEnable)
	// ROOT being itself again (ADR-031), from the session that is being a User.
	mux.answer("/i/unbecome", h.HandleUnbecome)
	// Where the person is standing is the i signum's (ADR-039), answered from
	// Standing and Step in package server.
	// Tokens and Users: the table admits ROOT and SUPER, and a read is served
	// to both. A write is a session's alone: minting, revoking, enabling a
	// token, switching a person off or on. SUPER lists and reads.
	mux.answer("/auth/tokens", h.readOrSession(h.tokensCollection))
	mux.answer("/auth/tokens/", h.readOrSession(h.handleTokenByID))
	mux.answer("/auth/users", h.readOrSession(h.usersCollection))
	mux.answer("/auth/users/", h.readOrSession(h.handleUserByID))
	// ROOT inviting a friend: the list and the invite are ROOT's, the link
	// is anyone's who holds it, and the cancel is ROOT's session's.
	mux.answer("/auth/invitations", h.readOrSession(h.invitationsCollection))
	mux.answer("/auth/invitations/", h.handleInvitation)
	return mux.on
}

// answering collects handlers by path. A map, which serves nothing.

// A node with auth.enabled = false has no handler, and the paths above are the
// same paths. They answer that this node has no login rather than going
// missing, so the surface a line grants reach to does not depend on config.
type answering struct {
	h  *Handler
	on map[string]http.HandlerFunc
}

func (a answering) answer(path string, handler http.HandlerFunc) {
	if a.h == nil {
		a.on[path] = noLoginHere
		return
	}
	a.on[path] = a.h.corsWrap(handler)
}

// noLoginHere is what the ceremony answers on a node that has no ceremony.
func noLoginHere(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, governance.Say("this-node-has-no-login"), http.StatusNotFound)
}

// tokensCollection dispatches on method for the /auth/tokens collection.
func (h *Handler) tokensCollection(w http.ResponseWriter, r *http.Request, p Presented) {
	switch r.Method {
	case http.MethodPost:
		h.handleCreateToken(w, r, p)
	case http.MethodGet:
		h.handleListTokens(w, r)
	default:
		http.Error(w, governance.Say("method-not-allowed"), http.StatusMethodNotAllowed)
	}
}

// gated is a handler that runs only behind a gate, and is handed what the gate
// resolved rather than reading the request again.

// Taking a Presented is the whole point: a handler that re-resolved could act
// on an answer the gate never saw, and the type is what stops it being written.
type gated func(http.ResponseWriter, *http.Request, Presented)

// readOrSession serves a GET to whoever the reach table let through, and
// keeps every other method behind sessionOnly. What the table admits may
// read; only a session changes anything.
func (h *Handler) readOrSession(next gated) http.HandlerFunc {
	write := h.sessionOnly(next)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			next(w, r, h.presented(r))
			return
		}
		write(w, r)
	}
}

// sessionOnly gates a handler on a valid passkey session cookie. Bearer
// tokens are rejected: a token mints no token.
func (h *Handler) sessionOnly(next gated) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := h.presented(r)
		// Minting is the one thing a struck-out account must not still be able
		// to do, because what it mints outlives the session.
		identity, ok := p.Admitted()
		if !ok || !h.stillAdmitted(identity) {
			h.refused.note(p.bearerPresented)
			h.writeError(w, r, http.StatusUnauthorized, governance.Say("no-session"), nil)
			return
		}
		// A person who is off mints nothing, for the same reason.
		who := Admission{Identity: identity, UserID: p.UserID}
		by, err := h.switchedOff(who)
		if err != nil {
			h.rejectUnanswered(w, r, who, err)
			return
		}
		if by != "" {
			h.rejectSwitchedOff(w, r, who, by)
			return
		}
		if by, refused := h.notThemselves(p, p.UserID); refused {
			h.rejectBecome(w, r, p.UserID, by)
			return
		}
		next(w, r, p)
	}
}

// StartSessionSweep starts a background goroutine that cleans expired sessions
// every 5 minutes. Call done() from your WaitGroup, listen on cancel for shutdown.
func (h *Handler) StartSessionSweep(done func(), cancel <-chan struct{}) {
	go func() {
		defer done()
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				h.sessions.sweep()
				h.unbecomeTheEnded()
				// Challenges, ceremonies and uncollected bindings are all
				// written by unauthenticated callers and expire on read, which
				// is never for anything abandoned.
				h.layeChallenges.sweep()
				h.ceremonies.sweep(time.Now())
				h.bindingFlows.sweep()
				h.pendingLogins.sweep()
				h.sweepSignedBindings()
				h.sweepHomeward()
				h.sweepAuthorizing()
				h.sweepDevices()
			case <-cancel:
				return
			}
		}
	}()
}

// rejectUnauthenticated answers in the caller's own terms: JSON for anything
// that parses JSON, a redirect to the login page for anything a person reads.
// It is also where a refusal is counted, so no path out of Middleware misses it.
func (h *Handler) rejectUnauthenticated(w http.ResponseWriter, r *http.Request, p Presented) {
	h.refused.note(p.bearerPresented)

	said, why := "no session", "no-session"
	if p.bearerPresented {
		said, why = "the token is not held here", "token-not-held"
	}
	if p.signatureRefused != "" {
		said, why = "the signature was not admitted: "+p.signatureRefused, "signature-refused"
	}
	if p.notThroughAClient {
		said, why = "the bearer presented was issued through no client", "bearer-through-no-client"
	}
	if p.Bearer != nil {
		said, why = "the identity is not listed", "identity-not-listed"
		if p.Bearer.Level == LevelOAuth {
			said, why = "a client is not a bearer", "client-as-bearer"
		}
	}

	measure.Count(measure.Refused, 1, measure.String(measure.AttrOutcome, why))
	refusedOn(r, why)

	if isAPIRequest(r) {
		// Where this resource says who issues tokens for it (RFC 9728 §5.1).
		// A client that has never seen this node starts here.
		w.Header().Set("WWW-Authenticate",
			`Bearer resource_metadata="`+h.publicOrigin()+protectedResourcePath+`"`)
		h.refuse(w, r, http.StatusUnauthorized, said)
		return
	}
	http.Redirect(w, r, "/auth/login?return="+url.QueryEscape(r.URL.String()), http.StatusSeeOther)
}

// refusedOn puts why the gate refused a request on the request's span.
func refusedOn(r *http.Request, why string) {
	trace.SpanFromContext(r.Context()).SetAttributes(attribute.String("qntx.refused", why))
}

// rejectOutOfReach turns away somebody the node knows. They are admitted; no
// line granted them this route.

// 403 and not 401: presenting the credential again changes nothing.
func (h *Handler) rejectOutOfReach(w http.ResponseWriter, r *http.Request, admitted Admission, route string, reach Reach) {
	h.logger.Infow("Route refused",
		"path", r.URL.Path,
		"level", admitted.LevelName(),
		"reaches", reach.Beyond())
	measure.Count(measure.Refused, 1,
		measure.String(measure.AttrOutcome, "out-of-reach"),
		measure.String(measure.AttrLevel, admitted.LevelName()),
		measure.String(measure.AttrRoute, route),
	)
	says := governance.Say("this-route-is-not-yours")
	if h.outOfReach != nil {
		if opens := h.outOfReach(admitted, route); opens != "" {
			says += ": " + opens
		}
	}
	h.refuse(w, r, http.StatusForbidden, says)
}

// a2aPrefix is where A2A is served, whose errors are google.rpc.Status (A2A
// §11.6) wherever they are written.
const a2aPrefix = "/a2a/"

// a2aStatus is the google.rpc.Status code §3.3.2 gives an authentication and an
// authorization error.
var a2aStatus = map[int]string{http.StatusUnauthorized: "UNAUTHENTICATED", http.StatusForbidden: "PERMISSION_DENIED"}

// refuse writes a refusal at the gate: as A2A writes an error on its own path,
// "HTTP error responses use the google.rpc.Status JSON representation" (A2A
// §11.6), and as every other refusal here elsewhere.
func (h *Handler) refuse(w http.ResponseWriter, r *http.Request, status int, message string) {
	if asksOverGRPC(r) {
		h.refuseGRPC(w, status, message)
		return
	}
	if strings.HasPrefix(r.URL.Path, ixOtelPrefix) {
		h.refuseOTLP(w, r, status, message)
		return
	}
	if !strings.HasPrefix(r.URL.Path, a2aPrefix) {
		h.writeError(w, r, status, message, nil)
		return
	}
	w.Header().Set("Content-Type", "application/a2a+json")
	w.WriteHeader(status)
	refused := map[string]any{"error": map[string]any{
		"code": status, "status": a2aStatus[status], "message": message, "details": []any{},
	}}
	if err := json.NewEncoder(w).Encode(refused); err != nil {
		h.logger.Errorw("An A2A refusal failed to send after its status was written",
			"status", status, "path", r.URL.Path, "intended_error", message, "error", err)
	}
}

// An element's own paths are asked for and never navigated to, so they answer a
// refusal in the caller's own terms like /api/ does. Without this a fetch of
// /i/ is sent to the login page and the element draws that instead of what the
// node said.
//
// /mcp is here because a client reads the refusal rather than looking at it:
// the 401 is where it is told which authorization server issues tokens for
// this resource (RFC 9728 §5.1), and a redirect to the login page says nothing
// it can act on. Without the slash, because that is the URL a connector is given.
func isAPIRequest(r *http.Request) bool {
	path := r.URL.Path
	for _, asked := range []string{"/api/", "/ws", "/i/", "/am/", "/ix/", "/mcp", "/comet/", a2aPrefix} {
		if strings.HasPrefix(path, asked) {
			return true
		}
	}
	return asksOverGRPC(r) || strings.Contains(r.Header.Get("Accept"), "application/json")
}
