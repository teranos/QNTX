package qntx

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	sentryotel "github.com/getsentry/sentry-go/otel"
	"github.com/spf13/cobra"
	"github.com/teranos/QNTX/cmd/qntx/commands"
	"github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/logger"
	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/internal/otlp"
	"github.com/teranos/QNTX/internal/sacred"
	"github.com/teranos/QNTX/internal/version"
	"github.com/teranos/QNTX/plugin"
	"github.com/teranos/QNTX/plugin/grpc"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/pulse/async"
	"github.com/teranos/QNTX/server"
	errors "github.com/teranos/sacred-error"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

var rootCmd = &cobra.Command{
	Use:   "qntx",
	Short: "QNTX - Attestation system and core infrastructure",
	Long: `QNTX - Attestation-based knowledge management and infrastructure.

QNTX provides core attestation system functionality, configuration management,
and infrastructure tools for building knowledge-backed applications.

Examples:
  qntx server              # Run the node
  qntx am show             # Show current configuration
  qntx db stats            # Show database statistics`,
	RunE: func(cmd *cobra.Command, args []string) error {
		// No subcommand: try Tauri desktop app first, fall back to server
		if tauriPath := findTauriBinary(); tauriPath != "" {
			proc := exec.Command(tauriPath)
			proc.Stdout = os.Stdout
			proc.Stderr = os.Stderr
			return proc.Run()
		}
		// No Tauri binary found — start the server directly
		return commands.ServerCmd.RunE(cmd, args)
	},
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		// Logger is already initialized in init() with file output.
		// Re-initializing here would overwrite the file-enabled logger
		// with a console-only logger, breaking server file logging.
		// Only initialize for commands that somehow run before init().
		if cmd.Name() == "show" {
			return nil
		}
		// Theme reload (Initialize already ran in init())
		return nil
	},
}

