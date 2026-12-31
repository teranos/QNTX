package server

import (
	"context"
	"fmt"
	"net"
	"net/http"
	_ "net/http/pprof"
	"runtime"
	"time"

	"github.com/teranos/QNTX/internal/sqlclose"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/teranos/QNTX/internal/sacred"
	errors "github.com/teranos/sacred-error"
)

func init() {
	runtime.SetMutexProfileFraction(5)
	runtime.SetBlockProfileRate(1000)
}

// Opening/Closing Phase 4: Server state management

// getState returns the current server state
func (s *QNTXServer) getState() ServerState {
	return ServerState(s.state.Load())
}

// setState atomically updates the server state
func (s *QNTXServer) setState(newState ServerState) {
	s.state.Store(int32(newState))
	s.logger.Infow("Server state changed", "new_state", stateString(newState))
}

// stateString returns human-readable state name
func stateString(state ServerState) string {
	switch state {
	case ServerStateRunning:
		return "running"
	case ServerStateDraining:
		return "draining"
	case ServerStateStopped:
		return "stopped"
	default:
		return "unknown"
	}
}

// startBackgroundServices starts all background service goroutines
func (s *QNTXServer) startBackgroundServices() {
	s.wg.Go("rooms.githubComments", s.sayWaitingRoomComments)
	s.wg.Go("rooms.githubWakes", s.tellDueAgents)
	s.wg.Go("memory.inStep", s.keepMemoriesInStep)
	s.wg.Go("collected.deliver", s.keepDeliveringCollected)
	s.wg.Go("passkeys.kept", s.keepLayesPasskeys)
	// On its own: a phone Apple is slow to reach holds up nothing that is delivered.
	s.wg.Go("waits.shown", s.keepShowingWhatWaits)
	s.wg.Go("usage.github", s.theUsage().Keep)
	// Pulse runs because the node runs. It is not separate enough from the node
	// to be worth turning on and off, so there is no state to consult here and
	// nothing that can leave a node up with its scheduled work silently dead.
	s.daemon.Start()
	if s.ticker != nil {
		s.ticker.Start()
		s.logger.Debugw("Pulse ticker started")
	}
	s.logger.Debugw("Daemon started", "workers", s.daemon.Workers())

	// Start auth session sweep (if auth is enabled)
	if s.authHandler != nil {
		s.authHandler.StartSessionSweep(s.wg.Add("auth.sessionSweep"), s.ctx.Done())
	}

	// Start rate limiter sweep goroutine
	s.wg.Go("server.sweepRateLimiters", func() {
		s.sweepRateLimiters(s.ctx)
	})

	// Broadcast worker is started in Run() method
	s.startJobUpdateBroadcaster()
	s.startDaemonStatusBroadcaster()

	// Start Pulse execution completion poller (if ticker is available)
	if s.ticker != nil {
		s.startPulseExecutionPoller()
	}

	// Start watcher queue status broadcaster
	if s.watcherEngine != nil {
		s.startWatcherQueueBroadcaster()
	}

	s.startSayingSpend()
	s.startPluginHealthRefresher()
	s.startHostGauges()
}

// 「[Opus 5.5] startStep says how long each part of Start took, the way "Boot step" says」
// 「[Opus 5.5] it for the stores: "make sure QNTX can boot under a minute".」
func (s *QNTXServer) startStep() func(string) {
	last := time.Now()
	return func(what string) {
		now := time.Now()
		s.logger.Infow("Boot step", "step", what, "took_ms", now.Sub(last).Milliseconds())
		last = now
	}
}

