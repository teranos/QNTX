package server

// This file contains HTTP handler methods for QNTXServer.
// It provides HTTP endpoints for:
// - WebSocket connections (HandleWebSocket)
// - Paths no route claims (HandleUnmatched)
// - Health checks (HandleHealth)

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/internal/sqlclose"
	"github.com/teranos/QNTX/internal/version"
	"github.com/teranos/QNTX/plugin"
	plugingrpc "github.com/teranos/QNTX/plugin/grpc"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/pulse/async"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

func (s *QNTXServer) HandleWebSocket(w http.ResponseWriter, r *http.Request) {
	// Read before the upgrade: past it there is no request left to ask, and a
	// connection that does not know whose it is cannot be told apart from
	// anyone else's when the node broadcasts.
	admitted, gated := auth.AdmissionFrom(r.Context())

	// A socket that carried its session as a subprotocol is answered in it:
	// a browser closes a handshake whose offered protocol was not selected.
	var selected http.Header
	if proto, ok := auth.SocketBearer(r); ok {
		selected = http.Header{"Sec-WebSocket-Protocol": []string{proto}}
	}

	upgrader := getAxUpgrader()
	conn, err := upgrader.Upgrade(w, r, selected)
	if err != nil {
		s.logger.Errorw("WebSocket upgrade failed", "error", err, "remote_addr", r.RemoteAddr)
		return
	}

	client := &Client{
		server:     s,
		conn:       conn,
		sendMsg:    make(chan interface{}, 256),
		id:         fmt.Sprintf("%s_%d", r.RemoteAddr, time.Now().UnixNano()),
		admitted:   admitted,
		gated:      gated,
		registered: make(chan struct{}),
	}

	// Which universe this socket is in, said once at the only point it is
	// settled. A wrong answer here is a page shown another namespace's world.
	u, err := client.universe()
	if err != nil {
		s.logger.Errorw("A websocket was admitted but reaches no namespace",
			"client_id", client.id, "identity", admitted.Identity, "error", err)
		sqlclose.Log(conn.Close(), s.logger, "the websocket")
		return
	}
	client.in = u.Name()

	// Held before it is named: the version message tells the page which socket
	// it is, and a prompt naming it at once finds it held.
	s.register <- client
	select {
	case <-client.registered:
	case <-s.ctx.Done():
		sqlclose.Log(conn.Close(), s.logger, "the websocket")
		return
	}

	// Send version info BEFORE starting writePump (avoid concurrent writes)
	versionInfo := version.Get()
	versionMsg := map[string]interface{}{
		"type":       "version",
		"version":    versionInfo.Version,
		"commit":     versionInfo.Short(),
		"build_time": versionInfo.BuildTime,
		"owner":      "SBVH",
		// Which socket this is, told to it alone: what it asks for over HTTP
		// names it, and a stream it asked for is sent to it and no other.
		// "3. who? the receiver?"
		"socket": client.id,
	}
	if err := conn.WriteJSON(versionMsg); err != nil {
		s.logger.Debugw("Failed to send version info",
			"client_id", client.id,
			"error", err,
		)
	}

	// Send system capabilities on connection (inform client of available optimizations)
	s.wg.Go("ws.sendSystemCapabilities", func() { s.sendSystemCapabilitiesToClient(client) })

	// Send active jobs on connection (so hard refresh shows current jobs)
	s.wg.Go("ws.sendInitialJobs", func() { s.sendInitialJobsToClient(client) })

	// Send daemon status on connection (so the daemon badge renders immediately)
	s.wg.Go("ws.sendInitialDaemonStatus", func() { s.sendInitialDaemonStatusToClient(client) })

	// Reading and writing the socket. Through sacred so a panic in either is a
	// logged error rather than the end of the node: one of these took the
	// whole process down on a watcher upsert, and nothing was told.
	s.wg.Go("ws.readPump", client.readPump)
	s.wg.Go("ws.writePump", client.writePump)
}

// sendInitialJobsToClient sends job history to a newly connected client.
// Waits briefly for registration to complete, then sends active and recent jobs.
func (s *QNTXServer) sendInitialJobsToClient(client *Client) {
	// Small delay to ensure client is fully registered
	select {
	case <-time.After(50 * time.Millisecond):
	case <-s.ctx.Done():
		return
	}

	jobs, err := s.loadJobHistoryForClient(client)
	if err != nil {
		s.logger.Errorw("Failed to load job history", "client_id", client.id, "error", err)
		s.sendErrorToClient(client, "job_history", err)
		return
	}
	if len(jobs) == 0 {
		return
	}

	s.logger.Debugw("Sending job history to new client",
		"client_id", client.id,
		"total", len(jobs),
	)

	for _, job := range jobs {
		s.sendJobToClient(client, job, true)
	}
}