func init() {
	// Initialize logger early for plugin loading
	// Use human-readable output for better UX
	if err := logger.Initialize(false); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: Failed to initialize logger: %v\n", err)
	}

	// Add file output to the global logger before plugin loading starts.
	// This makes plugin-loader logs visible in the structured log file.
	if cfg, err := config.Load(); err == nil {
		// The file log is named by the port the node listens on; a config that
		// says no port names no file, and nothing is written to one.
		if port, said := cfg.Port(); said {
			logPath := cfg.GetLogPath(port)
			if err := logger.AddFileOutput(logPath); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: Failed to add file output to logger: %v\n", err)
			}
		}

		// Sentry goes on last, so plugin loading is already in the stream it
		// ships. Failing to reach Sentry is not a reason for a node not to run;
		// it is a reason to say so on the terminal that can still be read.
		// No sentry.dsn is no Sentry.
		var opt logger.SentryOptions
		if cfg.Said("sentry.dsn") {
			var err error
			opt, err = sentryOptions(cfg)
			if err == nil {
				err = logger.AddSentryOutput(opt)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "Warning: Failed to start Sentry log shipping: %v\n", err)
			}
		}

		// "THE LANGUAGE OF OBSERVABILITY NEEDS TO BE OTEL"
		// 「[Opus 5.5] Logs leave over OTLP when the environment names where, beside Sentry.」
		logsOut, logsErr := otlp.StartLogs(context.Background(), version.VersionTag)
		if logsErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: Failed to start OTLP log export: %v\n", logsErr)
		}
		logger.AddOTLPOutput(logsOut)

		// After every output is on, so one count decides for all of them.
		logger.CollectRepeats()
		if endpoint, said := otlp.LogsSaid(); said && otlp.LogsRunning() {
			logger.Infow("Shipping logs over OTLP", "endpoint", endpoint, "release", version.VersionTag)
		}

		// The numbers ride the same client. Started unconditionally: with no
		// client the meter is a no-op, and a call site that has to ask whether
		// metrics are on is a call site that will one day ask wrong.
		measure.Start()

		// 「[Fable 5.1] Spans leave over OTLP when the environment names where」
		// 「[Fable 5.1] (internal/otlp). Like Sentry, failing to start it is said on the」
		// 「[Fable 5.1] terminal and is not a reason for a node not to run.」
		// Spans go to Sentry too when it traces: sentry-go's own span processor.
		// 「[Sonnet 5.5, Opus 5.5] Not when the endpoint OTLP ships to is Sentry's own: then every span」
		// 「[Sonnet 5.5, Opus 5.5] reached Sentry twice, once over OTLP and once by its processor, under」
		// 「[Sonnet 5.5, Opus 5.5] two names ("Where is all of our spans usage going towards?").」
		// "just make it so we also keep spans for some time in qntx"
		// 「[Opus 5.5] The node keeps its own spans whatever else they go to, so a node with no」
		// 「[Opus 5.5] endpoint and no Sentry has spans too (internal/otlp/kept.go).」
		toSentry := []sdktrace.SpanProcessor{otlp.Keeping()}
		if logger.SentryRunning() && opt.TracesSampleRate > 0 && !otlp.SaidIsSentry() {
			toSentry = append(toSentry, sentryotel.NewSentrySpanProcessor())
		}
		// 「[Sonnet 5.5, Opus 5.5] What ended routine, a poll or a job that went as it always does, is not sent.」
		otlp.DropRoutine(server.RoutineSpan)
		exported := otlp.Start(context.Background(), version.VersionTag, toSentry...)
		if exported != nil {
			fmt.Fprintf(os.Stderr, "Warning: Failed to start OTLP span export: %v\n", exported)
		}
		if endpoint, said := otlp.Said(); otlp.Running() && said && exported == nil {
			logger.Infow("Shipping spans over OTLP", "endpoint", endpoint, "release", version.VersionTag)
		}
		if len(toSentry) > 1 && otlp.Running() {
			logger.Infow("Shipping spans to Sentry", "traces_sample_rate", opt.TracesSampleRate)
		}
		// 「[Opus 5.5] The numbers measure takes leave over OTLP as well, when the environment names where.」
		if err := otlp.StartMetrics(context.Background(), version.VersionTag); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: Failed to start OTLP metric export: %v\n", err)
		}
		if endpoint, _ := otlp.MetricsSaid(); otlp.MetricsRunning() {
			logger.Infow("Shipping metrics over OTLP", "endpoint", endpoint, "release", version.VersionTag)
		}

		if logger.SentryRunning() {
			// Logs and numbers leaving the machine is a thing the operator gets
			// told, on the first line, rather than something they find out
			// from a bill.
			logger.Infow("Shipping logs and metrics to Sentry",
				"environment", opt.Environment,
				"release", opt.Release,
				"min_level", opt.MinLevel.String(),
				"traces_sample_rate", opt.TracesSampleRate)
		}
	}

	// Initialize domain plugin registry
	initializePluginRegistry()

	// Add global flags
	rootCmd.PersistentFlags().CountP("verbose", "v", "Increase output verbosity (repeat for more detail: -v, -vv, -vvv)")

	// Add commands
	rootCmd.AddCommand(commands.AmCmd)
	// CodeCmd now provided by code domain plugin
	rootCmd.AddCommand(commands.DbCmd)
	rootCmd.AddCommand(commands.ElementCmd)
	rootCmd.AddCommand(commands.GitCmd)
	rootCmd.AddCommand(commands.HandlerCmd)
	rootCmd.AddCommand(commands.PulseCmd)
	rootCmd.AddCommand(commands.ServerCmd)
	rootCmd.AddCommand(commands.SignCmd)
	rootCmd.AddCommand(commands.VersionCmd)
}

