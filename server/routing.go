package server

import (
	"bytes"
	"fmt"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/sqlclose"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/ats/so/actions/prompt"
	"github.com/teranos/QNTX/plugin/grpc"
	"github.com/teranos/QNTX/server/reach"
	"github.com/teranos/QNTX/server/usage"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// setupHTTPRoutes says what this node can answer and where.

// None of it is served yet. server/reach reads its table and serves what the
// lines grant; a path named here that no line grants is ROOT's and nobody else's.
func (s *QNTXServer) setupHTTPRoutes() {
	s.answering = map[string]reach.Answering{}

	// The ceremony admits strangers, which is what logging in is. That is a
	// line in the table saying ANYONE, the same as everything else.

	// Asked of a nil handler on a node with auth.enabled = false, which answers
	// the same paths saying it has no login.
	for path, handler := range s.authHandler.Routes() {
		s.answer(path, handler)
	}

	s.answer("/.well-known/did.json", s.nodeDID.HandleDIDDocument)

	// The node as an OIDC issuer, where Anthropic reads the key its identity tokens are signed with.
	s.answer(oidcDiscoveryPath, s.HandleOIDCDiscovery)
	s.answer(oidcKeysPath, s.HandleOIDCKeys)

	// The A2A agent card, where an agent that has never seen the node looks.
	s.answer(agentCardPath, s.HandleAgentCard)

	// 「[Opus 5.5] A2A, each version a2aSpoken holds at its base and over gRPC at its」
	// 「[Opus 5.5] service's path (§10), on the same port: gRPC is HTTP/2 at that path. The」
	// 「[Opus 5.5] card names JSON-RPC at a base itself, so it is answered there and not」
	// 「[Opus 5.5] redirected to base/, which a client that does not follow it never reads.」
	a2aServed := s.a2aHTTP()
	s.a2aOwn = a2aServed
	for _, v := range a2aSpoken {
		s.answer(v.base, a2aServed)
		s.answer(v.base+"/", a2aServed)
		s.answer(v.grpcService, s.a2aGRPC)
	}
	// A2AService's streaming operations, spoken to a peer's agent or a card's (SSE).
	s.answerA2AStreams()

	// The GitHub App's one webhook, for every event it is subscribed to.
	s.answer(githubWebhookPrefix, s.HandleGitHubWebhook)

	// 「[Opus 5.5] ix/otel: OpenTelemetry taken in as OTLP/HTTP, each span kept as an attestation where its sender's token acts.」
	s.answer(ixOtelPrefix, s.HandleIxOtel)
	// 「[Opus 5.5] ix/sentry: the node as a DSN, each event counted in errors_kept as an Error of its sender.」
	s.answer(ixSentryPrefix, s.HandleIxSentry)

	// What git's credential helper asks when an agent pushes (ADR-048).
	s.answer(githubCredentialPath, s.HandleGitHubCredential)

	// The human's answer to an approval (ADR-052): a route, no sigil and no
	// tool; the reach table names it of ROOT.
	s.answer(approvalsAnswerPath, s.HandleApprovalAnswer)
	s.answer(sessionsAnswerPath, s.HandleSessionAnswer)

	// The phone that is told what waits (phones.go): the app hands the node its
	// token in ROOT's own session. A route and no sigil, as an approval's answer is.
	s.answer(phonesPath, s.HandlePhone)
	// 「[Opus 5.5] A press on the island, as A2UI's action, carried to what it names (phones_island.go).」
	s.answer(phonesActionPath, s.HandlePhoneAction)
	// 「[Opus 5.5] +10 of a project's full day with Sentry, as the island presses it (errors_sentry_day.go).」
	s.answer(sentryRaisePath, s.HandleSentryRaise)
	s.answer(sentryDayPath, s.HandleSentryDay)
	s.answer(sentryProjectPath, s.HandleSentryProject)
	// 「[Fable 5.2] The Usage element: what is billed and used, +$0.50, Pause, and the ceiling a week (server/usage).」
	s.answer(usage.Path, s.theUsage().Handle)
	s.answer(usage.SentryPath, s.theUsage().HandleSentry)
	s.answer(usage.RepoPath, s.theUsage().HandleRepo)
	s.answer(usage.LimitPath, s.theUsage().HandleLimit)
	s.answer(usage.NetPath, s.theUsage().HandleNet)
	s.answer(usage.RatePath, s.theUsage().HandleRate)
	s.answer(usage.WidgetPath, s.theUsage().HandleWidget)

	// A staand answers the public pixel on /s/{namespace}/{slug} (ADR-035). The
	// handler reads the market and the slug off the path.
	s.answer(staandPathPrefix, s.HandleStaand)

	// The code an element is, published as an attestation. Its own root because an
	// import is judged by origin, and the edge puts this one on the node.
	s.answer(elementPathPrefix, s.HandleElementModule)

	// Every role the lines name, whole (ADR-034).

	// What a signum holds is answered from its sigils (ADR-039): a path per
	// endpoint a sigil is bound to, the method picking the sigil. Staands
	// (ADR-035, ADR-036) is the first.
	s.answerSigils()

	// Register plugin routes with dynamic handler that waits for plugins to load
	// This allows routes to be registered immediately while plugins load asynchronously
	// A plugin registers its own routes over gRPC and the host never sees
	// them, so no row here can describe one. Every plugin route is ROOT's.
	ownPaths := map[string]bool{}
	for _, signum := range s.signa() {
		for _, held := range signum.GetSigils() {
			ownPaths[held.GetHttp().GetPath()] = true
		}
	}
	// 「[Opus 5.5] The node's own errors are a path it answers itself, as a sigil's is.」
	ownPaths[errorsPath] = true
	ownPaths[spansPath] = true
	for _, name := range s.pluginRegistry.ListEnabled() {
		// A plugin named as a path the node answers itself (rooms) does not take it over.
		if ownPaths["/api/"+name] {
			s.logger.Errorw("A plugin is named as a path the node answers itself; its HTTP routes are not served", "plugin", name, "path", "/api/"+name)
			continue
		}
		// Register exact match for /api/{plugin} (e.g., /api/code)
		exactPattern := "/api/" + name
		s.answer(exactPattern, s.handlePluginRequest)

		// Register wildcard for /api/{plugin}/* (e.g., /api/code/file.go)
		wildcardPattern := "/api/" + name + "/{path...}"
		s.answer(wildcardPattern, s.handlePluginRequest)

		s.pluginRoutes.Store(name, true)
		s.logger.Debugw("Registered HTTP routes", "plugin", name,
			"exact", exactPattern,
			"wildcard", wildcardPattern)
	}

	// Register WebSocket routes for plugins (same lazy pattern as HTTP routes above).
	// Plugins load asynchronously, so we register /ws/<name> from pre-registered names
	// and resolve the actual handler when the connection arrives.
	for _, name := range s.pluginRegistry.ListEnabled() {
		pattern := "/ws/" + name
		s.answerSocket(pattern, s.handlePluginWebSocket)
		s.logger.Debugw("Registered WebSocket route", "plugin", name, "path", pattern)
	}

	// Generic /ws/llm resolves the configured LLM provider and proxies to it.
	// UI connects here instead of hardcoding a plugin name.
	s.answerSocket("/ws/llm", s.handleLLMWebSocket)

	// Core QNTX handlers
	s.answerSocket("/ws", s.HandleWebSocket) // Custom WebSocket protocol (graph updates, logs, etc.)
	s.answer("/health", s.HandleHealth)
	s.answer("/api/dev", s.HandleDevMode)                                              // Dev mode status
	s.answer("/api/debug", s.HandleDebug)                                              // Browser console debugging (dev mode only)
	s.answer("/api/crash-test", s.HandleCrashTest)                                     // Flight recorder crash test (dev mode only)
	s.answer(errorsPath, s.HandleErrors)                                               // The errors the node answered with (GET), all deleted (DELETE)
	s.answer(spansPath, s.HandleSpans)                                                 // The spans the node ended (GET), all deleted (DELETE)
	s.answer(errorsPath+"/", s.HandleErrors)                                           // One deleted (DELETE /api/errors/{key}), or read by an id it was shown under (GET /api/errors/{id})
	s.answer("/api/pulse/executions/", s.HandlePulseExecution)                         // Individual execution (GET) and logs (GET /logs)
	s.answer("/api/pulse/schedules/", s.HandlePulseSchedule)                           // Individual schedule (GET/PATCH/DELETE)
	s.answer("/api/pulse/schedules", s.HandlePulseSchedules)                           // List/create schedules (GET/POST)
	s.answer("/api/pulse/jobs/", s.HandlePulseJob)                                     // Individual async job and sub-resources (GET)
	s.answer("/api/pulse/jobs", s.HandlePulseJobs)                                     // List async jobs (GET)
	s.answer("/api/prompt/", s.HandlePrompt)                                           // Prompt operations (preview/execute/list/save/get/versions)
	s.answer("/api/plugins/{name}/logs", s.HandlePluginLogs)                           // Plugin log stream (SSE)
	s.answer("/api/agent/live", s.HandleNodeAgentLive)                                 // The Node Agent's turn as it prints it (SSE)
	s.answer("/api/elements/{element}/live", s.HandleElementLive)                      // An element agent's turn as it prints it (SSE)
	s.answer("/api/plugins/{name}/config", s.HandlePluginConfig)                       // Plugin configuration (GET/PUT)
	s.answer(kubeNodesPath, s.kubeNodes)                                               // Every node, as Kubernetes's NodeList (GET)
	s.answer(kubeNodePath, s.kubeNode)                                                 // One node by its name, as Kubernetes's Node (GET)
	s.answer("/am/statusline", s.statusLine)                                           // What a status line draws (GET)
	s.answer("/api/types/", s.HandleTypes)                                             // Get specific type (GET /api/types/{typename})
	s.answer("/api/types", s.HandleTypes)                                              // List/create types (GET/POST)
	s.answer("/api/watchers/queue/stats", s.watcherHandler.HandleWatcherQueueStats)    // Watcher execution queue stats (GET)
	s.answer("/api/watchers/", s.watcherHandler.HandleWatchers)                        // Watcher CRUD (GET/PUT/DELETE /api/watchers/{id})
	s.answer("/api/watchers", s.watcherHandler.HandleWatchers)                         // List/create watchers (GET/POST)
	s.answer("/api/attestations", s.HandleAttestations)                                // Query (GET) / create (POST) attestations
	s.answer("/api/element-config", s.HandleElementConfig)                             // Plugin element config via attestations (GET/POST)
	s.answer("/api/canvases", s.canvasHandler.HandleCanvases)                          // The canvases of this namespace (GET), one created (POST)
	s.answer("/api/canvases/", s.canvasHandler.HandleCanvases)                         // One canvas: disable, enable, owners, access, invite; accept
	s.answer("/api/canvas", s.canvasHandler.HandleCanvas)                              // The canvas of this namespace (GET), created and named (POST)
	s.answer("/api/canvas/elements/", s.canvasHandler.HandleElements)                  // Element CRUD (GET/POST/DELETE /api/canvas/elements/{id})
	s.answer("/api/canvas/elements", s.canvasHandler.HandleElements)                   // List/create elements (GET/POST)
	s.answer("/api/canvas/compositions/", s.canvasHandler.HandleCompositions)          // Composition CRUD (GET/POST/DELETE /api/canvas/compositions/{id})
	s.answer("/api/canvas/compositions", s.canvasHandler.HandleCompositions)           // List/create compositions (GET/POST)
	s.answer("/api/canvas/minimized-windows/", s.canvasHandler.HandleMinimizedWindows) // Minimized window CRUD (DELETE /api/canvas/minimized-windows/{id})
	s.answer("/api/canvas/minimized-windows", s.canvasHandler.HandleMinimizedWindows)  // List/add minimized windows (GET/POST)
	s.answer("/api/canvas/export-dom", s.canvasHandler.HandleExportDOM)                // Export rendered DOM (POST /api/canvas/export-dom, demo mode only)
	s.answer("/api/canvas/export", s.canvasHandler.HandleExportStatic)                 // Export canvas via server-side rendering (GET /api/canvas/export?canvas_id={id})
	s.answer("/api/files/", s.HandleFiles)                                             // Serve stored file (GET /api/files/{id})
	s.answer("/api/files", s.HandleFiles)                                              // Upload file (POST)
	s.answer("/comet/", s.HandleComet)                                                 // A project's ground: read (GET /comet/{owner}/{repo}), built (POST) (ADR-050)
	// Python capability endpoint — delegates to whichever plugin declared python_provider=true.
	// TODO: generalize to capability-based routing for all provider types.
	s.answer("/api/python/execute", s.HandlePythonExecute)

	// An MCP client answers here (ADR-038). What it reaches is the line in
	// server/reach, not a scope it asked for. Both spellings answer: the mux
	// redirects the bare one, and a client follows that as a GET.
	s.answer("/mcp", s.HandleMCP)
	s.answer("/mcp/", s.HandleMCP)
	// 「[Opus 5.5] An MCP server the node consumes sends the person back here with the code (mcp_consumed.go).」
	s.answer(ConsumedCallbackPath, s.handleConsumedCallback)
	s.answer(ConsumedReturnPath, s.handleConsumedReturn)
	// 「[Opus 5.5] Each MCP server the node consumes, served to the node's agents as one of its own (mcp_consumed.go).」
	s.answer(ConsumedServedAt+"{name}", s.HandleConsumedServer)

	s.answer("/", s.HandleUnmatched)

}

// open builds what the node serves. A compiled line granting reach to a path
// nothing answers stops the node; a runtime one is said and not served. A
// handler no line names is ROOT's and nobody else's.
func (s *QNTXServer) open() error {
	s.opening.Lock()
	defer s.opening.Unlock()
	runtime := s.runtime()
	s.answerLinedPluginPaths(runtime)
	served, unnamed, err := reach.Open(s.answering, s.wrapping(), runtime)
	if err != nil {
		return err
	}
	s.served, s.unnamed = served, unnamed
	if len(unnamed) > 0 {
		s.logger.Infow("Only ROOT reaches these; no line in server/reach names them",
			"paths", unnamed)
	}
	s.sayUnanswered()
	return nil
}

// sayUnanswered warns of every runtime reach line the node did not serve,
// because nothing answers its path: a plugin not running now.
func (s *QNTXServer) sayUnanswered() {
	for _, path := range s.served.Unanswered() {
		s.logger.Warnw("A reach line is not served: nothing answers its path; a plugin that serves it is not running",
			"path", path)
	}
}

// corsMiddleware adds CORS headers to HTTP responses using configured allowed origins
// Uses the same origin validation as WebSocket connections (server.allowed_origins config)
func (s *QNTXServer) corsMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")

		// If origin is present and allowed by config, set CORS headers
		if origin != "" && checkOrigin(r) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}

		// Explicit methods and headers required — wildcard (*) is forbidden
		// when credentials: 'include' is used (cross-origin with cookies).
		// A method the API serves and this list omits reaches the browser as a
		// refused preflight, which arrives as a network error naming nothing.
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		// 「[Opus 5.5] The page is on another origin than the node: Server-Timing unexposed is unread.」
		w.Header().Set("Access-Control-Expose-Headers", "Server-Timing")

		// Handle preflight requests
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}

		next(w, r)
	}
}