// sendInitialDaemonStatusToClient sends current daemon status to a newly connected client.
// Without this, clients wait up to 30s (idle broadcaster tick) before seeing the daemon badge.
func (s *QNTXServer) sendInitialDaemonStatusToClient(client *Client) {
	// Small delay to ensure client is fully registered
	select {
	case <-time.After(50 * time.Millisecond):
	case <-s.ctx.Done():
		return
	}

	// Get current status (same logic as broadcastDaemonStatus but targeted to one client)
	stats, err := s.daemon.GetQueue().GetStats()
	if err != nil {
		return
	}

	activeJobs := stats.Running + stats.Queued
	loadPercent := float64(activeJobs) / float64(1) * 100
	if loadPercent > 100 {
		loadPercent = 100
	}

	msg := DaemonStatusMessage{
		Type:        "daemon_status",
		Running:     true, // Pulse starts because the node starts
		ActiveJobs:  activeJobs,
		QueuedJobs:  stats.Queued,
		LoadPercent: loadPercent,
		Timestamp:   time.Now().Unix(),
	}

	req := &broadcastRequest{
		reqType: "message",
		msg:     msg,
		to:      toClient(client.id),
	}

	select {
	case s.broadcastReq <- req:
	case <-s.ctx.Done():
	default:
	}
}

// loadJobHistoryForClient fetches active, completed, and failed jobs.
func (s *QNTXServer) loadJobHistoryForClient(client *Client) ([]*async.Job, error) {
	queue := s.daemon.GetQueue()
	var allJobs []*async.Job

	// A query that failed and a queue that is empty both arrive as no jobs, so
	// continuing here shows the client a history missing rows it cannot see.
	activeJobs, err := queue.ListActiveJobs(100)
	if err != nil {
		return nil, errors.Wrap(err, "failed to load active jobs")
	}
	allJobs = append(allJobs, activeJobs...)

	completedJobs, err := queue.ListJobs(async.JobStatusCompleted, 50)
	if err != nil {
		return nil, errors.Wrap(err, "failed to load completed jobs")
	}
	allJobs = append(allJobs, completedJobs...)

	// Failed jobs are not sent to new clients — they are historical noise.
	// Active and completed jobs are sufficient for the client to show current state.

	return allJobs, nil
}

// sendErrorToClient puts a failure in front of the client whose interaction
// caused it, on the socket it is already holding. `surface` names where it
// happened so the UI can place it rather than dumping it in a console.
func (s *QNTXServer) sendErrorToClient(client *Client, surface string, err error) {
	envelope := newErrorEnvelope(surface, err)
	// 「[Opus 5.5] What the client is shown is counted in errors_kept, and Sentry is offered it from there (errors_sentry.go).」
	s.logger.Infow("Sending failure to client",
		"error_id", envelope.ID, "surface", surface, "client_id", client.id, "error", err)

	// Same envelope the HTTP path writes, with a type so the socket router can
	// find it. One failure looks the same wherever it surfaces.
	msg := socketError{envelope}

	req := &broadcastRequest{
		reqType: "message",
		msg:     msg,
		to:      toClient(client.id),
	}

	select {
	case s.broadcastReq <- req:
	case <-s.ctx.Done():
	}
}

// sendJobToClient sends a job update message to a specific client.
// Sends are routed through broadcast worker (thread-safe).
func (s *QNTXServer) sendJobToClient(client *Client, job *async.Job, isInitial bool) {
	metadata := map[string]interface{}{
		"timestamp": time.Now().Unix(),
		"initial":   isInitial,
	}

	msg := JobUpdateMessage{
		Type:     "job_update",
		Job:      job,
		Metadata: metadata,
	}

	// Send to broadcast worker (thread-safe)
	req := &broadcastRequest{
		reqType: "message",
		msg:     msg,
		to:      toClient(client.id),
	}

	select {
	case s.broadcastReq <- req:
	case <-s.ctx.Done():
		return
	default:
		s.logger.Warnw("Broadcast request queue full, skipping job",
			"client_id", client.id,
			"job_id", job.ID,
		)
	}
}

// HandleUnmatched answers a path no route claims. The node serves no page: the
// web is served beside it, by its dev server or a static host.
func (s *QNTXServer) HandleUnmatched(w http.ResponseWriter, r *http.Request) {
	s.logger.Debugw("No route", "path", r.URL.Path)
	measure.Count(measure.RouteUnmatched, 1, measure.String(measure.AttrMethod, r.Method))
	http.Error(w, governance.Say("nothing-answers-on-this-node-its-web", "path", r.URL.Path), http.StatusNotFound)
}