// initializePluginRegistry sets up the domain plugin registry with async plugin discovery
// Returns immediately after pre-registering plugins, loads them in background
func initializePluginRegistry() {
	// Initialize logger for plugin loading
	pluginLogger := logger.Logger.Named("plugin-loader")

	// Create registry with QNTX version and logger
	registry := plugin.NewRegistry(version.VersionTag, pluginLogger)
	plugin.SetDefaultRegistry(registry)

	// Load configuration to determine which plugins to load
	cfg, err := config.Load()
	if err != nil {
		// The node boots without plugins, and says why to whoever asks for one.
		server.RunWithoutPluginManager(errors.Wrap(err, "the configuration did not load, so the node runs no plugin manager"))
		return
	}

	// A plugin's pid file and log are the node's, named by the port it listens on.
	port, said := cfg.Port()
	if !said {
		server.RunWithoutPluginManager(errors.New("server.port is not said, so the node runs no plugin manager: its plugins are named by the port it listens on"))
		return
	}

	// Always create a plugin manager: the plugin element enables plugins at runtime
	manager := grpc.NewPluginManager(pluginLogger, logger.Logger, cfg.Plugin.Runtime.TypeScriptRuntime)
	manager.SetAccumulator(grpc.NewPluginAccumulator(pluginLogger))
	if home, err := os.UserHomeDir(); err == nil {
		manager.SetPidFile(filepath.Join(home, ".qntx"), port)
	}
	logPath := cfg.GetLogPath(port)
	manager.SetLogDir(filepath.Dir(logPath))
	grpc.SetDefaultPluginManager(manager)
	server.HandPluginManager(manager)

	// Plugin loading is deferred until the server signals it's ready.
	// The server calls onReady after migrations, routes, and HTTP listener
	// are all set up, and its store, which holds the plugin records, is open.
	commands.DeferredPluginInit = func() {
		loadPluginsAsync(cfg, pluginLogger, registry)
	}
}

// loadPluginsAsync performs async plugin loading without blocking server startup
func loadPluginsAsync(cfg *config.Config, pluginLogger *zap.SugaredLogger, registry *plugin.Registry) {
	defaultServer := server.GetDefaultServer()
	if defaultServer == nil {
		pluginLogger.Errorw("No server holds the plugin records; no plugin is loaded")
		return
	}
	records := defaultServer.PluginRecords()
	known, err := records.Plugins()
	if err != nil {
		pluginLogger.Errorw("The plugin records were not read; no plugin is loaded", "error", err)
		return
	}

	enabledNames := preRegisterEnabled(known, registry, defaultServer, pluginLogger)

	manager := grpc.GetDefaultPluginManager()
	grpc.ConfigureWebSocketFromConfig(manager, cfg)

	// Load plugins into the existing manager (created in initializePluginRegistry).
	ctx, cancel := context.WithTimeout(context.Background(), pluginLoadTimeout)
	defer cancel()

	if err := grpc.LoadPluginsFromRecords(ctx, manager, records, cfg, pluginLogger); err != nil {
		pluginLogger.Errorw("Failed to load plugins from their records", "error", err)
		return
	}

	loadedPlugins := manager.TakeAtBoot()
	acc := manager.Accumulator()
	registeredNames := registerLoaded(loadedPlugins, registry, acc, pluginLogger)
	markNeverLoaded(manager, registry, enabledNames, registeredNames)

	pluginLogger.Debug("Plugin loading complete")

	initializeLoaded(defaultServer, manager, registry, loadedPlugins, acc, pluginLogger)

	// Start health polling — detect plugin crashes and restart automatically
	if defaultServer != nil && defaultServer.GetServices() != nil {
		manager.Up(registry, defaultServer.GetServices())
		manager.StartHealthPolling(registry, defaultServer.GetServices())
	}

	// A plugin's new build is taken from the runner the moment it lands (ADR-043).
	defaultServer.StartRunner()
}

// preRegisterEnabled pre-registers enabled plugins and answers their routes, so
// a request that arrives while they load is told so. It returns their names.
func preRegisterEnabled(known []grpc.PluginRecord, registry *plugin.Registry, defaultServer *server.QNTXServer, pluginLogger *zap.SugaredLogger) []string {
	var enabledNames []string
	for _, record := range known {
		// 「[Opus 5.5] One Pulse starts is stopped until there is work for it.」
		if record.Enabled && grpc.GetDefaultPluginManager().PulseStarts(record.Name) {
			registry.MarkStopped(record.Name)
			defaultServer.RegisterPluginRoutes(record.Name)
			continue
		}
		if record.Enabled {
			enabledNames = append(enabledNames, record.Name)
			registry.PreRegister(record.Name)
			defaultServer.RegisterPluginRoutes(record.Name)
		}
	}
	pluginLogger.Debugf("Pre-registered %d plugins, loading in background", len(enabledNames))
	return enabledNames
}

