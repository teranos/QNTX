package server

import (
	serverembeddings "github.com/teranos/QNTX/server/embeddings"
)

type embeddingSubsystem struct{}

func (embeddingSubsystem) Name() string { return "embedding" }

func (embeddingSubsystem) Init(s *QNTXServer) error {
	// The vectors are the served namespace's from boot; only the service that
	// makes them waits for an embedding_provider plugin.
	served := s.held.ServedUniverse()
	s.embeddingStore = served.Embeddings()
	// Its vectors are kept and found by vector search, a service a plugin
	// 「[Fable 5.2] provides, in an index named for the namespace; the rows stay in the store.」
	if err := s.rememberIn(served); err != nil {
		return err
	}
	s.vectorIndex = s.memoryIn(served.Name()).index
	s.SetupEmbeddingService()

	// Use the primary rustsqlite connection for reads — the Rust driver
	// separates reads/writes internally (muRead/muWrite).
	s.embeddingsHandler = &serverembeddings.Handler{
		DB:          s.held.ServedUniverse().Operational(),
		ReadDB:      s.held.ServedUniverse().Operational(),
		Store:       s.embeddingStore,
		Service:     s.embeddingService,
		ATSStore:    s.held.Served(),
		Logger:      s.logger,
		CallReduce:  s.callReducePlugin,
		Invalidator: s.embeddingClusterInvalidator,
		In:          s.embeddingsFor,
	}
	// 「[Opus 5.6] Before errors are kept: whether they stay here is read from it (errors_passed_on.go).」
	s.sentryConfig = s.deps.cfg.Sentry
	s.setupCheckpointSchedule()
	s.setupWeeklyReport(s.deps.cfg)
	s.setupReading(s.deps.cfg)
	// The node's mail is held from setupWeeklyReport on.
	s.wireInvitations()
	s.setupEmbeddingReclusterSchedule(s.deps.cfg)
	s.setupEmbeddingReprojectSchedule(s.deps.cfg)
	s.setupClusterLabelSchedule(s.deps.cfg)

	// Wire embedding service into gRPC for plugin access
	if s.embeddingService != nil && s.servicesManager != nil {
		if router := s.servicesManager.GetEmbeddingRouter(); router != nil {
			router.SetService(s.embeddingService)
		}
	}
	if s.servicesManager != nil {
		if router := s.servicesManager.GetEmbeddingRouter(); router != nil {
			router.SetStore(s.embeddingStore)
		}
	}

	// Wire embedding service into watcher engine now that it's available
	if s.embeddingService != nil && s.watcherEngine != nil {
		s.watcherEngine.SetEmbeddingService(&watcherEmbeddingAdapter{svc: s.embeddingService})
		s.watcherEngine.SetEmbeddingSearcher(&watcherSearchAdapter{store: s.embeddingStore})
		if err := s.watcherEngine.ReloadWatchers(); err != nil {
			s.logger.Errorw("Embedding watchers are not live; they will not fire until QNTX restarts", "error", err)
		}
	}

	return nil
}
