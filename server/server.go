package server

import (
	"context"
	"database/sql"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/cluster"
	"github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/overnats"
	"github.com/teranos/QNTX/internal/sacred"

	"github.com/teranos/QNTX/ats/watcher"
	"github.com/teranos/QNTX/element/handlers"
	"github.com/teranos/QNTX/internal/nodedid"
	"github.com/teranos/QNTX/plugin"
	grpcplugin "github.com/teranos/QNTX/plugin/grpc"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/pulse/async"
	"github.com/teranos/QNTX/pulse/schedule"
	"github.com/teranos/QNTX/server/auth"
	serverembeddings "github.com/teranos/QNTX/server/embeddings"
	"github.com/teranos/QNTX/server/namespaces"
	"github.com/teranos/QNTX/server/reach"
	"github.com/teranos/QNTX/server/statusline"
	"github.com/teranos/QNTX/server/usage"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// QNTXServer provides live-updating graph visualization for Ax queries
type QNTXServer struct {
	// nodeDB is what the node knows about itself: its identity, the passkeys at
	// its doors, and the health of the file underneath. What a namespace keeps
	// is the namespace's, and is reached through it.
	nodeDB *sql.DB
	// 「[Opus 5.6] errorsTakenIn is what nodes passed on since the last write of errors: written, and not yet」
	// 「[Opus 5.6] offered to Sentry. errorsWrite guards it (errors_passed_on.go).」
	errorsTakenIn map[string]*errorSeen
	// 「[Fable 5.2, Opus 5.5] storeOwn is the connection the watch asks the operational store on, and」
	// 「[Fable 5.2, Opus 5.5] health with it; nil until the watch runs.」
	storeOwn              atomic.Pointer[storeConnection]
	issuesSeeded          atomic.Bool         // today's issues_seen was read into the ledger, so a write may replace its rows
	issuesWrite           sync.Mutex          // one take-and-write of the issue ledger at a time, the last one included
	errorsSeen            *errorLedger        // every Error the node answered with since the last write to errors_kept
	errorsWrite           sync.Mutex          // one take-and-write of errorsSeen at a time, the last one included
	errorsPassing         sync.Mutex          // 「[Opus 5.6] one pass of errors to the node that keeps them at a time, the last one included; holds errorsWait」
	errorsWait            bool                // 「[Opus 5.6] the node that keeps errors did not take the last ones」
	spansWrite            sync.Mutex          // one take-and-write of the spans the node ended at a time, the last one included
	spansFile             *SpansFile          // where the spans the node ended stand; nil where they stand in the operational store
	activitiesHeld        activitiesHeld      // the Live Activities as last read, until the node writes of one again
	approvalsHeld         approvalsHeld       // the open approvals as last read, until the node writes an approval line again
	nodeAgentApart        bool                // The Node Agent's turns run apart from this process; set as the agent subsystem boots
	rooms                 roomsSwitch         // Whether the node offers rooms (ADR-057), as the ROOMS line says
	startedAt             time.Time           // When this process began answering; zero until New runs
	dbPath                string              // Database file path (for display in banner)
	logPath               string              // File log path (for banner)
	deps                  *serverDependencies // Initialization dependencies (available during subsystem init)
	store                 string              // Configured storage backend, "sqlite" or "parquet" (ADR-023)
	held                  *namespaces.Held    // The node's universes, and the only way to reach one
	carrier               fileCarrier         // Files kept here that a peer is to hold, and the one worker bringing them
	looking               lookingAt           // The picture the reader is looking at now, and since when
	bindAddress           string              // Network interface (e.g., "127.0.0.1" or "0.0.0.0")
	port                  int                 // The port am.toml says the node listens on
	authHandler           *auth.Handler       // nil when auth.enabled = false
	authEnabled           bool                // resolved at init, never changes
	nodeDID               *nodedid.Handler    // node's decentralized identity
	cluster               *cluster.Cluster    // 「[Fable 5.2] The cluster's key as this node holds it; nil on a node that shares no etcd (cluster_key.go)」
	harnessBinaries       harnessesHeld       // Each harness the Node Agent runs in, as this node holds its binary, by the harness's name (ADR-048)
	nodeAgent             *rootAgent          // The Node Agent this node runs; nil when am.toml names none (ADR-048)
	taskEnds              sync.Mutex          // A Task of the Node Agent ends once: by its turn, a restart or a cancel, whichever is first
	taskStreams           sync.Map            // Each Task whose turn this process runs, by id, to the stream the turn prints to
	a2aGRPC               http.HandlerFunc    // The node's A2A binding over gRPC (a2a_grpc.go)
	a2aOwn                http.HandlerFunc    // The node's own A2A binding, asked in process for an agent this node serves (a2a_named.go)
	taskCancels           sync.Map            // Each Task canceled in this process, by id, to who canceled it
	stores                openStores          // 「[Opus 5.6] the DuckDBs of subsystems, open until the node stops (held_stores.go)」
	herdrCore             *harnessHeld        // herdr-core (hc) at the release Parity pins, held beside the harnesses
	agentsCore            bool                // every agent but the Node Agent lives and runs in the agents' herdr-core (herdr phase 3)
	loginMoves            sync.Mutex          // 「[Opus 5.6] held while a namespace's sign-in is looked for and moved (loginHome)」
	coreFeeds             coreFeeds           // each herdr-core the node follows on a feed of its events (herdr phase 4)
	laye                  layeHeld            // what laye last showed for each person, and until when laye is not asked after too many requests
	noNodeAgent           error               // Why the Node Agent am.toml names did not start, for whoever speaks to it
	namespaceAgents       agentsHeld          // Each namespace agent this node has held, by its purpose (ADR-048)
	elementAgents         agentsHeld          // Each element's agent this node has held, by its purpose (ADR-054)
	providersAt           map[string]string   // Where each provider a key is asked of answers; nil is providersAt (provider_keys.go)
	consuming             consumedFlows       // 「[Opus 5.5] Each yes at an MCP server the node consumes, waiting on its callback (mcp_consumed.go)」
	agentsDir             string              // Where agents are kept; empty is ~/.qntx/agents
	ownURL                string              // Where this node answers on its own machine; empty until it listens
	doors                 agentDoors          // The door each agent the node runs reaches it at (agent_door.go)
	anthropicBaseURL      string              // Where Anthropic's API is; empty is api.anthropic.com
	anthropicInUse        inUse               // What ROOT's agents last ran on at Anthropic
	identityTokensRenewed identityTokens      // Each ROOT agent home whose identity token is renewed
	collected             *collection         // What agents said to an agent, collected until it is delivered together (collected.go)
	collectedOnce         sync.Once
	collectedKeys         collectedKeeper // 「[Opus 5.5] Where what is collected is kept a key for each agent, for a reader to watch (collected_keys_etcd.go); nil is the node's own, or none」
	backlogKept           backlogKeeper   // 「[Fable 5.2] Where work waits in etcd for a machine (github_backlog.go): the node's etcd once asked for, a stand-in in a test; nil where it names none」
	backlogOnce           sync.Once
	shows                 shower                        // How this node reaches a phone (phones.go); Apple's once asked for, a stand-in in a test
	underGround           groundHomes                   // The homes of the agents that run under ground, built once the node knows its own URL (ADR-050)
	daemon                *async.WorkerPool             // Background job processor (daemon)
	scheduleStore         *schedule.Store               // Schedule persistence (shared with ticker)
	tickerCfg             schedule.TickerConfig         // Ticker configuration (resolved at init)
	ticker                *schedule.Ticker              // Pulse ticker for scheduled jobs
	configWatcher         *config.ConfigWatcher         // Config watcher for auto-reload on config changes
	handlerFailures       *statusline.HandlerFailureLog // Recent failed handler executions, for the status row
	news                  *statusline.NewsLog           // What built-ins left on the status row, per caller
	askPeers              statusline.PeerRows           // How the peers' rows are asked for the status row; statusline.NoPeers until auth declares them
	cards                 cardsHeard                    // What each peer said on its signed card when last heard (peer_names.go)
	present               presentDIDs                   // Which nodes held their presence in etcd at the last read (nodes_present.go)
	builtin               *builtinExecutor              // What a builtin_execute action reaches; nil until the daemon is wired
	standing              *standingObserver             // The standing table, run for whichever namespace a row lands in
	clients               map[*Client]bool
	broadcastReq          chan *broadcastRequest // Requests to broadcast worker (thread-safe sends)
	register              chan *Client
	unregister            chan *Client
	mu                    sync.RWMutex
	lastStatus            *cachedDaemonStatus // Cache last daemon status for change detection
	verbosity             atomic.Int32        // Thread-safe verbosity level (fixes Issue #64)
	logger                *zap.SugaredLogger
	consoleBuffer         *ConsoleBuffer              // Browser console log buffer for debugging (dev mode only)
	pluginRegistry        *plugin.Registry            // Domain plugin registry
	pluginManager         pluginManaging              // Plugin process manager, or why the node has none
	services              plugin.ServiceRegistry      // Service registry for plugins
	servicesManager       *grpcplugin.ServicesManager // gRPC services for plugin callbacks (Issue #138)
	vectorIndex           *routedIndex                // where the embedding store keeps and finds its vectors
	// What the mail service was wired with (ADR-041), read back by the mail
	// signum so ROOT sees what sends and not what am.toml says since.
	mailConfig config.MailConfig
	// auth.rp_id, the node's name: what a mail about this node names as the node.
	nodeName string
	// Sentry as am.toml names it, read back for the weekly report (ADR-042).
	// The token is resolved when a report is written, so one created after the
	// node started is read by the next report.
	sentryConfig      config.SentryConfig
	sentryEnvironment string
	// 「[Opus 5.5] What Sentry took of each project today, as last asked (errors_sentry_day.go), and what asks it;」
	// 「[Opus 5.5] nil asks the Sentry MCP server the node consumes.」
	sentryTookMu   sync.Mutex
	sentryTookRead map[string]tookRead
	// 「[Fable 5.2] And of each project by the hour (phones_sentry_hours.go).」
	sentryHoursRead  map[sentryAsked]hoursRead
	sentryPeriodRead map[sentryAsked]periodRead
	sentryCall       sentryTool
	// 「[Opus 5.5] What stands of Sentry, as the island is told it (phones_sentry.go); nil is sentryStandingNow.」
	sentryStands func(context.Context, time.Time) (sentryStanding, bool)
	// 「[Opus 5.6] What is billed and used (server/usage), made on first use (usage.go).」
	usageOnce sync.Once
	usage     *usage.Usage
	// What sends the node's own mail: the mail service, or, until the plugin
	// services make it, what refuses each mail saying so.
	nodeMailer nodeMailer
	// googleOutcome stands in for mailing ROOT how connecting to Google Cloud ended.
	googleOutcome func(services.NodeMail)
	// 「[Opus 5.5] googleHalted is, for each spend item, whether ROOT was last told it is halted.」
	googleHalted map[string]bool
	googleHaltMu sync.Mutex
	// 「[Opus 5.6] googleAccountCalled is what the billing account is called at Google, as last read.」
	googleAccountCalled string
	// googleBudgetsSet is the budgets as they are set at Google, as last read.
	googleBudgetsSet []googleBudgetSet
	// 「[Opus 5.6] googleAccountProjects is every project billed to the account, and googleAccountWhy why they, or what a」
	// 「[Opus 5.6] dollar is billed at, were not read.」
	googleAccountProjects []string
	googleAccountWhy      string
	// The node's GitHub (ADR-043), made on first use.
	githubOnce sync.Once
	github     *gitHub
	// What QNTX last built of each plugin it builds itself, one build at a time.
	builds   pluginBuilds
	building sync.Mutex
	// Each plugin's newest deploy, from the push to the plugin running it.
	deploys deployTracker
	// The builds the node downloaded as workflow runs' artifacts.
	artifacts artifactTakes
	// The calls plugins are answering: the token handed for each, and the store
	// of the caller it was handed for (plugin_sigils.go).
	callStores sync.Map
	// The plugins standing in a namespace of their own: the token handed each
	// at Initialize and that namespace's store, by token and by plugin
	// (plugin_stores.go).
	pluginStores sync.Map
	pluginTokens sync.Map

	// Plugin HTTP routing (lazy initialization for async plugin loading)
	pluginMuxes   sync.Map // map[string]*http.ServeMux - plugin name -> dedicated mux
	pluginMuxInit sync.Map // map[string]*sync.Once - ensures thread-safe one-time initialization per plugin
	pluginRoutes  sync.Map // map[string]bool - plugin names with registered top-level HTTP/WS patterns

	// HTTP server with timeouts
	httpServer *http.Server

	// What this node can answer, by path. What it serves is server/reach's,
	// built from the lines in its table.
	answering map[string]reach.Answering
	served    *reach.Served
	overNATS  *overnats.Link // 「[Opus 5.6] The node's place on NATS. Nil when am.toml names none.」
	// 「[Opus 5.6] handsOver is overNATS for what runs beside the start: a mail can leave before it is there.」
	handsOver atomic.Pointer[overnats.Link]
	// 「[Opus 5.5] declaredReach is auth.reach: the REACH lines am.toml says, served」
	// 「[Opus 5.5] beside the store's (declared_reach.go). Held under opening.」
	declaredReach []reach.Line
	// sigilPaths is the paths answering holds because a sigil is bound there,
	// so the ones no sigil is bound to any more can be taken out.
	sigilPaths map[string]bool
	// opening is held while answering changes and what is served is rebuilt
	// from it. Plugins arrive on their own goroutines.
	opening sync.Mutex
	// naming is held from reading who holds a name to writing down who now
	// does (i name), so two agents asking for one name at once do not both get it.
	naming sync.Mutex
	// "AND LAYE OWNS IDENTITY"
	// names is laye's etcd, where names are kept when am.toml names one; nil
	// keeps them as the node's own lines. seeding brings those lines into it
	// once a start.
	names   nameKeeper
	seeding sync.Once
	// 「[Opus 5.5] anthropicLining is held from reading the node's ANTHROPIC line to writing it anew」
	// 「[Opus 5.5] (changeAnthropicLine), so an order, a cap and the ids asked at once each stand.」
	anthropicLining sync.Mutex

	// The MCP endpoint (ADR-038). The HTTP handler is built once; the server
	// behind it is built per request, so a tool acts as the caller in front of
	// it and not as whoever came before.
	mcpOnce sync.Once
	mcpHTTP http.Handler
	// Paths this build answers that no line grants reach to. ROOT's alone.
	unnamed []string

	// Lifecycle management (defensive programming)
	ctx            context.Context    // Cancellation context for graceful shutdown
	cancel         context.CancelFunc // Cancels all goroutines
	wg             sacred.Group       // Tracks active goroutines by name for clean shutdown
	broadcastDrops atomic.Int64       // Tracks dropped broadcasts for monitoring
	state          atomic.Int32       // Opening/Closing Phase 4: Server state (Running/Draining/Stopped)

	// Per-IP rate limiting groups
	rlAuth   *rateLimitGroup
	rlWS     *rateLimitGroup
	rlWrite  *rateLimitGroup
	rlRead   *rateLimitGroup
	rlPublic *rateLimitGroup
	rlStaand *rateLimitGroup // keyed per stand (market/slug), not per IP
	rlOpened *rateLimitGroup // keyed per caller and path, on plugin paths a line opened to strangers

	// forwards hands GitHub deliveries to other nodes; forwarder makes it.
	forwards     *forwarder
	forwardsOnce sync.Once

	// staandDrops counts arrivals each stand's rate limit refused, keyed
	// market/slug, so the market view shows recorded against rate-limited.
	staandDrops sync.Map

	// staandEvents remembers, per stand, which events have been seen, so the
	// Sentry event dimension is bounded: past a cap, new events fold to "other".
	staandEvents sync.Map

	// Python capability provider (gRPC client from whichever plugin declared python_provider=true)
	// TODO: capability-based routing — the frontend should discover providers dynamically
	// instead of hardcoding plugin names. This field is the bridge until then.
	pythonClient protocol.PythonServiceClient

	// Watcher engine for reactive attestation triggers
	watcherEngine   *watcher.Engine
	reloadCoalescer *watcherReloadCoalescer
	// The watcher engine of each namespace that has started, by name. The
	// default's is watcherEngine; every other namespace's is made as it starts.
	engines   map[string]*watcher.Engine
	enginesMu sync.Mutex
	// "a namespace remembers by meaning, in Qdrant."
	// 「[Fable 5.2] The memory of each namespace that has started, by name.」
	memories   map[string]*memory
	memoriesMu sync.Mutex
	// 「[Opus 5.5] The standing observer each namespace registered as it started, so the one」
	// 「[Opus 5.5] that stops is the one that is taken off.」
	standingIn   map[string]*standingObserver
	standingInMu sync.Mutex

	// Canvas state handlers
	canvasHandler *handlers.CanvasHandler

	// Plugin info handlers (list, routes, elements)
	pluginHandler *PluginHandler

	// What the status line, the phone and the log all draw
	statusLineHandler *statusline.StatusLineHandler

	// Watcher CRUD handlers
	watcherHandler *WatcherHandler

	// Embedding handlers (semantic search, clustering, projection)
	embeddingsHandler *serverembeddings.Handler

	conversationAssembler *ConversationAssembler

	// Embedding service for semantic search (provided by embedding_provider plugin)
	embeddingService            serverembeddings.Service
	embeddingStore              *storage.EmbeddingStore
	embeddingClusterInvalidator func() // called after re-cluster to invalidate centroid cache
	// How ci.watch asks GitHub and with what: this node's own token, or its primary's way (sub_auth.go).
	ciGitHubGet   func(ctx context.Context, token, url string) ([]byte, error)
	ciGitHubToken func(ctx context.Context) (string, error)
	// Where GitHub points an artifact's archive, asked the same way.
	ciGitHubLocate func(ctx context.Context, token, url string) (string, error)
	// 「[Opus 5.6] The runs GitHub's webhook tells this node of, for ci.watch (ci_heard.go).」
	runsHeard runsHeard
	// How a comet's build asks GitHub on a peer: through its primary (sub_auth.go, comet.go).
	primaryGitHub      primaryGitHub
	watcherDB          *sql.DB            // Separate DB connection for watcher engine (avoids RustStore contention)
	pulseReadDB        *sql.DB            // Dedicated read connection for pulse API (no _txlock=immediate, no write lock contention)
	walCheckpointer    WALCheckpointer    // Rust-side WAL checkpoint (closes read conns, checkpoints, reopens)
	writeLockInspector WriteLockInspector // Rust-side write lock holder tracking
	integrityChecker   IntegrityChecker   // The sqlite store the running node checks; nil on a backend that has none
	shed               *auth.Shed         // the tokens the gate turns away while the operational store is slow
	recordReporters    []RecordReporter   // What reading the record off-node has cost, per reader
	saidSpend          map[Spend]int64    // What of that was already said as a metric, so the next say is a delta
	landingReporter    LandingReporter    // The database per namespace a read is answered from (ADR-037)
	onReady            func()             // Called once when server is fully ready (routes, DB, listeners)

	// 「[Opus 5.5] The last count of what the node holds, counted when asked (attestations_counted.go).」
	counted counted
	// 「[Opus 5.5] Whether the last attestation the node was asked to write failed to be」
	// 「[Opus 5.5] stored: health says degraded from what writing found, not from a sweep.」
	attestationWriteFailed atomic.Bool

	// Probed on a ticker rather than per request, and stamped with when.
	pluginHealthCache atomic.Pointer[cachedPluginHealth]

	// When each polled path last got a line. A poll nobody can see is a poll
	// nobody can tell has stopped, so they are thinned rather than silenced.
	heartbeats heartbeats
	answers    answers // 4xx and 5xx counted as they are written
}

// SetWALCheckpointer sets the Rust-side WAL checkpointer (closes read conns, checkpoints, reopens).
func (s *QNTXServer) SetWALCheckpointer(c WALCheckpointer) {
	s.walCheckpointer = c
}

// SetWriteLockInspector sets the write lock inspector for diagnostics.
func (s *QNTXServer) SetWriteLockInspector(w WriteLockInspector) {
	s.writeLockInspector = w
}

// SetRecordReporter adds something that can say the cost of reading the
// record. A backend holding its record on the node adds none.
//
// More than one, because the stores that reach the location are opened in
// more than one place: the attestation stores and the namespaces come from the
// backend, and the access tokens are opened where the auth routes are. A panel
// fed by one of them shows the reader that was already moved onto the node and
// not the ones that were not (ADR-037).
func (s *QNTXServer) SetRecordReporter(r RecordReporter) {
	s.recordReporters = append(s.recordReporters, r)
}

// SetLandingReporter sets what can name the database behind each namespace.
// A backend keeping one file for all of them does not set one.
func (s *QNTXServer) SetLandingReporter(r LandingReporter) {
	s.landingReporter = r
}

// handleClientRegister handles a new client connection
func (s *QNTXServer) handleClientRegister(client *Client) {
	if client.registered != nil {
		defer close(client.registered)
	}
	s.mu.Lock()

	// Defensive: Check client limit
	if len(s.clients) >= MaxClients {
		s.mu.Unlock()
		s.logger.Warnw("Max clients reached, rejecting connection",
			"client_id", client.id,
			"max_clients", MaxClients,
		)
		client.close()
		return
	}

	s.clients[client] = true
	s.mu.Unlock()
}

// handleClientUnregister handles a client disconnection
func (s *QNTXServer) handleClientUnregister(client *Client) {
	s.mu.Lock()
	if _, ok := s.clients[client]; ok {
		delete(s.clients, client)
		s.mu.Unlock()

		// Signal broadcast worker to close channels (thread-safe)
		req := &broadcastRequest{
			reqType: "close",
			client:  client,
		}
		select {
		case s.broadcastReq <- req:
			// Request queued
		case <-s.ctx.Done():
			// Server shutting down, close directly
			client.close()
		}
	} else {
		s.mu.Unlock()
	}
}

// removeSlowClient safely removes a client that can't keep up with broadcasts.
// IMPORTANT: Only called from broadcast worker, so safe to close channels directly.
func (s *QNTXServer) removeSlowClient(client *Client) {
	s.mu.Lock()
	if _, ok := s.clients[client]; ok {
		delete(s.clients, client)
		s.mu.Unlock()
	} else {
		s.mu.Unlock()
		return // Already removed
	}

	// Close channels directly (we're in broadcast worker context, single-writer invariant maintained)
	client.close()

	s.logger.Warnw("Client send channel full, removing client",
		"client_id", client.id,
		"total_drops", s.broadcastDrops.Load(),
	)
}

// Run starts the server hub event loop
func (s *QNTXServer) Run() {
	// Start dedicated broadcast worker (MUST start before processing any messages)
	// This worker owns all client channel sends to prevent race conditions
	s.wg.Go("broadcast.worker", s.runBroadcastWorker)

	for {
		select {
		case <-s.ctx.Done():
			s.logger.Debugw("Server hub stopping due to context cancellation")
			return
		case client := <-s.register:
			s.handleClientRegister(client)
		case client := <-s.unregister:
			s.handleClientUnregister(client)
		}
	}
}

// Global server instance for async plugin initialization
var (
	defaultServer   *QNTXServer
	defaultServerMu sync.RWMutex
)

// SetDefaultServer sets the global server instance
func SetDefaultServer(s *QNTXServer) {
	defaultServerMu.Lock()
	defer defaultServerMu.Unlock()
	defaultServer = s
}

// GetDefaultServer returns the global server instance
func GetDefaultServer() *QNTXServer {
	defaultServerMu.RLock()
	defer defaultServerMu.RUnlock()
	return defaultServer
}

// GetServices returns the service registry for plugins
func (s *QNTXServer) GetServices() plugin.ServiceRegistry {
	return s.services
}

// GetDaemon returns the Pulse worker pool for dynamic handler registration
func (s *QNTXServer) GetDaemon() *async.WorkerPool {
	return s.daemon
}

// GetDB is where a plugin's schedules and jobs are kept: the rows of the
// namespace this node serves.
func (s *QNTXServer) GetDB() *sql.DB {
	return s.held.ServedUniverse().Operational()
}

// GetServicesManager returns the gRPC services manager for plugin service access
func (s *QNTXServer) GetServicesManager() *grpcplugin.ServicesManager {
	return s.servicesManager
}

// SetOnReady sets a callback invoked once the server is fully ready
// (migrations complete, routes set up, HTTP listening). Plugins should
// initialize after this fires, not before.
func (s *QNTXServer) SetOnReady(fn func()) {
	s.onReady = fn
}

// ReloadWatchers reloads the watcher engine's in-memory map from the database.
func (s *QNTXServer) ReloadWatchers() error {
	for name, engine := range s.allEngines() {
		if err := engine.ReloadWatchers(); err != nil {
			return errors.Wrapf(err, "failed to reload the watchers of %s", name)
		}
	}
	return nil
}

// AddPythonProvider registers "py" element type and wires the gRPC PythonService executor.
func (s *QNTXServer) AddPythonProvider(client protocol.PythonServiceClient) {
	s.pythonClient = client
	for _, engine := range s.allEngines() {
		engine.AddElementType("py")
		engine.SetPythonExecutor(&grpcPythonExecutor{client: client})
	}
}

// RegisterPluginRoutes answers a plugin's paths, /api/<name> and below it and
// /ws/<name>, loaded yet or not. Who reaches them is what the table says.
func (s *QNTXServer) RegisterPluginRoutes(name string) {
	if _, loaded := s.pluginRoutes.LoadOrStore(name, true); loaded {
		return
	}
	s.opening.Lock()
	s.answer("/api/"+name, s.handlePluginRequest)
	s.answer("/api/"+name+"/{path...}", s.handlePluginRequest)
	s.answerSocket("/ws/"+name, s.handlePluginWebSocket)

	unnamed, err := s.reopenHeld()
	s.opening.Unlock()
	if err != nil {
		s.logger.Errorw("Plugin is not served; what the node serves is unchanged",
			"plugin", name, "error", err)
		return
	}
	s.logger.Infow("Plugin served", "plugin", name, "unnamed", unnamed)
}

// InvalidatePluginMux clears cached HTTP mux state for a plugin so the next
// request re-initializes it. Called after plugin auto-restart to avoid stale
// sync.Once that was poisoned by a previous failed init.
func (s *QNTXServer) InvalidatePluginMux(name string) {
	s.pluginMuxes.Delete(name)
	s.pluginMuxInit.Delete(name)
}

// RegisterPluginMux proactively registers HTTP proxy handlers for a plugin.
// Called after plugin restart so HTTP routes work immediately without waiting
// for a slow lazy-init gRPC Initialize call.
// Also registers top-level HTTP/WS route patterns for hot-swapped plugins
// that weren't present at startup.
func (s *QNTXServer) RegisterPluginMux(name string) {
	p, ok := s.pluginRegistry.Get(name)
	if !ok {
		return
	}
	mux := http.NewServeMux()
	if err := p.RegisterHTTP(mux); err != nil {
		s.logger.Errorw("Failed to pre-register HTTP handlers for plugin", "plugin", name, "error", err)
		return
	}
	s.pluginMuxes.Store(name, mux)
	s.RegisterPluginRoutes(name)

	if ep, ok := p.(*grpcplugin.ExternalDomainProxy); ok {
		s.logger.Debugw("Registered HTTP proxy handlers", "plugin", name, "addr", ep.Addr())
	} else {
		s.logger.Debugw("Registered HTTP proxy handlers", "plugin", name)
	}

	// A restarted plugin is a new Initialize, and may hand different signa.
	s.ServePluginSigils()
}

// getAttestationByID retrieves a single attestation through the attestation store (Rust FFI).
// Falls back to Go's *sql.DB if the store doesn't support direct get.
func (s *QNTXServer) getAttestationByID(id string) (*types.As, error) {
	type singleGetter interface {
		GetAttestation(id string) (*types.As, error)
	}
	if sg, ok := s.held.Served().(singleGetter); ok {
		as, err := sg.GetAttestation(id)
		if err != nil {
			return nil, err
		}
		// The store's nil answer and the SQL path's miss are one contract:
		// errors.Is(err, storage.ErrNotFound), never a nil to forget to check.
		if as == nil {
			return nil, errors.Wrapf(storage.ErrNotFound, "attestation %s", id)
		}
		return as, nil
	}
	// Fallback for non-Rust stores (tests)
	return storage.GetAttestationByID(s.held.ServedUniverse().Operational(), id)
}

// getAttestationsByIDs resolves many ids in one round trip where the store can,
// and one at a time where it cannot. Ids it does not hold are absent from the
// map rather than an error — a caller asking for many tolerates a miss.
func (s *QNTXServer) getAttestationsByIDs(ids []string) (map[string]*types.As, error) {
	out := make(map[string]*types.As, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	type batchGetter interface {
		GetAttestationsByIDs(ids []string) ([]*types.As, error)
	}
	if bg, ok := s.held.Served().(batchGetter); ok {
		found, err := bg.GetAttestationsByIDs(ids)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to resolve %d attestations", len(ids))
		}
		for _, as := range found {
			out[as.ID] = as
		}
		return out, nil
	}
	// A read that failed is not a miss. Swallowing it here is what let the
	// batch path sit unreachable in production without a line in the log.
	for _, id := range ids {
		as, err := s.getAttestationByID(id)
		if errors.Is(err, storage.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, errors.Wrapf(err, "failed to read attestation %s of %d", id, len(ids))
		}
		out[id] = as
	}
	return out, nil
}

// queryAttestationsRaw executes a raw SQL query through the attestation store (Rust FFI).
// Falls back to Go's *sql.DB if the store doesn't support raw queries.
func (s *QNTXServer) queryAttestationsRaw(sql string, params []any) ([]*types.As, error) {
	type rawQuerier interface {
		QueryAttestationsRaw(sql string, params []any) ([]*types.As, error)
	}
	if rq, ok := s.held.Served().(rawQuerier); ok {
		return rq.QueryAttestationsRaw(sql, params)
	}
	// Fallback for non-Rust stores (tests)
	return storage.GetAttestationsRaw(s.held.ServedUniverse().Operational(), sql, params)
}