// registerLoaded registers loaded plugins with the registry and returns the
// names that registered.
func registerLoaded(loadedPlugins []plugin.DomainPlugin, registry *plugin.Registry, acc *grpc.PluginAccumulator, pluginLogger *zap.SugaredLogger) map[string]bool {
	pluginLogger.Debugf("Registering %d loaded plugins with registry", len(loadedPlugins))
	registeredNames := make(map[string]bool)
	for i, p := range loadedPlugins {
		meta := p.Metadata()
		pluginLogger.Debugf("[%d/%d] Attempting to register '%s' plugin", i+1, len(loadedPlugins), meta.Name)
		acc.SetLoading(meta.Name, meta.Version)
		if err := registry.Register(p); err != nil {
			pluginLogger.Errorf("Failed to register '%s' plugin v%s: %s (skipping)",
				meta.Name, meta.Version, err.Error())
			failPlugin(registry, acc, meta.Name, err.Error())
			continue
		}
		// Mark plugin as running since gRPC connection is already established
		registry.MarkReady(meta.Name)
		registeredNames[meta.Name] = true
		pluginLogger.Debugf("Registered '%s' plugin v%s - %s",
			meta.Name, meta.Version, meta.Description)
	}
	return registeredNames
}

// markNeverLoaded marks any pre-registered plugins that never loaded as failed, with the real error
func markNeverLoaded(manager *grpc.PluginManager, registry *plugin.Registry, enabledNames []string, registeredNames map[string]bool) {
	failedErrors := manager.GetFailedPlugins()
	for _, name := range enabledNames {
		if registeredNames[name] {
			continue
		}
		if state, ok := registry.GetState(name); ok && state == plugin.StateLoading {
			reason := failedErrors[name]
			if reason == "" {
				reason = "plugin failed to load (check server logs for details)"
			}
			registry.MarkFailed(name, reason)
		}
	}
}

// failPlugin marks a plugin failed in the registry and says so on its banner.
func failPlugin(registry *plugin.Registry, acc *grpc.PluginAccumulator, name, why string) {
	registry.MarkFailed(name, why)
	acc.SetFailed(name, why)
	acc.Emit(name, grpc.BannerBoot)
}

// pluginInit is what initializing one plugin reaches for.
type pluginInit struct {
	srv             *server.QNTXServer
	registry        *plugin.Registry
	acc             *grpc.PluginAccumulator
	sm              *grpc.ServicesManager
	services        plugin.ServiceRegistry
	handlerRegistry *async.HandlerRegistry
	db              *sql.DB
	logger          *zap.SugaredLogger
}

// initializeLoaded initializes all loaded plugins now that they're registered.
// CRITICAL: This must happen HERE (not in server/init.go) because plugins load
// asynchronously and the server starts before plugin loading completes.
func initializeLoaded(defaultServer *server.QNTXServer, manager *grpc.PluginManager, registry *plugin.Registry, loadedPlugins []plugin.DomainPlugin, acc *grpc.PluginAccumulator, pluginLogger *zap.SugaredLogger) {
	if defaultServer.GetServices() == nil {
		pluginLogger.Debugw("Cannot initialize plugins - server or services not available yet, will retry")
		sacred.Go("plugin.retrySetup.noServer", func() {
			retryPluginSetup(loadedPlugins, registry, pluginLogger, acc)
		})
		return
	}
	services := defaultServer.GetServices()
	sm := defaultServer.GetServicesManager()

	wireRestartHooks(defaultServer, pluginLogger)

	// Capture Pulse resources before init loop so goroutines can register handlers.
	daemon := defaultServer.GetDaemon()
	var handlerRegistry *async.HandlerRegistry
	var db *sql.DB
	if daemon != nil {
		handlerRegistry = daemon.Registry()
		db = defaultServer.GetDB()
		manager.SetPulseResources(db, handlerRegistry)
	}

	env := pluginInit{
		srv:             defaultServer,
		registry:        registry,
		acc:             acc,
		sm:              sm,
		services:        services,
		handlerRegistry: handlerRegistry,
		db:              db,
		logger:          pluginLogger,
	}

	// Initialize all plugins concurrently — each plugin gets its own goroutine.
	// Each goroutine handles its own post-init work (providers, handlers, banner).
	pluginLogger.Debugw("Initializing plugins concurrently", "count", len(loadedPlugins))
	var initWg sync.WaitGroup
	for _, p := range loadedPlugins {
		// Every goroutine here reaches a plugin's own Initialize. A panic
		// in one used to end the node before it had finished starting.
		sacred.GoTracked(&initWg, "plugin.initialize "+p.Metadata().Name, func() {
			env.initializeOne(p)
		})
	}
	initWg.Wait()

	// Reload watcher engine — plugins may have registered watchers during Initialize
	if err := defaultServer.ReloadWatchers(); err != nil {
		pluginLogger.Errorw("Failed to reload watchers after plugin init", "error", err)
	}

	// A restart stops the build the node was running; this starts it again.
	defaultServer.BuildMoved()
	// A build installed from a run's artifact before its roots were kept loads from what the deploy collects.
	sacred.Go("plugin.artifact.roots", defaultServer.KeepRunsAlive)

	if daemon == nil {
		pluginLogger.Warnw("Cannot register handlers - the node's Pulse pool is not up yet, will retry")
		sacred.Go("plugin.retrySetup.noDaemon", func() {
			retryPluginSetup(loadedPlugins, registry, pluginLogger, acc)
		})
	} else {
		pluginLogger.Debugw("Plugin init complete")
	}
}

