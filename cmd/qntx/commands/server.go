package commands

import (
	"context"
	"github.com/teranos/QNTX/internal/sqlclose"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"runtime/pprof"
	"syscall"
	"time"

	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/so/actions/prompt"
	"github.com/teranos/QNTX/ats/storage"
	elementstorage "github.com/teranos/QNTX/element/storage"
	"github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/logger"
	"github.com/teranos/QNTX/pulse/schedule"
	"github.com/teranos/QNTX/server"
	"github.com/teranos/QNTX/server/namespaces"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// ServerCmd starts the QNTX web server
var ServerCmd = &cobra.Command{
	Use:     "server",
	Aliases: []string{"serve"},
	Short:   "Run the QNTX node",
	Long:    `Run the QNTX node: its HTTP and WebSocket API, its plugins, and Pulse, its job queue and scheduler, all in this one process.`,
	RunE:    runServer,
}

var (
	serverTestMode  bool
	serverNoBrowser bool
	serverDevMode   bool
	serverDBPath    string
)

// DeferredPluginInit is set by main's init() to hold the plugin initialization
// function. The server fires this via onReady after it's fully started.
var DeferredPluginInit func()

func init() {
	// Server command flags
	ServerCmd.Flags().BoolVar(&serverTestMode, "test-mode", false, "Run with test database")
	ServerCmd.Flags().BoolVar(&serverNoBrowser, "no-browser", true, "Disable automatic browser opening")
	ServerCmd.Flags().BoolVar(&serverDevMode, "dev", false, "Enable development mode")
	ServerCmd.Flags().StringVar(&serverDBPath, "db-path", "", "Custom database path (overrides config)")
}

func runServer(cmd *cobra.Command, args []string) (err error) {
	// Bootstrap logger for pre-server startup logging. A server that cannot
	// build its logger would run mute; refusing to start says so instead.
	zapCfg := zap.NewDevelopmentConfig()
	zapCfg.EncoderConfig.EncodeLevel = zapcore.CapitalColorLevelEncoder
	zapLog, err := zapCfg.Build()
	if err != nil {
		return errors.Wrap(err, "failed to build the bootstrap logger")
	}
	bootLog := zapLog.Sugar()
	// No Sync defer: the sink is stderr, which needs no flush — Sync on a
	// terminal answers ENOTTY, an error that means nothing here.

	// GetCount fails only for a flag that does not exist — a broken registration.
	verbosity, err := cmd.Flags().GetCount("verbose")
	if err != nil {
		return errors.Wrap(err, "the verbose flag is not registered as a count")
	}
	if verbosity == 0 {
		verbosity = 1
	}

	// Determine database path - priority: --db-path flag > --test-mode > DB_PATH env > config
	var dbPath string
	if serverDBPath != "" {
		dbPath = serverDBPath
	} else if serverTestMode {
		dbPath = "tmp/test-qntx.db"
	}
	// If dbPath still empty, openDatabase will use config.GetDatabasePath()

	// 「[Opus 5.6] Set dev mode early: what opens after this asks for it.」
	if serverDevMode {
		config.SetDevMode()
	}

	// Open and migrate database
	dbStart := time.Now()
	database, atsStore, dbPath, rustStore, err := openDatabase(dbPath)
	if err != nil {
		return errors.Wrap(err, "failed to open database")
	}
	defer func() { err = sqlclose.With(err, database.Close(), "the server database") }()
	bootLog.Infow("openDatabase complete", "took", time.Since(dbStart))

	// A config that does not load is not served from as if it said nothing.
	cfg, err := config.Load()
	if err != nil {
		return errors.Wrap(err, "the config did not load, so the node does not start")
	}
	if err := cfg.Validate(); err != nil {
		return errors.Wrap(err, "the config does not hold, so the node does not start")
	}
	if err := server.RefuseUnsaid(cfg); err != nil {
		return err
	}
	serverPort, said := cfg.Port()
	if !said {
		return errors.New("server.port is not said: the node listens on the port am.toml names")
	}
	logPath := cfg.GetLogPath(serverPort)

	// Print startup banner
	printStartupBanner(verbosity, dbPath, logPath)

	// The node's universes, as the backend that keeps them says they are. They
	// arrive whole and before the subsystems run, because a subsystem that
	// serves a universe has to be handed one to serve.
	//
	// A backend with a single universe answers with the default holding the
	// store it opened. One that keeps namespaces answers with system too, the
	// watchers each namespace has its own of, and a way to open the rest.
	queries := storage.NewSQLQueryStore(database)
	// An ax read resolves in Rust or not at all.
	if rq, ok := rustStore.(storage.RawQuerier); ok {
		queries.SetRawQuerier(rq)
	}
	held, err := namespaces.Serving(namespaces.Made{
		Store: atsStore,
		// A node with one namespace keeps its watchers in the operational
		// database, which is where a sqlite node keeps everything that is not
		// an attestation.
		Watchers:    storage.NewWatcherStore(database),
		Schedules:   schedule.NewStore(database),
		Canvas:      elementstorage.NewCanvasStore(database),
		Embeddings:  storage.NewEmbeddingStore(database, logger.Logger.Desugar()),
		Rich:        storage.NewRichStore(database, nil, logger.Logger),
		Executions:  schedule.NewExecutionStore(database),
		Prompts:     prompt.NewPromptStore(database, atsStore),
		Aliases:     storage.NewAliasStore(database),
		Queries:     queries,
		Operational: database,
		Sqlite:      database,
	})
	if backend, ok := rustStore.(interface {
		Universes(dflt ats.AttestationStore) (*namespaces.Held, error)
	}); ok {
		held, err = backend.Universes(atsStore)
	}
	if err != nil {
		return errors.Wrap(err, "the node could not say what its namespaces are made of")
	}

	srvStart := time.Now()
	srv, err := server.NewQNTXServer(database, held, dbPath, verbosity)
	if err != nil {
		return errors.Wrap(err, "failed to create server")
	}
	bootLog.Infow("NewQNTXServer complete", "took", time.Since(srvStart))

	spans, err := openSpansFile(dbPath)
	if err != nil {
		return err
	}
	srv.SetSpansFile(spans)

	// 「[Opus 5.6] A record at Azure is logged in to as the node itself.」
	if proving, ok := rustStore.(interface {
		SetIdentityToken(func(audience string) (string, error))
	}); ok {
		proving.SetIdentityToken(srv.IdentityToken)
	}

	// A namespace created after boot is reached by opening its store on the
	// first request that names it, rather than by restarting the node.
	if no, ok := rustStore.(server.NamespaceOpener); ok {
		srv.SetNamespaceOpener(no)
	}

	// A namespace whose record is at Google opens as the node, which only the
	// server can be let in as.
	if g, ok := rustStore.(interface {
		SetGoogle(token func(context.Context) (string, error))
	}); ok {
		g.SetGoogle(srv.GoogleRecordToken)
	}

	// Wire Rust-side WAL checkpointer (closes read conns, checkpoints, reopens)
	if cp, ok := rustStore.(server.WALCheckpointer); ok {
		srv.SetWALCheckpointer(cp)
	}

	// 「[Opus 5.6] The store a sqlite node keeps everything in is checked while it runs.」
	if ic, ok := rustStore.(server.IntegrityChecker); ok && cfg.Storage.Backend == "sqlite" && !config.IsDevMode() {
		srv.SetIntegrityChecker(ic)
	}

	// Wire write lock inspector (diagnostics for UI)
	if wl, ok := rustStore.(server.WriteLockInspector); ok {
		srv.SetWriteLockInspector(wl)
	}

	// What reading the record has cost, per reader. A backend keeping its
	// record on the node is not one, and the panel shows no rows for it.
	if rr, ok := rustStore.(server.RecordReporter); ok {
		srv.SetRecordReporter(rr)
	}

	// The database behind each namespace. A backend keeping one file for all
	// of them is not one, and the panel then draws the single path it has.
	if lr, ok := rustStore.(server.LandingReporter); ok {
		srv.SetLandingReporter(lr)
	}

	// Wire deferred plugin initialization — fires when server is fully ready
	// (migrations done, HTTP listening), not before.
	if DeferredPluginInit != nil {
		srv.SetOnReady(DeferredPluginInit)
	}

	// Start server in goroutine
	// The server will call openBrowser with the actual port (unless --no-browser is set)
	var browserFunc func(string)
	if !serverNoBrowser {
		browserFunc = openBrowser
	}

	// Start server in background
	errChan := make(chan error, 1)
	go func() {
		errChan <- srv.Start(serverPort, browserFunc)
	}()

	// QNTX cannot run without the store holding passkeys, jobs, schedules and
	// canvas. Losing it ends the process.
	go srv.WatchOperationalStore(func(reason error) {
		select {
		case errChan <- reason:
		default:
		}
	})

	// GRACE: Wait for shutdown signal (Ctrl+C)
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-errChan:
		// Either it never started or it stopped being able to run. Both end the
		// process, and "failed to start" would have lied about the second.
		return errors.Wrap(err, "server stopped")
	case <-sigChan:
		// First Ctrl+C - graceful shutdown
		pterm.Info.Println("\nShutting down gracefully (press Ctrl+C again to force)...")

		// Start graceful shutdown in background
		shutdownDone := make(chan error, 1)
		go func() {
			shutdownDone <- srv.Stop()
		}()

		// Wait for either shutdown completion or second Ctrl+C
		select {
		case err := <-shutdownDone:
			// Graceful shutdown completed
			if err != nil {
				return errors.Wrap(err, "shutdown error")
			}
			pterm.Success.Println("Server stopped cleanly")
			return nil
		case <-sigChan:
			// Second Ctrl+C - force immediate exit
			pterm.Warning.Println("\nForce shutdown - exiting immediately")
			// 「[Opus 5.5] What the node was still doing when it was made to stop is written to」
			// 「[Opus 5.5] the journal, every goroutine where it stood, so a stop that hung is known.」
			sqlclose.Log(pprof.Lookup("goroutine").WriteTo(os.Stderr, 2), logger.Logger, "the goroutines at a forced stop")
			// os.Exit runs no defers and main never gets its turn. Whatever the
			// node said on the way down is worth more than the moment it costs.
			logger.FlushSentry()
			os.Exit(1)
		}
	}
	return nil // unreachable but required by compiler
}

// openBrowser attempts to open the URL in the default browser
func openBrowser(url string) {
	var err error
	switch runtime.GOOS {
	case "darwin":
		// Try to open with Chrome directly with performance flags
		chromeApp := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
		if _, statErr := os.Stat(chromeApp); statErr == nil {
			// Chrome found - launch with flags to reduce GC pauses and disable extensions
			err = exec.Command(chromeApp,
				"--disable-extensions",            // Disable all extensions
				"--disable-background-networking", // Disable background tasks
				"--disable-sync",                  // Disable sync
				url,
			).Start()
		} else {
			// Fallback to default browser
			err = exec.Command("open", url).Start()
		}
	case "linux":
		err = exec.Command("xdg-open", url).Start()
	case "windows":
		err = exec.Command("cmd", "/c", "start", url).Start()
	}
	// The operator is sitting at this terminal waiting for a browser. If none
	// is coming, that is the moment to say so and give them the URL.
	if err != nil {
		pterm.Warning.Printfln("Could not open a browser: %v", err)
		pterm.Warning.Printfln("Open %s yourself.", url)
	}
}