// HandleHealth serves the unauthenticated liveness probe.
//
// Deliberately returns nothing beyond {"status":"ok"} — the endpoint is
// public (wrapPublic in routing), so any additional field is a reconnaissance
// signal for an unauthenticated caller. The commit is behind auth, at
// /am/version; the version tag, health and syscap are on the agent card.
func (s *QNTXServer) HandleHealth(w http.ResponseWriter, r *http.Request) {
	// The operational store holds the passkeys, jobs, schedules and canvas.
	// Unreadable, QNTX cannot function, so health is that read and ok means
	// nothing else.
	// A probe that could not be delivered is a probe nobody answered, and the
	// caller is already gone by then, so it goes where the operator can find it.
	status, state := s.health(r.Context())
	if err := writeJSON(w, status, map[string]string{"status": state}); err != nil {
		s.logger.Errorw("health not written", "state", state, "error", err)
	}
}

// health is what HandleHealth answers: ok, degraded or down, with its status.
// The agent card says the same word.
func (s *QNTXServer) health(ctx context.Context) (int, string) {
	if s.nodeDB == nil {
		return http.StatusServiceUnavailable, "down"
	}
	// "K can be healthy and stable and i know it"
	// 「[Opus 5.5] Asked on the watch's own connection, once the watch runs: through the pool, health was」
	// 「[Opus 5.5] whether a connection came free. On 2026-12-18 k's answered nothing for 12 s and more behind」
	// 「[Opus 5.5] the node's own writers, while its store answered.」
	if err := s.askTheStore(ctx, s.storeOwn.Load()); err != nil {
		s.logger.Errorw("health: the operational store is unreadable", "error", err)
		return http.StatusServiceUnavailable, "down"
	}
	// That ping is the operational store and says nothing about the store the
	// attestations are in. A node refusing every attestation answered ok here
	// for seven days.
	if s.attestationStoreFailing() {
		return http.StatusOK, "degraded"
	}
	// QuickDev keeps its attestations without ATS, for developing against and
	// not for keeping, and ok would say otherwise.
	if quickdev {
		return http.StatusOK, "quickdev"
	}
	return http.StatusOK, "ok"
}

// attestationStoreFailing reports whether the last stats refresh could not
// reach the attestation store. The refresher runs every 30 seconds and counts
// what the store holds, so this is a measurement rather than a probe.

// Only a recorded failure answers true. Nothing measured yet is not evidence of
// being unwell, and health does not get to guess either way.
func (s *QNTXServer) attestationStoreFailing() bool {
	if s == nil {
		return false
	}
	if s.attestationWriteFailed.Load() {
		return true
	}
	c := &s.counted
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.at.IsZero() && c.err != nil
}