// Start starts the server on the specified port
func (s *QNTXServer) Start(port int, openBrowserFunc func(url string)) error {
	// Before anything reads a record that names a repository.
	step := s.startStep()
	if err := s.nameForges(); err != nil {
		return errors.Wrap(err, "the node's records name a repository without its forge")
	}
	step("forges named")

	// Start the hub in a goroutine. It owns every send to every client, so it
	// ending quietly is the node still up and answering nobody.
	s.wg.Go("server.hub", s.Run)

	// Start all background services
	s.startBackgroundServices()
	step("background services started")

	// The node listens on the port am.toml says, and on no other: a port taken
	// stops the node at the bind below rather than moving it somewhere unsaid.

	// Where an agent the node runs reaches the node's own MCP.
	s.ownURL = ownURLOf(s.bindAddress, port)
	if nowhere := nixIsNowhere(); nowhere != "" {
		s.logger.Errorw(nowhere, "looked_in", nixBins)
	}
	if s.agentsControls().Repo != "" {
		// 「[Opus 5.6] The merge that brought them mailed what was wrong with them; a restart does not again.」
		s.takeControls(func(error) {})
	} else {
		s.groundTheAgents()
	}
	s.keepGroundPut()
	step("agents grounded")

	// What this node can answer, and then what the table grants reach to. A
	// compiled grant naming a path nothing answers stops the node here.
	s.setupHTTPRoutes()
	step("routes set up")
	if err := s.open(); err != nil {
		return errors.Wrap(err, "the node cannot serve what server/reach grants")
	}
	step("reach opened")

	url := fmt.Sprintf("http://localhost:%d", port)
	s.logger.Infow("Server ready",
		"url", url,
		"bind", s.bindAddress,
		"port", port,
	)

	// Attest startup via ground delivery

	// Open browser if callback provided
	if openBrowserFunc != nil {
		s.logger.Infow("Opening browser", "url", url)
		openBrowserFunc(url)
		s.logger.Infow("Browser launch triggered (async)")

		// Detect slow browser connection
		s.wg.Go("server.monitorBrowserConnection", s.monitorBrowserConnection)
	}

	// Signal that the server is fully ready — plugins can now initialize.
	// Through sacred: onReady is where plugin loading is kicked off, so it is
	// somebody else's code reached from the node's own startup.
	if s.onReady != nil {
		sacred.Go("server.onReady", s.onReady)
	}
	if s.integrityChecker != nil {
		sacred.Go("store.integrity", s.keepCheckingIntegrity)
	}

	// 「[Opus 5.6] Every request served is a span, so a caller's journey through the」
	// 「[Sonnet 5.5, Opus 5.5] node is read in Sentry; the gate names it by its route. A routine one」
	// 「[Sonnet 5.5, Opus 5.5] is not sent once it ended (RoutineSpan), and is counted all the same.」
	served := otelhttp.NewHandler(strictTransport(s.served), "served")
	if err := s.goOnNATS(served); err != nil {
		return err
	}
	step("on NATS")

	sacred.Go("server.pprof", func() { s.servePprof(s.deps.cfg.Server.PprofPort) })
	s.startResting(s.deps.cfg.Server.NamespaceIdle)

	s.httpServer = &http.Server{
		Addr: fmt.Sprintf("%s:%d", s.bindAddress, port),
		// The node's own mux. Anything registered on http.DefaultServeMux —
		// net/http/pprof's init, or a route someone forgot to declare — is not
		// on this one and answers 404.
		Handler:           served,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// ReadTimeout and WriteTimeout must be 0 — non-zero values kill
		// long-lived WebSocket connections (graph, sync).
	}
	// gRPC is HTTP/2, and behind a front door that ended TLS it arrives
	// without it: A2A over gRPC is served on this port (a2a_grpc.go).
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	s.httpServer.Protocols = protocols
	// A turn can be quiet for minutes. HTTP+JSON and JSON-RPC keep a stream
	// alive with a line (streamKeptAlive); gRPC's is the connection's own ping.
	s.httpServer.HTTP2 = &http.HTTP2Config{SendPingTimeout: streamKeptAlive}
	listener, err := net.Listen("tcp", s.httpServer.Addr)
	if err != nil {
		return errors.Wrapf(err, "failed to listen on %s", s.httpServer.Addr)
	}
	s.logger.Debugw(fmt.Sprintf("HTTP server listening on %s:%d", s.bindAddress, port))
	// Listening already, so what GitHub sends again waits at the socket rather
	// than being refused before Serve takes it.
	s.wg.Go("github.deliveriesCatchUp", s.CatchUpDeliveries)
	// 「[Opus 5.6] Azure asks the node who it is before it answers, so the clouds are asked once the node can be.」
	s.wg.Go("usage.clouds", func() { s.theUsage().WatchClouds(s.deps.cfg.Usage) })
	s.wg.Go("usage.net", func() { s.theUsage().WatchNet(s.deps.cfg.Usage) })
	s.wg.Go("usage.cloudflare", func() { s.theUsage().WatchCloudflare(s.deps.cfg.Usage) })
	s.registerForwards()
	s.wg.Go("github.forwardsSweep", s.SweepForwards)
	return s.httpServer.Serve(listener)
}

// monitorBrowserConnection warns if no clients connect within 5 seconds
func (s *QNTXServer) monitorBrowserConnection() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	select {
	case <-ticker.C:
		s.mu.Lock()
		clientCount := len(s.clients)
		s.mu.Unlock()

		if clientCount == 0 {
			s.logger.Warnw("No browser connected after 5 seconds",
				"elapsed_seconds", 5,
				"hint", "Browser may be delayed by extensions, previous pages, or system settings",
			)
		}
	case <-s.ctx.Done():
		return
	}
}