// wireRestartHooks wires watcher reload so plugin-declared watchers are loaded
// into the engine, and the re-wiring a restarted plugin needs.
func wireRestartHooks(defaultServer *server.QNTXServer, pluginLogger *zap.SugaredLogger) {
	pm := grpc.GetDefaultPluginManager()
	if pm == nil {
		return
	}
	pm.SetOnWatchersSetup(func() {
		if err := defaultServer.ReloadWatchers(); err != nil {
			pluginLogger.Errorw("Plugin watchers are not live; they will not fire until QNTX restarts", "error", err)
		}
	})
	pm.SetOnPluginRestarted(func(name string) {
		defaultServer.InvalidatePluginMux(name)
		defaultServer.RegisterPluginMux(name)
		// "i want runtime restarts to register new ones though"
		defaultServer.ServePluginSigils()
	})
	pm.SetOnEmbeddingProviderReady(func(name string, client protocol.EmbeddingServiceClient) {
		defaultServer.SetupPluginEmbeddingService(client)
		pluginLogger.Debugw("Re-wired embedding provider after restart", "plugin", name)
	})
	pm.SetOnVectorSearchProviderReady(func(name string) {
		defaultServer.VectorSearchProvided()
		pluginLogger.Debugw("Offered the kept embeddings to the vector search provider after restart", "plugin", name)
	})
	pm.SetOnPythonProviderReady(func(name string, client protocol.PythonServiceClient) {
		defaultServer.AddPythonProvider(client)
		pluginLogger.Debugw("Registered Python provider after restart", "plugin", name)
	})
}

// initializeOne runs one plugin's Initialize and the post-init work (providers, handlers, banner).
// If Initialize doesn't respond within 30s, HTTP routes are pre-registered and
// a partial banner is emitted; Initialize continues in the background.
func (e pluginInit) initializeOne(p plugin.DomainPlugin) {
	const initTimeout = 30 * time.Second
	meta := p.Metadata()

	initCtx, cancel := context.WithTimeout(context.Background(), grpc.InitializeAtBoot)
	initDone := make(chan error, 1)
	// Recovered, not just logged: a panic that only logged would
	// leave initDone unsent and everything waiting on it waiting
	// forever. As an error it takes the failure path that already
	// exists below.
	sacred.Go("plugin.Initialize "+meta.Name, func() {
		initDone <- func() (err error) {
			defer sacred.Recovered("plugin.Initialize "+meta.Name, &err)
			return p.Initialize(initCtx, e.services)
		}()
	})

	// Each branch owns initCtx: the fast path cancels here, the slow
	// path hands ownership to the background goroutine.
	var initErr error
	select {
	case initErr = <-initDone:
		cancel()

	case <-time.After(initTimeout):
		e.logger.Warnw("Initialize not responding, continuing startup",
			"plugin", meta.Name, "timeout", initTimeout)

		// Pre-register HTTP proxy routes so the plugin is reachable now
		e.srv.RegisterPluginMux(meta.Name)

		// Emit partial banner so the UI shows something
		e.acc.SetHealth(meta.Name, false, "initializing (waiting for gRPC response)", nil)
		e.acc.Emit(meta.Name, grpc.BannerBoot)

		// Continue waiting in background — complete setup when Initialize returns
		sacred.Go("plugin.initializeSlowly "+meta.Name, func() {
			defer cancel()
			e.finishSlowInit(p, meta, <-initDone)
		})
		return
	}

	if initErr != nil {
		e.logger.Errorw("Failed to initialize plugin",
			"plugin", meta.Name, "version", meta.Version, "error", initErr)
		failPlugin(e.registry, e.acc, meta.Name, initErr.Error())
		return
	}

	e.registry.MarkReady(meta.Name)
	e.logger.Debugw("Initialized plugin", "plugin", meta.Name, "version", meta.Version)
	if err := registerPluginProviders(p, meta, e.sm, e.srv, e.logger, e.acc); err != nil {
		failPlugin(e.registry, e.acc, meta.Name, err.Error())
		return
	}
	registerPluginHandlers(p, meta, e.handlerRegistry, e.db, e.sm, e.logger, e.acc)
}