// handlePluginRequest dynamically routes requests to plugin handlers
// This enables async plugin loading - routes are registered immediately,
// but plugin muxes are initialized lazily when plugins finish loading
func (s *QNTXServer) handlePluginRequest(w http.ResponseWriter, r *http.Request) {
	// Extract plugin name from /api/{plugin}/* path
	path := r.URL.Path
	if len(path) < 6 || path[:5] != "/api/" {
		http.Error(w, governance.Say("invalid-plugin-route"), http.StatusBadRequest)
		return
	}

	remaining := path[5:]
	pluginName := remaining
	if idx := strings.Index(remaining, "/"); idx != -1 {
		pluginName = remaining[:idx]
	}

	// Check if plugin is ready
	if !s.pluginRegistry.IsReady(pluginName) {
		w.Header().Set("Retry-After", "5")
		http.Error(w, governance.Say("plugin-is-still-loading-please-retry", "plugin-name", fmt.Sprintf("%s", pluginName)), http.StatusServiceUnavailable)
		return
	}

	// Check if mux was pre-registered (e.g. by plugin restart callback).
	// This avoids the slow lazy-init path that calls Initialize over gRPC.
	muxVal, muxExists := s.pluginMuxes.Load(pluginName)
	if !muxExists {
		// Lazy-initialize plugin mux on first request (after plugin loads)
		// Use sync.Once per plugin to ensure thread-safe one-time initialization
		onceVal, _ := s.pluginMuxInit.LoadOrStore(pluginName, &sync.Once{})
		once, isOnce := onceVal.(*sync.Once)
		if !isOnce {
			s.logger.Errorw("Plugin mux init guard held the wrong type; refusing the request", "plugin", pluginName)
			http.Error(w, governance.Say("plugin-routing-state-is-corrupt", "plugin-name", fmt.Sprintf("%s", pluginName)), http.StatusInternalServerError)
			return
		}

		// All concurrent requests will block here until initialization completes
		var initErr error
		once.Do(func() {
			plugin, ok := s.pluginRegistry.Get(pluginName)
			if !ok {
				initErr = errors.Newf("plugin '%s' not found", pluginName)
				return
			}

			// Initialize plugin with services (calls gRPC Init which populates plugin's httpMux)
			if err := plugin.Initialize(r.Context(), s.services); err != nil {
				s.logger.Errorw("Failed to initialize plugin",
					"plugin", pluginName,
					"error", err)
				initErr = err
				return
			}

			mux := http.NewServeMux()
			if err := plugin.RegisterHTTP(mux); err != nil {
				s.logger.Errorw("Failed to register HTTP handlers for plugin",
					"plugin", pluginName,
					"error", err)
				initErr = err
				return
			}

			s.pluginMuxes.Store(pluginName, mux)
			if ep, ok := plugin.(*grpc.ExternalDomainProxy); ok {
				s.logger.Infow("Initialized HTTP handlers for plugin", "plugin", pluginName, "addr", ep.Addr())
			} else {
				s.logger.Infow("Initialized HTTP handlers for plugin", "plugin", pluginName)
			}
		})

		// Check if initialization failed
		if initErr != nil {
			http.Error(w, governance.Say("plugin-initialization-failed", "plugin-name", fmt.Sprintf("%s", pluginName), "init-err", fmt.Sprintf("%v", initErr)), http.StatusInternalServerError)
			return
		}

		muxVal, muxExists = s.pluginMuxes.Load(pluginName)
		if !muxExists {
			http.Error(w, governance.Say("plugin-mux-not-found-after-initialization", "plugin-name", fmt.Sprintf("%s", pluginName)), http.StatusInternalServerError)
			return
		}
	}

	// Serve request through plugin's mux
	// Try with stripped prefix first (e.g., /api/code/health -> /health)
	// If that 404s, try with full path (backward compatibility)
	// This allows plugins to register routes either way (Issue #277)
	mux, isMux := muxVal.(*http.ServeMux)
	if !isMux {
		s.logger.Errorw("Plugin mux entry held the wrong type; refusing the request", "plugin", pluginName)
		http.Error(w, governance.Say("plugin-routing-state-is-corrupt", "plugin-name", fmt.Sprintf("%s", pluginName)), http.StatusInternalServerError)
		return
	}

	// Strip /api/{plugin} prefix
	strippedPath := strings.TrimPrefix(path, "/api/"+pluginName)
	if strippedPath == "" {
		strippedPath = "/"
	}

	// Read body once — Clone() does not preserve it, and the fallback path also needs it.
	var bodyBytes []byte
	if r.Body != nil {
		var err error
		bodyBytes, err = io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, governance.Say("failed-to-read-request-body", "err", fmt.Sprintf("%v", err)), http.StatusBadRequest)
			return
		}
		sqlclose.Log(r.Body.Close(), s.logger, "the plugin request body")
	}

	// The plugin answers as its caller, the way a sigil does: the caller's call,
	// open until the plugin has answered.
	r = r.WithContext(s.callFor(r.Context()))
	if done, opened := r.Context().Value(callDoneKey{}).(func()); opened {
		defer done()
	}

	// Try stripped path first (modern approach)
	recorder := &responseRecorder{ResponseWriter: w, statusCode: http.StatusOK}
	newReq := r.Clone(r.Context())
	newReq.URL.Path = strippedPath
	newReq.RequestURI = strippedPath
	newReq.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	newReq.ContentLength = int64(len(bodyBytes))
	mux.ServeHTTP(recorder, newReq)

	// If 404, try full path (backward compat for plugins that include prefix)
	if recorder.statusCode == http.StatusNotFound {
		s.logger.Debugw("Stripped path 404, trying full path",
			"plugin", pluginName,
			"stripped", strippedPath,
			"full", path)
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		r.ContentLength = int64(len(bodyBytes))
		mux.ServeHTTP(w, r)
		return
	}

	// Write buffered response
	recorder.flush(s.logger)
}