// pluginAction is the answer of the plugins signum's pause, resume, restart,
// enable and disable sigils.
func (s *QNTXServer) pluginAction(ctx context.Context, name, action string) (*protocol.PluginAction, *protocol.Refusal) {
	var err error

	switch action {
	case "pause":
		err = s.pluginRegistry.Pause(ctx, name)
		if err != nil {
			s.logger.Warnw("Failed to pause plugin", "plugin", name, "error", err)
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "name", Says: err.Error()}
		}
		s.logger.Infow("Plugin paused", "plugin", name)

	case "resume":
		err = s.pluginRegistry.Resume(ctx, name)
		if err != nil {
			s.logger.Warnw("Failed to resume plugin", "plugin", name, "error", err)
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "name", Says: err.Error()}
		}
		s.logger.Infow("Plugin resumed", "plugin", name)

	case "restart":
		pm, err := s.getPluginManager()
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
		record, found, recordErr := s.pluginRecords().Plugin(name)
		if recordErr != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: recordErr.Error()}
		}
		if !found || !record.Enabled {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "name",
				Says: governance.Say("plugin-is-not-enabled-enable-it-in", "name", fmt.Sprintf("%q", name))}
		}
		// Snapshot config for diff detection
		if acc := pm.Accumulator(); acc != nil {
			acc.SnapshotConfig(name, record.Config)
		}
		// Run restart asynchronously — RestartPlugin can block for tens of seconds
		// when ATS queries are queued behind the RustStore mutex.
		// The caller sees banners in make dev output when the restart completes.
		searchPaths := pluginSearchPaths()
		// Mark plugin not-ready so browser requests get 503 during restart
		s.pluginRegistry.Unregister(name)
		// Invalidate mux so it re-creates with the new plugin after restart
		s.pluginMuxes.Delete(name)
		s.pluginMuxInit.Delete(name)
		go func() {
			s.logger.Infow("Restart: restarting plugin", "plugin", name)
			restartCtx := context.Background()
			if err := pm.RestartPlugin(restartCtx, name, searchPaths, s.pluginRegistry, s.services); err != nil {
				s.logger.Warnw("Restarting plugin", "plugin", name, "error", err)
				return
			}
			s.refreshPluginHealth()
		}()

	case "enable":
		pm, err := s.getPluginManager()
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
		if err := s.pluginRecords().EnablePlugin(actorOf(ctx), name, true); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "name", Says: err.Error()}
		}
		// 「[Opus 5.5] One Pulse starts is on from here, and runs once there is work for it.」
		if s.pulseStarts(name) {
			s.RegisterPluginRoutes(name)
			s.pluginRegistry.MarkStopped(name)
			break
		}
		err = pm.EnablePlugin(ctx, name, pluginSearchPaths(), s.pluginRegistry, s.services)
		if err != nil {
			// Said to whoever pressed Enable, and held on the plugin's card.
			s.logger.Errorw("Failed to enable plugin", "plugin", name, "error", err)
			s.pluginRegistry.MarkFailed(name, err.Error())
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
		// Invalidate HTTP mux cache for the newly enabled plugin
		s.pluginMuxes.Delete(name)
		s.pluginMuxInit.Delete(name)
		// Emit banner
		if acc := pm.Accumulator(); acc != nil {
			acc.Emit(name, plugingrpc.BannerBoot)
		}
		// The list reads the last probe. Probed now, so the list asked right
		// after Enable holds this plugin's health, not the probe from before it ran.
		s.refreshPluginHealth()

	case "disable", "archive":
		pm, err := s.getPluginManager()
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
		// Archive is disable that also takes the plugin off the node; either
		// line is written before the plugin stops.
		written := map[string]func() error{
			"disable": func() error { return s.pluginRecords().EnablePlugin(actorOf(ctx), name, false) },
			"archive": func() error { return s.pluginRecords().ArchivePlugin(actorOf(ctx), name) },
		}[action]
		if err := written(); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "name", Says: err.Error()}
		}
		// 「[Sonnet 5.5, Fable 5.2] Its schedules go with it, loaded or not: a plugin that is off has」
		// 「[Sonnet 5.5, Fable 5.2] nothing to run them, and they would fail at every tick.」
		kept := map[string]func(string) error{"disable": pm.PauseSchedules, "archive": pm.DeleteSchedules}[action]
		// 「[Sonnet 5.5, Fable 5.2] Its record says off, so the plugin stops whatever its schedules did:」
		// 「[Sonnet 5.5, Fable 5.2] what they did not do is said once it has.」
		unkept := kept(name)
		if unkept != nil {
			s.logger.Warnw("A plugin was switched off and its schedules were not", "plugin", name, "action", action, "error", unkept)
		}
		if _, loaded := pm.GetPlugin(name); !loaded {
			if unkept != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: unkept.Error()}
			}
			return &protocol.PluginAction{Name: name, State: string(plugin.StateStopped), Action: action}, nil
		}
		// Capture metadata before disabling (plugin will be gone after)
		var disabledVersion string
		var handlerCount, watcherCount int
		if p, ok := s.pluginRegistry.Get(name); ok {
			disabledVersion = p.Metadata().Version
			if proxy, ok := p.(*plugingrpc.ExternalDomainProxy); ok {
				handlerCount = len(proxy.GetHandlerNames())
				watcherCount = len(proxy.GetWatchers())
			}
		}
		err = pm.DisablePlugin(ctx, name, s.pluginRegistry)
		if err != nil {
			s.logger.Warnw("Disabling plugin", "plugin", name, "error", err)
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
		// Clear cached HTTP mux
		s.pluginMuxes.Delete(name)
		s.pluginMuxInit.Delete(name)
		// Emit disabled banner with cleanup summary
		if acc := pm.Accumulator(); acc != nil {
			acc.SetLoading(name, disabledVersion)
			acc.SetHandlers(name, nil, nil, nil, nil)
			status := fmt.Sprintf("stopped, %d handlers, %d watchers removed", handlerCount, watcherCount)
			acc.SetHealth(name, true, status, nil)
			acc.Emit(name, plugingrpc.BannerDisabled)
		}
		if unkept != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-plugin-is-stopped-and", "error", unkept.Error())}
		}

	default:
		return nil, &protocol.Refusal{Why: sigil.Failed,
			Says: governance.Say("unknown-action-expected-pause-resume-restart-enable", "action", fmt.Sprintf("%s", action))}
	}

	// Return updated state
	state, _ := s.pluginRegistry.GetState(name)
	// For async actions, report the transitional state — the actual outcome
	// is observed via banners/health, not this response.
	if action == "restart" {
		state = plugin.StateRestarting
	}
	return &protocol.PluginAction{Name: name, State: string(state), Action: action}, nil
}

// 「[Opus 5.5] socketError is the envelope on the socket: the Error, with the type the」
// 「[Opus 5.5] socket router finds it by.」
type socketError struct{ envelope ErrorEnvelope }

func (s socketError) MarshalJSON() ([]byte, error) {
	return s.envelope.marshalWith(map[string]any{"type": "error"})
}