// finishSlowInit completes setup for a plugin whose Initialize returned after the timeout.
func (e pluginInit) finishSlowInit(p plugin.DomainPlugin, meta plugin.Metadata, bgErr error) {
	if bgErr != nil {
		e.logger.Errorw("Background Initialize failed",
			"plugin", meta.Name, "version", meta.Version, "error", bgErr)
		failPlugin(e.registry, e.acc, meta.Name, bgErr.Error())
		if pm := grpc.GetDefaultPluginManager(); pm != nil {
			pm.EmitLifecycle(meta.Name, meta.Version, "failed", nil)
		}
		return
	}
	e.logger.Infow("Background Initialize completed",
		"plugin", meta.Name, "version", meta.Version)
	e.registry.MarkReady(meta.Name)
	if err := registerPluginProviders(p, meta, e.sm, e.srv, e.logger, e.acc); err != nil {
		failPlugin(e.registry, e.acc, meta.Name, err.Error())
		return
	}
	registerPluginHandlers(p, meta, e.handlerRegistry, e.db, e.sm, e.logger, e.acc)
	if err := e.srv.ReloadWatchers(); err != nil {
		e.logger.Warnw("Failed to reload watchers after background init",
			"plugin", meta.Name, "error", err)
	}
}

// pluginLoadTimeout bounds launching every enabled plugin from its build on disk.
const pluginLoadTimeout = 2 * time.Minute

// registerPluginProviders registers provider services (LLM, VectorSearch, Search, Embedding)
// for a plugin that has successfully completed Initialize. A provider whose
// router the node runs without is refused, and the plugin with it.
func registerPluginProviders(p plugin.DomainPlugin, meta plugin.Metadata, sm *grpc.ServicesManager, srv *server.QNTXServer, logger *zap.SugaredLogger, acc *grpc.PluginAccumulator) error {
	var roles []string
	if proxy, ok := p.(*grpc.ExternalDomainProxy); ok && sm != nil {
		if proxy.IsLLMProvider() {
			roles = append(roles, "llm-provider")
			llmRouter, err := sm.GetLLMRouter()
			if err != nil {
				return errors.Wrapf(err, "LLM provider %s is not joined", meta.Name)
			}
			llmRouter.RegisterProvider(meta.Name, proxy.LLMServiceClient())
			logger.Debugw("Registered LLM provider", "plugin", meta.Name)
		}
		if proxy.IsVectorSearchProvider() {
			roles = append(roles, "vector-search-provider")
			if vsRouter := sm.GetVectorSearchRouter(); vsRouter != nil {
				vsRouter.SetService(proxy.VectorSearchServiceClient())
				logger.Debugw("Registered VectorSearch provider", "plugin", meta.Name)
				srv.VectorSearchProvided()
			}
		}
		if proxy.IsSearchProvider() {
			roles = append(roles, "search-provider")
			searchRouter, err := sm.GetSearchRouter()
			if err != nil {
				return errors.Wrapf(err, "search provider %s is not joined", meta.Name)
			}
			searchRouter.RegisterProvider(meta.Name, proxy.SearchServiceClient())
			logger.Debugw("Registered Search provider", "plugin", meta.Name)
		}
		if proxy.IsEmbeddingProvider() {
			roles = append(roles, "embedding-provider")
			srv.SetupPluginEmbeddingService(proxy.EmbeddingServiceClient())
			logger.Debugw("Registered embedding provider", "plugin", meta.Name)
		}
		if proxy.IsPythonProvider() {
			roles = append(roles, "python-provider")
			srv.AddPythonProvider(proxy.PythonServiceClient())
			logger.Debugw("Registered Python provider", "plugin", meta.Name)
		}
	}
	acc.SetRoles(meta.Name, roles)

	// Its sigils arrived with Initialize, after the node opened.
	srv.ServePluginSigils()
	return nil
}