// Stop gracefully shuts down the server and cleans up resources
func (s *QNTXServer) Stop() error {
	s.logger.Infow("Initiating server shutdown")

	// Attest shutdown immediately — before any teardown that might get interrupted

	// Opening/Closing Phase 4: Transition to draining state
	s.setState(ServerStateDraining)

	// A plugin closing is not a plugin failing: health polling restarted
	// plugins mid-shutdown, and the stop hung until systemd killed it.
	// A node running without a plugin manager has no plugins to stop watching.
	switch managing := s.pluginManager.(type) {
	case managerRuns:
		managing.manager.StopWatching()
	case noPluginManager:
	}

	// Stop daemon FIRST before stopping server goroutines
	s.daemon.Stop()

	// Stop every namespace's watcher engine — drain loops stop, in-flight entries re-queued for next startup
	for _, engine := range s.allEngines() {
		engine.Stop()
	}
	// The embeddings handler reads the node's own db, which its opener closes
	// after Stop returns. Closed here, every reader after this line failed.

	// Clear service providers before killing plugins — observers check HasProvider()
	// and will skip routing once providers are cleared.
	if s.servicesManager != nil {
		// A router the node runs without holds no providers to clear.
		s.servicesManager.ClearProviders()
	}

	// Shutdown plugins and gRPC services
	if err := s.pluginRegistry.ShutdownAll(s.ctx); err != nil {
		s.logger.Errorw("Plugins did not all shut down cleanly; processes or locks may survive", "error", err)
	}
	if s.servicesManager != nil {
		s.servicesManager.Shutdown()
	}
	s.logger.Debugw("Plugins shut down")

	if s.overNATS != nil {
		s.overNATS.Close()
	}

	// Gracefully shut down the HTTP server — stops accepting new connections
	// while allowing in-flight requests to complete.
	if s.httpServer != nil {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		if err := s.httpServer.Shutdown(shutdownCtx); err != nil {
			s.logger.Errorw("HTTP server did not shut down cleanly; the port may still be held", "error", err)
		}
	}

	// Close all client connections BEFORE cancelling context
	// This ensures readPump/writePump exit cleanly before context cancellation
	s.mu.Lock()
	clientsToClose := make([]*Client, 0, len(s.clients))
	for client := range s.clients {
		clientsToClose = append(clientsToClose, client)
		delete(s.clients, client)
	}
	s.mu.Unlock()

	if len(clientsToClose) > 0 {
		s.logger.Infow("Closing client connections", "count", len(clientsToClose))
		for _, client := range clientsToClose {
			// Close unblocks the client's readPump; at shutdown a close that
			// fails still gets its line.
			sqlclose.Log(client.conn.Close(), s.logger, "a client websocket")
		}
	}

	// Cancel context to signal all server goroutines to stop
	if s.cancel != nil {
		s.cancel()
	}

	// Wait for goroutines with timeout
	// Goroutines should exit quickly now that:
	// 1. WebSocket connections are closed (unblocking readPump)
	// 2. Context is cancelled (stopping writePump and broadcasters)
	done := make(chan struct{})
	sacred.Go("server.awaitShutdown", func() {
		s.wg.Wait()
		close(done)
	})

	waitStart := time.Now()
	still := time.NewTicker(shutdownWaitSaid)
	defer still.Stop()
	deadline := time.After(ShutdownTimeout)
waiting:
	for {
		select {
		case <-done:
			s.logger.Infow("Server goroutines stopped", "took", time.Since(waitStart))
			break waiting
		case <-still.C:
			s.logger.Infow("Still waiting on server goroutines",
				"waited", time.Since(waitStart).Round(time.Second), "running", s.wg.Running())
		case <-deadline:
			s.logger.Warnw("Goroutine shutdown timed out, forcing exit",
				"timeout", ShutdownTimeout, "running", s.wg.Running())
			break waiting
		}
	}

	// Closed after the requests and goroutines that read them have stopped, and
	// before the node's own db, which its opener closes last, after Stop returns.
	if s.watcherDB != nil {
		sqlclose.Log(s.watcherDB.Close(), s.logger, "the watcher db")
	}
	if s.pulseReadDB != nil && s.pulseReadDB != s.nodeDB {
		sqlclose.Log(s.pulseReadDB.Close(), s.logger, "the pulse read db")
	}

	// Every namespace sends what its landing file holds before the process
	// ends. Nothing serves now, so nothing lands after its last send.
	s.logger.Infow("Closing namespaces; each sends what it holds first")
	// 「[Opus 5.5] On K the close went 22 minutes past Ground's last send and said nothing of」
	// 「[Opus 5.5] it: what is not said is not known. It says it still waits, as the goroutines do.」
	closed := make(chan struct{})
	sacred.Go("server.closeNamespaces", func() {
		s.held.CloseAll()
		close(closed)
	})
	closeStart := time.Now()
	closing := time.NewTicker(shutdownWaitSaid)
	defer closing.Stop()
closingNamespaces:
	for {
		select {
		case <-closed:
			break closingNamespaces
		case <-closing.C:
			s.logger.Infow("Still closing namespaces", "waited", time.Since(closeStart).Round(time.Second))
		}
	}
	s.logger.Infow("Namespaces closed", "took", time.Since(closeStart))
	s.closeStores()

	// Stop config watcher
	if s.configWatcher != nil {
		if err := s.configWatcher.Stop(); err != nil {
			s.logger.Errorw("Config watcher did not stop; it may still hold a file handle", "error", err)
		} else {
			s.logger.Debugw("Config watcher stopped")
		}
	}

	// The last of what the node logged as it stopped is counted; it is written now.
	s.flushIssues()
	// 「[Opus 5.5] The last of the errors the node answered with is written now too.」
	s.flushErrors()
	// 「[Opus 5.5] And the last of the spans the node ended.」
	s.flushSpans()
	s.closeSpans()

	// Opening/Closing Phase 4: Mark shutdown complete
	s.setState(ServerStateStopped)

	s.logger.Infow("Server shutdown complete",
		"broadcast_drops", s.broadcastDrops.Load(),
	)

	return nil
}