// handleLLMWebSocket resolves the active LLM provider and proxies the WebSocket
// connection to it. The UI connects to /ws/llm without knowing the plugin name.
func (s *QNTXServer) handleLLMWebSocket(w http.ResponseWriter, r *http.Request) {
	provider, err := prompt.ProviderNamed("")
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	r.URL.Path = "/ws/" + provider
	s.handlePluginWebSocket(w, r)
}

// handlePluginWebSocket proxies WebSocket connections to the plugin's handler.
// Like handlePluginRequest, it waits for the plugin to be ready (async loading).
func (s *QNTXServer) handlePluginWebSocket(w http.ResponseWriter, r *http.Request) {
	// Extract plugin name from /ws/<name>
	pluginName := strings.TrimPrefix(r.URL.Path, "/ws/")

	// Wait for plugin to be ready (polls briefly since plugins load async)
	if !s.pluginRegistry.IsReady(pluginName) {
		// Give async loading a moment to finish
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && !s.pluginRegistry.IsReady(pluginName) {
			time.Sleep(100 * time.Millisecond)
		}
		if !s.pluginRegistry.IsReady(pluginName) {
			http.Error(w, governance.Say("plugin-is-still-loading", "plugin-name", fmt.Sprintf("%s", pluginName)), http.StatusServiceUnavailable)
			return
		}
	}

	p, ok := s.pluginRegistry.Get(pluginName)
	if !ok {
		http.Error(w, governance.Say("plugin-not-found", "plugin-name", fmt.Sprintf("%s", pluginName)), http.StatusNotFound)
		return
	}

	wsHandlers, err := p.RegisterWebSocket()
	if err != nil {
		s.logger.Errorw("Failed to get WebSocket handlers", "plugin", pluginName, "error", err)
		http.Error(w, governance.Say("plugin-websocket-error", "plugin-name", fmt.Sprintf("%s", pluginName), "err", fmt.Sprintf("%v", err)), http.StatusInternalServerError)
		return
	}

	handler, ok := wsHandlers["/ws/"+pluginName]
	if !ok {
		http.Error(w, governance.Say("plugin-has-no-websocket-handler-at-ws", "plugin-name", fmt.Sprintf("%s", pluginName)), http.StatusNotFound)
		return
	}

	handler.ServeWS(w, r)
}

