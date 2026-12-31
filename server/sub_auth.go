package server

import (
	"context"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats/storage"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/internal/sacred"
	"github.com/teranos/QNTX/internal/secretref"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/namespaces"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

type authSubsystem struct{}

func (authSubsystem) Name() string { return "auth" }

// setOperatorClients resolves the OAuth clients the operator registered — the
// ones a node cannot supply for itself — and hands them to the auth handler.
// Each secret is a reference, read here once rather than at every ceremony.
//
// An unreadable reference takes that one provider off the door and leaves the
// rest standing: one provider's missing secret is not a reason a node cannot be
// logged into at all. The log names the reference so the gap is findable rather
// than silent.
func setOperatorClients(h *auth.Handler, cfg *appcfg.Config, logger *zap.SugaredLogger) {
	google := cfg.Auth.Provider.Google
	setOperatorClient(logger, "Google", google.ClientID, google.ClientSecretRef, h.SetGoogleClient)
	github := cfg.Auth.Provider.GitHub
	setOperatorClient(logger, "GitHub", github.ClientID, github.ClientSecretRef, h.SetGitHubClient)
	// The App's key is optional: without it the node logs in with GitHub and
	// spends GitHub as ever, and only acting as the App itself is refused.
	if github.PrivateKeyRef == "" {
		h.SetGitHubApp("", "")
	} else {
		setOperatorClient(logger, "The GitHub App", github.ClientID, github.PrivateKeyRef, h.SetGitHubApp)
	}

	// Apple's secret is a signing key, and the exchange names whose it is;
	// the handler takes all of that or takes Apple away.
	apple := cfg.Auth.Provider.Apple
	setOperatorClient(logger, "Apple", apple.ClientID, apple.PrivateKeyRef, func(id, key string) {
		h.SetAppleClient(id, apple.TeamID, apple.KeyID, key)
	})

	azure := cfg.Auth.Provider.Azure
	h.SetAzureClient(azure.ClientID, azure.TenantID)
	if azure.ClientID != "" && !strings.HasPrefix(h.PublicOrigin(), "https://") {
		logger.Errorw("Azure is configured but cannot read this node's keys at its public origin, so Azure is not offered",
			"client_id", azure.ClientID,
			"public_origin", h.PublicOrigin(),
		)
	}
}

// setOperatorClient is one such client. hand is the handler's setter, which
// takes two empty strings to mean the provider is not offered. The secret is
// whatever the provider calls it — Google's client secret, Apple's signing key.
func setOperatorClient(logger *zap.SugaredLogger, label, clientID, secretRef string, hand func(id, secret string)) {
	if clientID == "" {
		hand("", "")
		return
	}
	secret, err := secretref.Resolve(context.Background(), secretRef)
	if err != nil {
		hand("", "")
		logger.Errorw(label+" is configured but its secret could not be read, so "+label+" is not offered",
			"client_id", clientID,
			"secret_ref", secretRef,
			"error", err,
		)
		return
	}
	hand(clientID, secret)
	logger.Debugw(label+" identity provider enabled", "client_id", clientID)
}

// setDoors hands the auth handler every door am.toml names.
//
// The map is keyed by the namespace behind each door, so the key is the door's
// identity and the value is what a browser is told about it.
//
// A door that cannot work — an rp id no browser would accept for its origins,
// or two doors claiming one origin — is refused whole, and the doors already
// open are left as they were. Startup surfaces that as a failure to start;
// a reload leaves the node serving what it was serving.
func setDoors(h *auth.Handler, cfg *appcfg.Config, logger *zap.SugaredLogger) error {
	doors := make([]auth.Door, 0, len(cfg.Auth.Door))
	for namespace, configured := range cfg.Auth.Door {
		doors = append(doors, auth.Door{
			Namespace: namespace,
			RPID:      configured.RPID,
			Origins:   configured.Origins,
			Clients:   doorClients(logger, namespace, configured.Provider),
		})
	}

	// A door that opens is silent; one that cannot is the error returned.
	return h.SetDoors(doors)
}

// doorClients resolves the OAuth clients one door registered for itself.
//
// A door naming none is the ordinary case and gets an empty map, which is what
// falls back to the node's. A reference that will not read takes that one
// provider off that one door and leaves everything else standing.
func doorClients(logger *zap.SugaredLogger, namespace string, configured appcfg.ProviderConfig) map[string]auth.OperatorClient {
	clients := map[string]auth.OperatorClient{}
	// Every client is an id and a reference to its secret; Apple's also says
	// whose key the secret is. One loop resolves them, and what differs rides
	// alongside.
	type registered struct {
		client    auth.OperatorClient // Secret empty until the reference is read
		secretRef string
	}
	apple := configured.Apple
	for providerID, own := range map[string]registered{
		"google": {
			client:    auth.OperatorClient{ID: configured.Google.ClientID},
			secretRef: configured.Google.ClientSecretRef,
		},
		"apple": {
			client:    auth.OperatorClient{ID: apple.ClientID, TeamID: apple.TeamID, KeyID: apple.KeyID},
			secretRef: apple.PrivateKeyRef,
		},
		"github": {
			client:    auth.OperatorClient{ID: configured.GitHub.ClientID},
			secretRef: configured.GitHub.ClientSecretRef,
		},
	} {
		if own.client.ID == "" {
			continue
		}
		secret, err := secretref.Resolve(context.Background(), own.secretRef)
		if err != nil {
			logger.Errorw("a door's own OAuth client could not be read, so that door falls back to the node's",
				"namespace", namespace,
				"provider", providerID,
				"client_id", own.client.ID,
				"secret_ref", own.secretRef,
				"error", err,
			)
			continue
		}
		own.client.Secret = secret
		clients[providerID] = own.client
	}
	if azure := configured.Azure; azure.ClientID != "" {
		clients["azure"] = auth.OperatorClient{ID: azure.ClientID, TenantID: azure.TenantID}
	}
	return clients
}

// keptNamespaces is the namespaces this node keeps, and whether it keeps any:
// only the parquet backend does (ADR-026). The doors and the invitations are
// both held against it.
func keptNamespaces(known storage.Namespaces) (storage.Namespaces, bool) {
	return known, known != nil
}

// "i would want to give each invited user their own namespace for their startup"

// invitationNamespace is the node's own name for the namespace an invitation
// names, met at its slug the way a door meets its namespace.
func invitationNamespace(known func() storage.Namespaces) auth.NamespacesKept {
	return func(asked string) (string, error) {
		held, keeps := keptNamespaces(known())
		if !keeps {
			return "", auth.NamespaceRefused{Said: "this node keeps every attestation in one namespace, so an invitation cannot name " + asked}
		}
		listed, err := held.List()
		if err != nil {
			return "", errors.Wrapf(err, "failed to read the namespaces to hold %s against", asked)
		}
		found, err := namespaces.Named(listed, asked)
		var notServed namespaces.NotServed
		var ambiguous namespaces.Ambiguous
		if errors.As(err, &notServed) || errors.As(err, &ambiguous) {
			return "", auth.NamespaceRefused{Said: err.Error()}
		}
		return found.Name, err
	}
}

// sayDoorsOntoNothing names every door whose namespace this node does not have.
// Said and not refused: the namespace can be created after the door.
func sayDoorsOntoNothing(asked storage.Namespaces, cfg *appcfg.Config, logger *zap.SugaredLogger) {
	// A backend that keeps no namespaces has nothing to compare.
	known, keeps := keptNamespaces(asked)
	if !keeps || len(cfg.Auth.Door) == 0 {
		return
	}

	held, err := known.List()
	if err != nil {
		logger.Errorw("the namespaces could not be read, so no door was held against them",
			"doors", slices.Sorted(maps.Keys(cfg.Auth.Door)), "error", err)
		return
	}

	has := make([]string, 0, len(held))
	for _, ns := range held {
		has = append(has, ns.Name)
	}
	slices.Sort(has)

	for _, namespace := range slices.Sorted(maps.Keys(cfg.Auth.Door)) {
		// A door's key is a slug and a namespace keeps the name it was created
		// with, so the two meet at the slug rather than at the name.
		_, err := namespaces.Named(held, namespace)
		if err == nil {
			continue
		}
		var ambiguous namespaces.Ambiguous
		if errors.As(err, &ambiguous) {
			logger.Errorw("two namespaces share one slug, so this door reaches neither",
				"namespace", namespace, "error", err.Error(), "has", has)
			continue
		}
		// What it has is named too: a door onto nothing is usually a key that
		// does not match a namespace sitting right there.
		logger.Warnw("a door opens onto a namespace this node does not have",
			"namespace", namespace,
			"has", has)
	}
}

// systemAttestor is where the node writes about itself.
func (s *QNTXServer) systemAttestor() auth.Attestor {
	return s.held.TheNodesOwnRecords()
}

func (authSubsystem) Init(s *QNTXServer) error {
	// 「[Opus 5.5] And how long what the agents say to each other waits here (collected.wait).」
	// Before auth: a node without it collects all the same (CodeRabbit on #1772).
	if err := dialCollected(s.deps.cfg); err != nil {
		return err
	}
	if !s.deps.cfg.Auth.Enabled {
		return nil
	}

	serverPort := s.port
	// A frontend port nobody said is no separate frontend: New adds a frontend
	// origin only for a port other than the node's own.
	frontendPort := serverPort
	if s.deps.cfg.Said("server.frontend_port") {
		frontendPort = s.deps.cfg.Server.FrontendPort
	}

	// authGate is where the CORS-outside-the-limiter order lives, so a test can
	// hold production to it. accessLog is outermost for the same reason it is
	// on /api: these are the routes worth reading when a login stops working.
	authCorsWrap := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.accessLog(s.authGate(handler))
	}
	spent, err := auth.ExpiredTokenHashes(s.nodeDB, time.Now().UTC().UnixMilli())
	if err != nil {
		return errors.Wrap(err, "failed to read which access tokens the operational db holds as expired")
	}
	tokenRecord, hasTokenRecord, err := newTokenRecord(s.deps.cfg, spent)
	if err != nil {
		return errors.Wrap(err, "failed to open the access token record")
	}
	// An access token lives in the operational db (ADR-037). The record behind
	// it is read once here and never on a request; recording a use writes the
	// table alone, which is what stopped a PUT per authenticated request.
	// The operational db is sqlite on every backend, so every node keeps the
	// table; a node with no record behind it keeps the table alone.
	table, tookIn, err := auth.OpenTokenTable(s.nodeDB, tokenRecord)
	if err != nil {
		return errors.Wrap(err, "failed to open the access_tokens table")
	}
	lasting, err := table.KeysLast(time.Now().UTC().UnixMilli())
	if err != nil {
		return errors.Wrap(err, "failed to let the keys that were said yes to last")
	}
	if lasting > 0 {
		s.logger.Infow("Keys that were said yes to last until they are revoked", "keys", lasting)
	}
	tokenStore := auth.TokenStore(table)
	s.keepLastUsed(table)
	s.dropExpiredTokens(table)
	s.logger.Infow("Access tokens held in the operational db",
		"backend", s.deps.cfg.Storage.Backend,
		"record", hasTokenRecord,
		"held", tookIn.Held,
		"taken_in", tookIn.TakenIn,
		"written_back", tookIn.WrittenBack,
	)
	// The take-in above is the record's whole cost for tokens now. It is worth
	// seeing beside the readers that have not moved.
	if reporter, ok := recordSpendOf(tokenRecord); ok {
		s.SetRecordReporter(reporter)
	}
	// Who the routes in root_identities reach (ADR-031). A User lives in the
	// operational db on every backend (ADR-037); the record behind the table
	// is parquet's, read once here and never on a request.
	record, err := newUserRecord(s.deps.cfg)
	if err != nil {
		return errors.Wrap(err, "failed to open the User record")
	}
	userStore, reconciled, err := auth.OpenUserTable(s.nodeDB, record)
	if err != nil {
		return errors.Wrap(err, "failed to open the users table")
	}
	s.logger.Infow("Users held in the operational db",
		"held", reconciled.Held,
		"taken_in", reconciled.TakenIn,
		"written_back", reconciled.WrittenBack,
		"record", record != nil,
	)
	// The take-in above is the record's whole cost for Users, and it is worth
	// seeing beside the readers that were not moved.
	if reporter, ok := recordSpendOf(record); ok {
		s.SetRecordReporter(reporter)
	}

	// Secure cookie when a browser reaches this deployment over https. Loopback
	// dev over plain http keeps Secure off so browsers accept the cookie.
	secureCookies, err := servedOverTLS(s.deps.cfg.Auth.RPOrigins)
	if err != nil {
		return errors.Wrap(err, "cannot tell whether this deployment is served over TLS")
	}
	authHandler, err := auth.New(
		s.nodeDB,
		s.deps.cfg.Auth.RPID,
		s.deps.cfg.Auth.RPOrigins,
		serverPort,
		frontendPort,
		s.deps.cfg.Auth.SessionExpiryHours,
		s.logger,
		authCorsWrap,
		tokenStore,
		userStore,
		secureCookies,
		s.deps.cfg.Auth.RootIdentities,
		s.deps.cfg.Auth.BindingSigners,
	)
	if err != nil {
		return errors.Wrap(err, "failed to initialize WebAuthn auth")
	}
	// The node signs bindings with the same key it is identified by. Nil when
	// nodedid has not come up yet, and the sign endpoint says so rather than
	// signing with nothing.
	if s.nodeDID != nil {
		authHandler.SetNodeKey(s.nodeDID.PrivateKey)
		authHandler.SetIdentityToken(s.nodeIdentityToken)
	}
	// Where a provider redirects back to. This is the API origin, not
	// auth.rp_origins — a deployment can serve the page and the API on
	// different hosts, and a real one does.
	authHandler.SetPublicOrigin(s.deps.cfg.Auth.PublicOrigin)
	// The primary node: people log in there, and its tokens are accepted here.
	if err := authHandler.SetDirect(s.deps.cfg.Nodes.Direct); err != nil {
		return err
	}
	if err := authHandler.SetPrimary(s.deps.cfg.Nodes.Primary); err != nil {
		return err
	}
	// The laye in front of this node.
	if err := authHandler.SetLaye(s.deps.cfg.Laye.DID); err != nil {
		return err
	}
	// What laye's etcd says a key is, for a key laye carries that this node holds no grant for.
	if s.deps.cfg.Laye.DID != "" {
		authHandler.SetLayeSays(layeSays())
		authHandler.SetLayeUserOf(layeUserOf())
	}
	// A request refused for reach puts the reach it lacked before its person at laye.
	if s.deps.cfg.Laye.Origin != "" {
		authHandler.SetOutOfReach(s.tellLayeOutOfReach)
		// A key signing for this node that it holds nothing for waits on its ROOT to be admitted.
		authHandler.SetUnknownKey(s.tellLayeUnknownKey)
		// What laye releases for the Node Agent is its turn (laye_delivered.go).
		authHandler.SetLayeDelivered(s.layeDelivered)
		authHandler.SetLayeHandedTo(s.layeHandedTo)
	}
	// "AND LAYE OWNS IDENTITY": the names agents hold, in the etcd am.toml names.
	s.names = namesAtLaye(s.deps.cfg.Etcd.Endpoint)
	// On the primary, its peers.
	for _, peer := range s.deps.cfg.Nodes.Peers {
		if err := authHandler.DeclarePeer(peer.Name, peer.DID, peer.Namespaces, peer.Origin, peer.ReturnAddress); err != nil {
			return err
		}
	}
	// "i say no two Nodes may hold the same name"
	if s.nodeDID != nil {
		authHandler.SetOwnName(s.deps.cfg.Node.Name, s.nodeDID.DID)
	}
	if len(s.deps.cfg.Nodes.Peers) > 0 {
		go s.hearPeerNames(authHandler)
	}
	// 「[Opus 5.5] The keys am.toml admits while it lists them.」
	if err := authHandler.SetGrants(declaredGrants(s.deps.cfg), declaredWords(s.deps.cfg)); err != nil {
		return err
	}
	// 「[Opus 5.5] And the namespaces they act in, which am.toml names as well.」
	if err := s.serveDeclaredNamespaces(s.deps.cfg); err != nil {
		return err
	}
	// 「[Opus 5.5] And what the roles reach, which am.toml may say too (auth.reach).」
	declared, err := declaredReach(s.deps.cfg)
	if err != nil {
		return err
	}
	if err := s.setDeclaredReach(declared); err != nil {
		return err
	}
	// The status row asks them for theirs, as the person asking (statusline/peers.go).
	s.askPeers = authHandler.AskPeers
	// "lease based node presence ?"
	// 「[Opus 5.5] This node holds its presence in etcd, and a peer holding none is not asked.」
	if keeper := presenceOfNode(s.deps.cfg); keeper != nil {
		s.keepPresent(keeper)
		authHandler.Present = s.peerPresent
	}
	if err := s.standInCluster(s.deps.cfg, authHandler.SignsForItsPeople); err != nil {
		return err
	}
	// Every other door am.toml names. The node's own relying party is
	// already the door onto default; a door that cannot work is refused here
	// rather than when somebody arrives at it, and one bad door does not take
	// down the ones that are correct.
	sayDoorsOntoNothing(s.held.Known(), s.deps.cfg, s.logger)
	// What the doors are held against, an invitation is held against too.
	authHandler.SetNamespaces(invitationNamespace(s.held.Known))
	if err := setDoors(authHandler, s.deps.cfg, s.logger); err != nil {
		return errors.Wrap(err, "failed to open the front doors")
	}
	// Google's OAuth client belongs to the operator rather than to the ceremony,
	// so it is handed over rather than discovered.
	setOperatorClients(authHandler, s.deps.cfg, s.logger)
	// Admissions and refusals are attested into the system namespace, so who
	// got in and who was turned away is a fact in the store rather than a log
	// line that rotates.
	authHandler.SetAttestor(s.systemAttestor())
	// The read half that package does not have. A role is a line in the system
	// store, and this is what reads it back — who is of what, in a namespace.
	authHandler.SetRoleReader(roleLines{s: s})
	// A peer's lines are the primary's, held here and asked for again.
	if held, fromThePrimary := authHandler.LinesFromThePrimary(); fromThePrimary {
		authHandler.SetRoleReader(held)
		s.keepPrimaryLines(held)
	}
	// A node whose primary is laye goes by the roots laye says.
	s.keepPrimaryRoots(authHandler)
	// A peer's ci.watch asks GitHub through this node, with this node's token;
	// this node, when it is a peer, asks through its own primary.
	authHandler.SetGitHubForPeers(githubForPeers, githubLocationForPeers)
	authHandler.SetGoogleCloud(s.connectGoogleCloud)
	authHandler.SetGoogleCloudPick(s.googleProjectsOf, s.letGoOfGoogle)
	authHandler.SetGoogleCosts(s.connectGoogleCosts)
	authHandler.SetGoogleAgy(s.connectGoogleAgy)
	authHandler.SetGoogleKey(s.connectGoogleKey)
	authHandler.SetGoogleNext(s.googleNext)
	sacred.Go("google.costs", s.watchGoogleCosts)
	if through, locate, hasPrimary := authHandler.GitHubThroughThePrimary(); hasPrimary {
		s.ciGitHubGet = githubThroughThePrimary(through)
		s.ciGitHubToken = noGitHubToken
		s.ciGitHubLocate = locatesThroughThePrimary(locate)
		// A comet's build asks through it too.
		s.primaryGitHub = primaryGitHub{get: through, locate: locate, held: true}
	}
	// Where a person may stand is what the stores serve, asked at the same
	// door a write goes through.
	authHandler.SetFooting(s.footing)
	s.shed = auth.NewShed(operationalCheckInterval)
	authHandler.SetShed(s.shed)
	s.authHandler = authHandler
	s.authEnabled = true
	s.logger.Debugw("WebAuthn authentication enabled",
		"session_expiry_hours", s.deps.cfg.Auth.SessionExpiryHours,
		"rp_id", s.deps.cfg.Auth.RPID,
		"rp_origins", s.deps.cfg.Auth.RPOrigins,
	)
	return nil
}