// registerPluginHandlers registers Pulse async handlers/schedules and emits the plugin banner.
func registerPluginHandlers(p plugin.DomainPlugin, meta plugin.Metadata, handlerRegistry *async.HandlerRegistry, db *sql.DB, sm *grpc.ServicesManager, logger *zap.SugaredLogger, acc *grpc.PluginAccumulator) {
	externalPlugin, ok := p.(*grpc.ExternalDomainProxy)
	if !ok {
		return
	}
	if handlerRegistry != nil {
		for _, handlerName := range externalPlugin.GetHandlerNames() {
			logger.Debugw("Registering plugin async handler",
				"plugin", meta.Name, "handler", handlerName,
				"registry_key", grpc.PluginHandlerName(meta.Name, handlerName))
			proxyHandler := grpc.NewPluginProxyHandler(meta.Name, handlerName, externalPlugin, db, logger, sm.OpenRunFor)
			handlerRegistry.Register(proxyHandler)
		}
	}

	// Unconditional. A plugin declaring no schedules is declaring that what it
	// used to schedule is withdrawn, which only the pruning inside can do.
	if err := grpc.SetupPluginSchedules(db, meta.Name, externalPlugin.GetSchedules(), logger); err != nil {
		logger.Errorw("Failed to setup plugin schedules",
			"plugin", meta.Name, "error", err)
	}

	routeStrs := externalPlugin.SigilRoutes()

	acc.SetHandlers(meta.Name, externalPlugin.GetHandlerNames(), grpc.ScheduleNames(externalPlugin.GetSchedules()), grpc.WatcherNames(externalPlugin.GetWatchers()), grpc.UnfilteredWatcherNames(externalPlugin.GetWatchers()))
	if len(routeStrs) > 0 {
		acc.SetHTTPRoutes(meta.Name, routeStrs)
	}
	healthCtx, hCancel := context.WithTimeout(context.Background(), 5*time.Second)
	health := externalPlugin.Health(healthCtx)
	hCancel()
	details := make(map[string]string)
	for k, v := range health.Details {
		if s, ok := v.(string); ok {
			details[k] = s
		}
	}
	acc.SetHealth(meta.Name, health.Healthy, health.Message, details)
	acc.Emit(meta.Name, grpc.BannerBoot)

	if pm := grpc.GetDefaultPluginManager(); pm != nil {
		pm.EmitLifecycle(meta.Name, meta.Version, "started", routeStrs)
	}
}