// responseRecorder captures response to detect 404s
type responseRecorder struct {
	http.ResponseWriter
	statusCode  int
	body        []byte
	wroteHeader bool
}

func (rr *responseRecorder) Header() http.Header {
	return rr.ResponseWriter.Header()
}

func (rr *responseRecorder) WriteHeader(code int) {
	if !rr.wroteHeader {
		rr.statusCode = code
		rr.wroteHeader = true
	}
}

func (rr *responseRecorder) Write(b []byte) (int, error) {
	if !rr.wroteHeader {
		rr.WriteHeader(http.StatusOK)
	}
	rr.body = append(rr.body, b...)
	return len(b), nil
}

func (rr *responseRecorder) flush(logger *zap.SugaredLogger) {
	if rr.wroteHeader {
		rr.ResponseWriter.WriteHeader(rr.statusCode)
	}
	if len(rr.body) > 0 {
		if _, err := rr.ResponseWriter.Write(rr.body); err != nil {
			logger.Warnw("Buffered plugin response not delivered",
				"status", rr.statusCode, "bytes", len(rr.body), "error", err)
		}
	}
}

// statusLine answers /am/statusline, which takes GET alone.
func (s *QNTXServer) statusLine(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	s.statusLineHandler.HandleStatusLine(w, r)
}