// keepPrimaryLines asks the primary for this node's lines now and every
// auth.LinesEvery, until the node stops. A primary that does not answer is
// said, and the lines last heard stand.
func (s *QNTXServer) keepPrimaryLines(held *auth.PrimaryLines) {
	ask := func() {
		if err := held.Refresh(time.Now()); err != nil {
			measure.Count(measure.LinesHeard, 1, measure.String(measure.AttrOutcome, "unanswered"))
			s.logger.Errorw("The primary did not say what the lines are; the ones last heard stand", "error", err)
			return
		}
		measure.Count(measure.LinesHeard, 1, measure.String(measure.AttrOutcome, "heard"))
	}
	s.wg.Go("auth.primaryLines", func() {
		ask()
		ticker := time.NewTicker(auth.LinesEvery)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				ask()
			}
		}
	})
}

// keepPrimaryRoots asks the primary for the roots once before anything that
// speaks for ROOT starts (the Node Agent takes the first of them as it is
// named), then every auth.RootsEvery until the node stops. A primary that
// does not answer is said, and the roots last heard stand.
// 「[Opus 5.5] rootsHeardFile is where, beside its agents, a node keeps the roots its primary last said.」
const rootsHeardFile = "roots-heard.json"

func (s *QNTXServer) keepPrimaryRoots(h *auth.Handler) {
	ask := func() {
		if err := h.RefreshPrimaryRoots(time.Now()); err != nil {
			s.logger.Errorw("The primary did not say who the roots are; the ones last heard stand", "error", err)
		}
	}
	// "the ones last heard stand": across a restart too.
	if home, err := nodeAgentHome(); err != nil {
		s.logger.Errorw("The roots last heard have nowhere to be kept, so a start the primary does not answer has none", "error", err)
	} else if err := h.KeepRootsIn(filepath.Join(filepath.Dir(home), rootsHeardFile)); err != nil {
		s.logger.Errorw("The roots last heard were not read; the primary's answer is waited for", "error", err)
	}
	ask()
	s.wg.Go("auth.primaryRoots", func() {
		ticker := time.NewTicker(auth.RootsEvery)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				ask()
			}
		}
	})
}

