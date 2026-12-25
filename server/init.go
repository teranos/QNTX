package server

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/logger"
	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/plugin"
	"github.com/teranos/QNTX/pulse/async"
	"github.com/teranos/QNTX/pulse/schedule"
	"github.com/teranos/QNTX/server/namespaces"
	"github.com/teranos/QNTX/server/statusline"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// serverDependencies holds dependencies created for QNTXServer.
// Available to subsystems via s.deps during Init.
type serverDependencies struct {
	daemon        *async.WorkerPool
	pluginManager pluginManaging
	cfg           *appcfg.Config
}

// NewQNTXServer creates a new QNTX server.
//
// held is the node's universes, as the backend that keeps them says they are.
// It arrives whole and before the subsystems run, because a subsystem that
// serves a universe has to be handed one to serve — a setter called after this
// returns is a setter called after the thing it configures has started.
func NewQNTXServer(db *sql.DB, held *namespaces.Held, dbPath string, verbosity int) (*QNTXServer, error) {
	if db == nil {
		return nil, errors.New("database connection cannot be nil")
	}
	if held == nil || held.ServedUniverse().Store() == nil {
		return nil, errors.New("the node was given no universe to serve")
	}
	if verbosity < 0 || verbosity > 4 {
		return nil, errors.Newf("verbosity must be 0-4, got %d", verbosity)
	}
	// Plugins are added and enabled at runtime, so a node runs with its
	// registry even when nothing is in it yet.
	pluginRegistry := plugin.GetDefaultRegistry()
	if pluginRegistry == nil {
		return nil, errors.New("the node was given no plugin registry")
	}

	cfg, err := appcfg.Load()
	if err != nil {
		return nil, errors.Wrap(err, "the config did not load, so the node does not start")
	}
	port, said := cfg.Port()
	if !said {
		return nil, errors.New("server.port is not said: the node listens on the port am.toml names")
	}
	logPath := cfg.GetLogPath(port)
	serverLogger := createServerLogger(verbosity)

	deps, err := createServerDependencies(db, cfg, serverLogger)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create server dependencies")
	}

	ctx, cancel := context.WithCancel(context.Background())

	// Worker pool with server's context for proper shutdown coordination
	poolConfig := async.DefaultWorkerPoolConfig()
	poolConfig.Workers = deps.cfg.Pulse.Workers
	registry := async.NewHandlerRegistry()
	daemon := async.NewWorkerPoolWithRegistry(ctx, db, deps.cfg, poolConfig, serverLogger, registry, nil)
	says, closesMachines := machineSaysOfNode(serverLogger)
	if cfg.Etcd.Endpoint != "" {
		daemon.AskMachine(machineHoldsJobs(machineName(), says, serverLogger))
	}

	// The schedules of the namespace this node serves, which is what the ticker
	// ticks. A namespace has its schedules the way it has its attestations.
	scheduleStore := held.ServedUniverse().Schedules()
	tickerCfg := schedule.DefaultTickerConfig()
	tickerCfg.Interval = time.Duration(deps.cfg.Pulse.TickerIntervalSeconds) * time.Second

	// Console buffer for browser log forwarding
	consoleBuffer := NewConsoleBuffer(100)
	formatter := NewConsoleFormatter(verbosity)
	consoleBuffer.onNewLog = func(log ConsoleLog) {
		formattedMsg := formatter.FormatMessage(log.Message)
		browserMsg := fmt.Sprintf("[Browser] %s", formattedMsg)
		switch log.Level {
		case "error":
			serverLogger.Errorw(browserMsg, "url", log.URL)
			if log.Stack != "" {
				serverLogger.Debugw("Browser error stack trace", "stack", log.Stack)
			}
		case "warn":
			serverLogger.Warnw(browserMsg, "url", log.URL)
		case "debug":
			serverLogger.Debugw(browserMsg, "url", log.URL)
		default:
			serverLogger.Infow(browserMsg, "url", log.URL)
		}
	}

	bindAddr := deps.cfg.Server.BindAddress
	if err := refusePublicDeploy(bindAddr, deps.cfg.Auth, deps.cfg.Nodes.Primary); err != nil {
		cancel()
		return nil, err
	}
	if err := refuseQuickDevAuth(quickdev, deps.cfg.Auth); err != nil {
		cancel()
		return nil, err
	}

	rl := deps.cfg.Server.RateLimit

	server := &QNTXServer{
		nodeDB: db,
		held:   held,
		// Uptime counts from here rather than from Start, so opening the store
		// is part of it.
		startedAt:      time.Now(),
		dbPath:         dbPath,
		logPath:        logPath,
		deps:           deps,
		store:          deps.cfg.Storage.Backend,
		bindAddress:    bindAddr,
		port:           port,
		daemon:         daemon,
		pluginRegistry: pluginRegistry,
		pluginManager:  deps.pluginManager,
		scheduleStore:  scheduleStore,
		tickerCfg:      tickerCfg,
		clients:        make(map[*Client]bool),
		broadcastReq:   make(chan *broadcastRequest, MaxClientMessageQueueSize*2),
		register:       make(chan *Client),
		unregister:     make(chan *Client),
		logger:         serverLogger,
		consoleBuffer:  consoleBuffer,
		// What built-ins leave on the status row, and the handlers that failed:
		// the node has both from its start, so nothing makes one when it is late.
		news:            statusline.NewNewsLog(),
		askPeers:        statusline.NoPeers,
		handlerFailures: statusline.NewHandlerFailureLog(),
		// GitHub is asked with this node's own token until the auth subsystem
		// says this node is a peer, which asks through its primary.
		ciGitHubGet:    githubGet,
		ciGitHubToken:  githubToken,
		ciGitHubLocate: githubLocate,
		rlAuth:         newRateLimitGroup(rl.AuthRate, rl.AuthBurst),
		rlWS:           newRateLimitGroup(rl.WSRate, rl.WSBurst),
		rlWrite:        newRateLimitGroup(rl.WriteRate, rl.WriteBurst),
		rlRead:         newRateLimitGroup(rl.ReadRate, rl.ReadBurst),
		rlPublic:       newRateLimitGroup(rl.PublicRate, rl.PublicBurst),
		rlStaand:       newRateLimitGroup(rl.StaandRate, rl.StaandBurst),
		rlOpened:       newRateLimitGroup(rl.OpenedRate, rl.OpenedBurst),
		// The node's mail is its mail service's, which starts with the
		// plugin services.
		nodeMailer: notMailing{why: errors.New("the node's mail service has not started: it starts with the plugin services")},
		ctx:        ctx,
		cancel:     cancel,
	}
	// Before anything this process logs is raised: a restart continues the day's cap.
	server.seedIssues()
	server.verbosity.Store(int32(verbosity))
	server.pluginHealthCache.Store(notProbed())
	server.state.Store(int32(ServerStateRunning))
	server.deploys.writesWith(server.deployLine)
	server.closesMachines = closesMachines
	server.pulseRunsPlugins(says)

	// A namespace runs its own steps when it starts, and a namespace opened
	// after the node booted starts on being opened. Named before the default
	// starts below, so every namespace runs the same list in the same order.
	server.held.SetStarting(server.startNamespace)
	server.held.SetStopping(server.stopNamespace)

	// Dedicated read connection for pulse API reads
	openPulseReadDB(server)

	SetDefaultServer(server)

	// Run subsystems in order. Each one's time is measured, so a slow boot
	// names the step that was slow (ADR-024, The floor). One that completes is
	// noise; only one that fails is said.
	bootStart := time.Now()
	for _, entry := range subsystems {
		stepStart := time.Now()
		err := entry.sub.Init(server)
		took := time.Since(stepStart)
		measure.Took(measure.BootSubsystemTook, took, measure.String(measure.AttrSubsystem, entry.sub.Name()))
		if err != nil {
			switch entry.policy {
			case SubsystemFatal:
				cancel()
				return nil, errors.Wrapf(err, "subsystem %s failed", entry.sub.Name())
			case SubsystemWarn:
				serverLogger.Warnw("Subsystem init failed (non-fatal)",
					"subsystem", entry.sub.Name(), "error", err)
			}
		}
	}
	// The node is up; the namespace it serves now runs. One opened later starts
	// as it is opened, which is the first request that reaches it.
	server.startNamespace(server.held.ServedUniverse())

	if booted := time.Since(bootStart); booted > BootBudget {
		serverLogger.Errorw("Boot over budget", "took", booted, "budget", BootBudget)
	}

	return server, nil
}