// retryPluginSetup waits for server infrastructure to be ready, then initializes plugins.
// Same inline init+register pattern as the primary path — no separate passes.
func retryPluginSetup(plugins []plugin.DomainPlugin, pluginRegistry *plugin.Registry, logger *zap.SugaredLogger, acc *grpc.PluginAccumulator) {
	for i := 0; i < 30; i++ {
		time.Sleep(1 * time.Second)

		defaultServer := server.GetDefaultServer()
		if defaultServer == nil {
			logger.Debugw("Waiting for server", "attempt", i+1, "blocked_by", "server not started")
			continue
		}

		services := defaultServer.GetServices()
		if services == nil {
			logger.Debugw("Waiting for server", "attempt", i+1, "blocked_by", "services not ready")
			continue
		}

		daemon := defaultServer.GetDaemon()
		if daemon == nil {
			logger.Debugw("Waiting for server", "attempt", i+1, "blocked_by", "daemon not ready")
			continue
		}

		sm := defaultServer.GetServicesManager()
		handlerRegistry := daemon.Registry()
		db := defaultServer.GetDB()

		// Initialize all plugins concurrently
		logger.Debugw("Server ready, initializing plugins concurrently", "count", len(plugins))
		var retryWg sync.WaitGroup
		for _, p := range plugins {
			sacred.GoTracked(&retryWg, "plugin.retryInitialize "+p.Metadata().Name, func() {
				meta := p.Metadata()
				acc.SetLoading(meta.Name, meta.Version)
				initCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				if err := p.Initialize(initCtx, services); err != nil {
					logger.Errorw("Failed to initialize plugin",
						"plugin", meta.Name, "version", meta.Version, "error", err)
					failPlugin(pluginRegistry, acc, meta.Name, err.Error())
					return
				}
				pluginRegistry.MarkReady(meta.Name)
				logger.Debugw("Initialized plugin", "plugin", meta.Name, "version", meta.Version)
				if err := registerPluginProviders(p, meta, sm, defaultServer, logger, acc); err != nil {
					failPlugin(pluginRegistry, acc, meta.Name, err.Error())
					return
				}
				registerPluginHandlers(p, meta, handlerRegistry, db, sm, logger, acc)
			})
		}
		retryWg.Wait()

		if err := defaultServer.ReloadWatchers(); err != nil {
			logger.Errorw("Failed to reload watchers after plugin init", "error", err)
		}

		logger.Debugw("Plugin setup complete")
		return
	}

	defaultServer := server.GetDefaultServer()
	blocked := "server not started"
	if defaultServer != nil {
		if defaultServer.GetServices() == nil {
			blocked = "services not ready"
		} else if defaultServer.GetDaemon() == nil {
			blocked = "daemon not ready"
		}
	}
	logger.Errorw("Gave up waiting for server after 30 seconds", "blocked_by", blocked)
}

// findTauriBinary looks for the QNTX Tauri desktop binary.
// Checks: next to this binary, PATH, and platform-specific app locations.
func findTauriBinary() string {
	// Check next to the current executable
	if self, err := os.Executable(); err == nil {
		dir := filepath.Dir(self)
		candidates := tauriCandidates(dir)
		for _, c := range candidates {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}

	// Check PATH
	if p, err := exec.LookPath(tauriBinaryName()); err == nil {
		return p
	}

	// Platform-specific app locations
	for _, c := range platformTauriPaths() {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}

	return ""
}

// sentryOptions turns the [sentry] section into what the logger needs. The
// release is the build, taken from the same place `qntx version` reads, so an
// issue in Sentry names the commit that produced it.
func sentryOptions(cfg *config.Config) (logger.SentryOptions, error) {
	if err := cfg.RefuseUnsaid("sentry.dsn is said, and Sentry ships as am.toml says or not at all",
		"sentry.min_level", "sentry.flush_seconds", "sentry.debug"); err != nil {
		return logger.SentryOptions{}, err
	}
	level, err := zapcore.ParseLevel(cfg.Sentry.MinLevel)
	if err != nil {
		return logger.SentryOptions{}, errors.Wrapf(err, "sentry.min_level %q is not a level", cfg.Sentry.MinLevel)
	}

	return logger.SentryOptions{
		DSN:         cfg.Sentry.DSN,
		Environment: cfg.Sentry.Environment,
		// The tag describes the build whole — the release, how far past it,
		// and the commit — so appending the hash would say the commit twice.
		Release:          version.VersionTag,
		ServerName:       cfg.Sentry.ServerName,
		MinLevel:         level,
		Debug:            cfg.Sentry.Debug,
		FlushTimeout:     time.Duration(cfg.Sentry.FlushSeconds) * time.Second,
		TracesSampleRate: cfg.Sentry.TracesSampleRate,
		Projects:         cfg.Sentry.Projects,
	}, nil
}

// Main runs qntx: the command tree, with the node, the plugins and the
// subsystems linked into this binary. A second main links a subsystem in and
// calls this (ADR-056): cmd/qntx/main.go is one line of it, and so is theirs.
func Main() {
	if err := rootCmd.Execute(); err != nil {
		logger.Errorw("Fatal error", "error", err)
		// The error that ended the process is the one worth shipping,
		// and os.Exit runs no defers. Drain before leaving.
		flushSpans()
		logger.FlushSentry()
		os.Exit(1)
	}
	flushSpans()
	logger.FlushSentry()
}

// 「[Fable 5.1] flushSpans sends the spans the OTLP batch still holds before the」
// 「[Fable 5.1] process ends, and says so on the terminal when they did not leave.」
func flushSpans() {
	if err := otlp.Flush(); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: %v\n", err)
	}
}