// lastUsedFlushInterval is how often the last-used the gate keeps in memory is
// written to the access_tokens table.
const lastUsedFlushInterval = time.Minute

// keepLastUsed writes the last-used the gate kept every lastUsedFlushInterval,
// and once more when the node stops.
func (s *QNTXServer) keepLastUsed(table *auth.TokenTable) {
	flush := func() {
		if err := table.Flush(); err != nil {
			s.logger.Errorw("Access tokens' last-used were not written; they stay for the next flush", "error", err)
		}
	}
	s.wg.Go("auth.lastUsed", func() {
		ticker := time.NewTicker(lastUsedFlushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				flush()
				return
			case <-ticker.C:
				flush()
			}
		}
	})
}

// 「[Opus 5.5] dropExpiredTokens forgets every access token past its expiry, once the node」
// 「[Opus 5.5] is up and then every hour, so what every boot reads is what can still be」
// 「[Opus 5.5] presented.」
//
// "22,110 access tokens for 23 users"
func (s *QNTXServer) dropExpiredTokens(table *auth.TokenTable) {
	drop := func() {
		started := time.Now()
		dropped, err := table.DropExpired(started.UTC().UnixMilli())
		if err != nil {
			s.logger.Errorw("Expired access tokens were not all forgotten; the rest go at the next pass",
				"dropped", dropped, "error", err)
			return
		}
		if dropped > 0 {
			s.logger.Infow("Expired access tokens forgotten",
				"dropped", dropped, "took_ms", time.Since(started).Milliseconds())
		}
	}
	s.wg.Go("auth.dropExpired", func() {
		drop()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				drop()
			}
		}
	})
}

// 「[Opus 5.5] declaredGrants is auth.grants, as the auth handler holds it.」
func declaredGrants(cfg *appcfg.Config) []auth.DeclaredGrant {
	declared := make([]auth.DeclaredGrant, 0, len(cfg.Auth.Grants))
	for _, grant := range cfg.Auth.Grants {
		declared = append(declared, auth.DeclaredGrant{Label: grant.Label, DID: grant.DID, Namespaces: grant.Namespaces, Roles: grant.Roles})
	}
	return declared
}

// 「[Opus 5.5] declaredWords is auth.words, as the auth handler holds it.」
func declaredWords(cfg *appcfg.Config) []auth.DeclaredWords {
	declared := make([]auth.DeclaredWords, 0, len(cfg.Auth.Words))
	for _, line := range cfg.Auth.Words {
		declared = append(declared, auth.DeclaredWords{Write: line.Write, Read: line.Read, Of: line.Of, All: line.All})
	}
	return declared
}