// createServerLogger creates a named server logger from the global logger.
func createServerLogger(_ int) *zap.SugaredLogger {
	return logger.Logger.Desugar().Named("server").Sugar()
}

// createServerDependencies creates all components needed for QNTXServer initialization.
func createServerDependencies(db *sql.DB, cfg *appcfg.Config, serverLogger *zap.SugaredLogger) (*serverDependencies, error) {
	start := time.Now()

	daemonStart := time.Now()
	daemon := async.NewWorkerPool(db, cfg, async.DefaultWorkerPoolConfig(), serverLogger)
	serverLogger.Debugw("Daemon created", "duration_ms", time.Since(daemonStart).Milliseconds())

	pluginManager := handedManaging()

	serverLogger.Debugw("All dependencies created", "total_duration_ms", time.Since(start).Milliseconds())

	return &serverDependencies{
		daemon:        daemon,
		pluginManager: pluginManager,
		cfg:           cfg,
	}, nil
}

// setupConfigWatcher sets up config file watching with reload callbacks.
func setupConfigWatcher(server *QNTXServer, db *sql.DB, serverLogger *zap.SugaredLogger) {
	configPath := appcfg.ProjectConfigPath()
	if configPath == "" {
		serverLogger.Debugw("No config file found, using defaults (config watching disabled)")
		return
	}

	serverLogger.Debugw(fmt.Sprintf("Using config file: %s", configPath))

	configWatcher, err := appcfg.NewConfigWatcher(configPath)
	if err != nil {
		serverLogger.Warnw("Failed to create config watcher, manual restart required for config changes", "error", err)
		return
	}

	server.configWatcher = configWatcher
	appcfg.SetGlobalWatcher(configWatcher)

	// Who may log in is read from am.toml on every login rather than captured
	// at boot, so striking an account out revokes it and its passkeys now.
	configWatcher.OnReload(func(newCfg *appcfg.Config) error {
		if server.authHandler == nil {
			return nil
		}
		server.authHandler.SetIdentities(newCfg.Auth.RootIdentities, newCfg.Auth.BindingSigners)
		serverLogger.Infow("Identity lists reloaded",
			"root_identities", len(newCfg.Auth.RootIdentities),
			"binding_signers", len(newCfg.Auth.BindingSigners),
		)
		// For the same reason: which providers a node offers is read from
		// am.toml rather than captured at boot, so taking a client out takes
		// that provider off the door now.
		setOperatorClients(server.authHandler, newCfg, serverLogger)
		// And for the same reason again: adding a door to am.toml opens it
		// without a restart. A door that cannot work leaves the node serving
		// exactly what it was serving, and says so.
		sayDoorsOntoNothing(server.held.Known(), newCfg, serverLogger)
		if err := setDoors(server.authHandler, newCfg, serverLogger); err != nil {
			serverLogger.Errorw("Front doors not reloaded, the ones already open are unchanged", "error", err)
		}
		// 「[Opus 5.5] And so auth.grants: a line struck ends that key's grant now, and a」
		// 「[Opus 5.5] list that does not hold leaves the grants held before.」
		if err := server.authHandler.SetGrants(declaredGrants(newCfg), declaredWords(newCfg)); err != nil {
			serverLogger.Errorw("auth.grants not reloaded, the grants held before stand", "error", err)
		} else {
			serverLogger.Infow("auth.grants reloaded", "grants", len(newCfg.Auth.Grants), "words", len(newCfg.Auth.Words))
		}
		// 「[Opus 5.5] A namespace am.toml names since the node started is created now.」
		if err := server.serveDeclaredNamespaces(newCfg); err != nil {
			serverLogger.Errorw("storage.parquet.namespaces not served", "error", err)
		}
		// 「[Opus 5.5] And auth.reach: a line struck takes its reach away now, and a list」
		// 「[Opus 5.5] that does not read leaves what was served before.」
		if declared, err := declaredReach(newCfg); err != nil {
			serverLogger.Errorw("auth.reach not reloaded, the reach served before stands", "error", err)
		} else if err := server.setDeclaredReach(declared); err != nil {
			serverLogger.Errorw("auth.reach reloaded and not served, what the node served before stands", "error", err)
		} else {
			serverLogger.Infow("auth.reach reloaded", "lines", len(declared))
		}
		return nil
	})

	configWatcher.Start()
	serverLogger.Debugw("Config watcher started", "path", configPath)
}
