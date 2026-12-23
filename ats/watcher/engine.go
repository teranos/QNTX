package watcher

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/parser"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/sacred"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
	"golang.org/x/time/rate"
)

// EmbeddingService is the subset of the embedding service needed by the watcher engine.
// Optional — nil when the build does not include embedding support.
type EmbeddingService interface {
	GenerateEmbedding(text string) ([]float32, error)
	ComputeSimilarity(a, b []float32) (float32, error)
	SerializeEmbedding(embedding []float32) ([]byte, error)
}

// SemanticSearchResult represents a match from the vector embedding store
type SemanticSearchResult struct {
	SourceID   string
	Text       string
	Similarity float32
}

// EmbeddingSearcher queries pre-computed embeddings via vector similarity (vector search, ADR-016).
// Used for historical semantic search. Optional — nil when embeddings unavailable.
type EmbeddingSearcher interface {
	Search(queryEmbedding []byte, limit int, threshold float32, clusterID *int) ([]SemanticSearchResult, error)
}

// PythonExecutor runs Python code via gRPC PythonService.
// Optional — nil when no python_provider plugin is loaded.
type PythonExecutor interface {
	Execute(ctx context.Context, code string, elementID string, upstreamAttestation []byte) ([]byte, error)
}

// PluginExecutor dispatches job execution to a named plugin.
// Optional — nil when no plugin manager is available.
type PluginExecutor interface {
	ExecutePluginJob(ctx context.Context, pluginName string, handlerName string, payload []byte) ([]byte, error)
	IsPluginLoaded(pluginName string) bool
}

// BuiltinExecutor runs a handler this build ships, by name, with the
// attestation that matched. There is no loading to wait on: a built-in is
// there or the name is wrong, and the wrong name is the watcher's error.
type BuiltinExecutor interface {
	ExecuteBuiltin(ctx context.Context, handlerName string, as *types.As) error
}

// 「[Opus 5.5] ManyBuiltinExecutor is a BuiltinExecutor that hands the rows of a batch a built-in」
// 「[Opus 5.5] fired on to that built-in at once, when it takes many (async.ManyHandler).」
type ManyBuiltinExecutor interface {
	TakesMany(handlerName string) bool
	ExecuteBuiltinMany(ctx context.Context, handlerName string, ases []*types.As) error
}

// AttestationReader provides read access to attestations. The contract is a
// filter, not SQL: a watcher already holds one, every backend can answer one,
// and SQL here would be a seam only SQLite fits.
type AttestationReader interface {
	GetAttestation(id string) (*types.As, error)
	GetAttestations(filter ats.AttestationFilter) ([]*types.As, error)
}

// Engine manages watchers and executes actions when attestations match filters
type Engine struct {
	store  storage.Watchers
	logger *zap.SugaredLogger
	reader AttestationReader // Attestation reads through Rust FFI
	db     *sql.DB           // Legacy: still used for non-attestation tables (edge cursors, queue)

	// Base URL for API calls (e.g., "http://localhost:8770")
	apiBaseURL string

	// HTTP client with timeout for external calls
	httpClient *http.Client

	// Embedding service for semantic matching (optional, nil when unavailable)
	embeddingService  EmbeddingService
	embeddingSearcher EmbeddingSearcher

	// Broadcast callback for watcher matches (optional)
	// Called when an attestation matches a watcher's filter.
	// score is 0 for structural-only matches, >0 for semantic matches.
	broadcastMatch func(watcherID string, attestation *types.As, score float32)

	// Broadcast callback for element execution events (optional)
	// Called when an element_execute action fires, with status updates and execution result
	broadcastElementFired func(elementID string, attestationID string, status string, err error, result []byte)

	// Plugin executor for plugin_execute action type (optional)
	pluginExecutor PluginExecutor

	// What runs a builtin_execute action. Nil is a node with no built-ins wired,
	// and a watcher naming one then fails on the row rather than in silence.
	builtinExecutor BuiltinExecutor

	// In-memory state
	mu              sync.RWMutex
	watchers        map[string]*storage.Watcher
	rateLimiters    map[string]*rate.Limiter
	parseErrors     map[string]error     // Stores parse errors for watchers that failed to load
	queryEmbeddings map[string][]float32 // Pre-computed query embeddings for semantic watchers (watcherID → embedding)

	// Dilation: multiplier on watcher firing rates based on system load.
	// 1.0 = normal, >1.0 = faster (low load), <1.0 = slower (high load), 0.0 = halted.
	dilation float64

	// Persistent execution queue (replaces in-memory retry)
	queueStore *QueueStore
	// 「[Opus 5.6] The drain loop's own: which watchers waited on a plugin at its last tick, and when」
	// 「[Opus 5.6] it last looked for what had waited too long.」
	waitedOn   []string
	lookedLate time.Time

	// Element types that can actually execute (e.g. "prompt", "py", "se").
	// Set by the server after plugin discovery. If nil, all types are allowed.
	availableElementTypes map[string]bool

	// pythonExecutor runs Python code via gRPC PythonService (optional, nil when unavailable)
	pythonExecutor PythonExecutor

	// Control
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

const (
	maxRetries         = 5
	initialBackoff     = 1 * time.Second
	maxBackoff         = 60 * time.Second
	drainInterval      = 2 * time.Second
	drainBatchSize     = 50
	purgeRetention     = 1 * time.Hour
	purgeEveryNthTick  = 100 // purge completed entries every 100th drain tick
	maxQueuePerWatcher = 1000
	// How long a row waits on a plugin that is not loaded before it is given
	// up, and the giving up is the watcher's error.
	maxPluginWait = 24 * time.Hour
)

// NewEngine creates a new watcher engine
func NewEngine(db *sql.DB, reader AttestationReader, apiBaseURL string, logger *zap.SugaredLogger) *Engine {
	ctx, cancel := context.WithCancel(context.Background())
	return &Engine{
		store:      storage.NewWatcherStore(db),
		logger:     logger,
		reader:     reader,
		db:         db,
		apiBaseURL: strings.TrimSuffix(apiBaseURL, "/"),
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
		watchers:        make(map[string]*storage.Watcher),
		rateLimiters:    make(map[string]*rate.Limiter),
		parseErrors:     make(map[string]error),
		queryEmbeddings: make(map[string][]float32),
		dilation:        1.0,
		queueStore:      NewQueueStore(db),
		ctx:             ctx,
		cancel:          cancel,
	}
}

// SetAvailableElementTypes configures which element types can execute.
// Watchers targeting unavailable types are skipped during loadWatchers.
// Call before Start() or before ReloadWatchers().
func (e *Engine) SetAvailableElementTypes(types []string) {
	e.availableElementTypes = make(map[string]bool, len(types))
	for _, t := range types {
		e.availableElementTypes[t] = true
	}
}

// AddElementType registers an element type as available for execution.
// Safe to call after Start() — takes effect on next watcher evaluation.
func (e *Engine) AddElementType(elementType string) {
	if e.availableElementTypes == nil {
		e.availableElementTypes = make(map[string]bool)
	}
	e.availableElementTypes[elementType] = true
}

// SetPythonExecutor sets the gRPC PythonService executor for "py" element execution.
func (e *Engine) SetPythonExecutor(executor PythonExecutor) {
	e.pythonExecutor = executor
}

// SetDilation adjusts watcher firing rates based on system load.
// Values: 0.0 = halted, 0.5 = half speed, 1.0 = normal, 2.0 = double speed.
// Rescales all rate limiters relative to each watcher's configured MaxFiresPerSecond.
func (e *Engine) SetDilation(d float64) {
	if d < 0 {
		d = 0
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	e.dilation = d

	for id, w := range e.watchers {
		limiter := e.rateLimiters[id]
		if limiter == nil {
			continue
		}
		base := float64(w.MaxFiresPerSecond)
		limiter.SetLimit(rate.Limit(base * d))
	}

}

// Dilation returns the current dilation factor.
func (e *Engine) Dilation() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.dilation
}

// Start loads watchers from DB and starts the drain loop
func (e *Engine) Start() error {
	// Not settling leaves the watchers as they were before this build, which
	// is no reason to load none of them.
	if err := e.settleStored(); err != nil {
		e.logger.Errorw("Stored watchers were not settled; they load as they were", "error", err)
	}
	if err := e.loadWatchers(); err != nil {
		return errors.Wrap(err, "failed to load watchers")
	}

	// Recover any entries that were 'running' when the process died
	orphans, err := e.queueStore.RequeueOrphans()
	if err != nil {
		e.logger.Errorw("Orphaned queue entries stay running; those watcher actions will not re-run", "error", err)
	} else if orphans > 0 {
		e.logger.Infow("Requeued orphaned execution queue entries from previous run", "count", orphans)
	}

	// Purge excess queued entries per watcher (prevent unbounded growth)
	e.pruneOverflowingQueues()

	// Start drain loop (replaces in-memory retry loop). Through sacred and
	// counted there rather than here: drainLoop is what retries a queued
	// attestation, so it ending quietly means everything waiting in the queue
	// waits forever, and Stop waits on a goroutine the runtime already took.
	sacred.GoTracked(&e.wg, "watcher.drainLoop", e.drainLoop)

	e.logger.Debugw("Watcher engine started", "watchers_loaded", len(e.watchers))
	return nil
}

// Stop gracefully shuts down the engine. In-flight entries are reset to 'queued'
// so they survive restart.
func (e *Engine) Stop() {
	e.cancel()
	e.wg.Wait()

	// Reset any entries claimed during this drain cycle back to queued
	orphans, err := e.queueStore.RequeueOrphans()
	if err != nil {
		e.logger.Errorw("In-flight entries were not requeued; they stay running until the next start recovers them", "error", err)
	} else if orphans > 0 {
		e.logger.Infow("Reset in-flight queue entries for next startup", "count", orphans)
	}

	e.logger.Debug("Watcher engine stopped")
}

// loadWatchers loads all enabled watchers from the database and parses AX queries
func (e *Engine) loadWatchers() error {
	held, err := e.store.List(e.ctx, true) // enabled only
	if err != nil {
		return errors.Wrap(err, "failed to list enabled watchers from store")
	}

	// The standing table first, so a stored row naming one of its ids is laid
	// under it and not over it: what a node is born with is not a person's to
	// replace by writing a watcher with the right name.
	watchers := Standing()
	for _, w := range held {
		if IsStanding(w.ID) {
			e.logger.Warnw("A stored watcher names a standing id and was ignored",
				"watcher_id", w.ID)
			continue
		}
		watchers = append(watchers, w)
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	// Clear stale in-memory state — watchers deleted from DB must not keep firing
	e.watchers = make(map[string]*storage.Watcher, len(watchers))
	e.rateLimiters = make(map[string]*rate.Limiter, len(watchers))
	e.parseErrors = make(map[string]error)
	e.queryEmbeddings = make(map[string][]float32)

	for _, w := range watchers {
		// If watcher has an AX query string, parse it into the Filter
		if w.AxQuery != "" {
			filter, err := parser.ParseAxCommandWithContext(
				strings.Fields(w.AxQuery),
				0,
				parser.ErrorContextPlain,
			)
			if err != nil {
				// Wrap error with watcher context before storing
				enrichedErr := errors.Wrapf(err, "failed to parse AX query for watcher %s: %q", w.ID, w.AxQuery)
				e.logger.Warnw("Failed to parse AX query for watcher, skipping",
					"watcher_id", w.ID,
					"ax_query", w.AxQuery,
					"error", enrichedErr)
				// Store enriched error for retrieval
				e.parseErrors[w.ID] = enrichedErr
				continue
			}
			// Merge parsed filter into watcher's filter
			w.Filter = *filter
			// Clear any previous parse error for this watcher
			delete(e.parseErrors, w.ID)
		}

		// Pre-compute query embedding for semantic watchers
		if w.SemanticQuery != "" && e.embeddingService != nil {
			embedding, err := e.embeddingService.GenerateEmbedding(w.SemanticQuery)
			if err != nil {
				enrichedErr := errors.Wrapf(err, "failed to generate embedding for semantic watcher %s: %q", w.ID, w.SemanticQuery)
				e.logger.Warnw("Failed to generate query embedding, skipping semantic watcher",
					"watcher_id", w.ID,
					"semantic_query", w.SemanticQuery,
					"error", enrichedErr)
				e.parseErrors[w.ID] = enrichedErr
				continue
			}
			e.queryEmbeddings[w.ID] = embedding
			e.logger.Debugw("Cached query embedding for semantic watcher",
				"watcher_id", w.ID,
				"semantic_query", w.SemanticQuery,
				"threshold", w.SemanticThreshold)

			// Compound SE→SE watcher: cache upstream embedding too
			if w.UpstreamSemanticQuery != "" {
				upstreamEmbedding, err := e.embeddingService.GenerateEmbedding(w.UpstreamSemanticQuery)
				if err != nil {
					enrichedErr := errors.Wrapf(err, "failed to generate upstream embedding for compound watcher %s: %q", w.ID, w.UpstreamSemanticQuery)
					e.logger.Warnw("Failed to generate upstream query embedding, skipping compound watcher",
						"watcher_id", w.ID,
						"upstream_query", w.UpstreamSemanticQuery,
						"error", enrichedErr)
					e.parseErrors[w.ID] = enrichedErr
					continue
				}
				e.queryEmbeddings[w.ID+":upstream"] = upstreamEmbedding
				e.logger.Debugw("Cached upstream query embedding for compound watcher",
					"watcher_id", w.ID,
					"upstream_query", w.UpstreamSemanticQuery,
					"upstream_threshold", w.UpstreamSemanticThreshold)
			}
		}

		// Apply edge cursor for meld-edge watchers: skip attestations already processed
		if w.ActionType == storage.ActionTypeElementExecute {
			e.applyEdgeCursor(w)

			// Skip watchers whose target element type requires a plugin that isn't enabled.
			// Prevents 404 spam when e.g. python plugin is disabled but py elements exist in DB.
			if e.availableElementTypes != nil {
				var elementAction ElementExecuteAction
				if err := json.Unmarshal([]byte(w.ActionData), &elementAction); err == nil {
					if elementAction.TargetElementType != "" && !e.availableElementTypes[elementAction.TargetElementType] {
						e.logger.Infow("Skipping watcher: target element type not available (plugin disabled?)",
							"watcher_id", w.ID,
							"element_type", elementAction.TargetElementType)
						continue
					}
				}
			}
		}

		e.watchers[w.ID] = w
		// If MaxFiresPerSecond is 0, rate is 0 — no fires allowed (QNTX LAW: zero means zero)
		e.rateLimiters[w.ID] = rate.NewLimiter(rate.Limit(float64(w.MaxFiresPerSecond)*e.dilation), 1)
	}

	// Suppress standalone SE watchers that are targets of compound SE→SE melds.
	// The compound watcher handles intersection matching — the standalone must not
	// fire independently or SE₂ would show unfiltered results alongside intersection.
	for _, w := range e.watchers {
		if !strings.HasPrefix(w.ID, "meld-edge-") || w.UpstreamSemanticQuery == "" {
			continue
		}
		var ad struct {
			TargetElementID string `json:"target_element_id"`
		}
		if err := json.Unmarshal([]byte(w.ActionData), &ad); err != nil {
			e.logger.Debugw("Failed to unmarshal action data during SE suppression",
				"watcher_id", w.ID,
				"error", err)
			continue
		}
		if ad.TargetElementID == "" {
			continue
		}
		seID := "se-element-" + ad.TargetElementID
		se, exists := e.watchers[seID]
		if !exists {
			continue
		}
		// Propagate latest downstream query from the standalone watcher to compound
		if se.SemanticQuery != "" && se.SemanticQuery != w.SemanticQuery {
			w.SemanticQuery = se.SemanticQuery
			w.SemanticThreshold = se.SemanticThreshold
			w.SemanticClusterID = se.SemanticClusterID
			if e.embeddingService != nil {
				if emb, err := e.embeddingService.GenerateEmbedding(se.SemanticQuery); err == nil {
					e.queryEmbeddings[w.ID] = emb
				}
			}
		}
		delete(e.watchers, seID)
		delete(e.queryEmbeddings, seID)
		delete(e.rateLimiters, seID)
		e.logger.Debugw("Suppressed standalone SE watcher (compound target)",
			"se_watcher_id", seID,
			"compound_watcher_id", w.ID)
	}

	return nil
}

// ReloadWatchers reloads watchers from the database (call after CRUD operations)
func (e *Engine) ReloadWatchers() error {
	return e.loadWatchers()
}

// SetBroadcastCallback sets the callback function for broadcasting watcher matches
func (e *Engine) SetBroadcastCallback(callback func(watcherID string, attestation *types.As, score float32)) {
	e.broadcastMatch = callback
}

// SetEmbeddingService sets the optional embedding service for semantic matching.
// Must be called before Start(). When nil, semantic watchers are skipped.
func (e *Engine) SetEmbeddingService(svc EmbeddingService) {
	e.embeddingService = svc
}

// SetEmbeddingSearcher sets the vector similarity searcher for historical semantic queries.
// Uses pre-computed embeddings in the vector index (vector search, ADR-016).
func (e *Engine) SetEmbeddingSearcher(searcher EmbeddingSearcher) {
	e.embeddingSearcher = searcher
}

// SetElementFiredCallback sets the callback for element execution notifications
func (e *Engine) SetElementFiredCallback(callback func(elementID string, attestationID string, status string, err error, result []byte)) {
	e.broadcastElementFired = callback
}

// SetPluginExecutor sets the plugin executor for plugin_execute action type.
func (e *Engine) SetPluginExecutor(executor PluginExecutor) {
	e.pluginExecutor = executor
}

// SetBuiltinExecutor sets what runs a builtin_execute action.
func (e *Engine) SetBuiltinExecutor(executor BuiltinExecutor) {
	e.builtinExecutor = executor
}

// GetWatcher returns a watcher from the in-memory map if it exists
// Used to verify that a watcher was successfully loaded after parsing
func (e *Engine) GetWatcher(watcherID string) (*storage.Watcher, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	watcher, exists := e.watchers[watcherID]
	return watcher, exists
}

// GetAllWatchers returns a snapshot of all in-memory watchers.
func (e *Engine) GetAllWatchers() map[string]*storage.Watcher {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make(map[string]*storage.Watcher, len(e.watchers))
	for id, w := range e.watchers {
		out[id] = w
	}
	return out
}

// recordFire persists a successful fire and updates the in-memory watcher.
// attestationID is what caused it — the caller has it, and dropping it left a
// watcher able to say it fired 48 times and name none of them.
func (e *Engine) recordFire(watcherID, attestationID string) {
	if err := e.store.RecordFire(e.ctx, watcherID, attestationID); err != nil {
		e.logger.Errorw("Failed to record watcher fire",
			"watcher_id", watcherID, "attestation_id", attestationID, "error", err)
		return
	}
	e.mu.Lock()
	if w, ok := e.watchers[watcherID]; ok {
		now := time.Now()
		w.FireCount++
		w.LastFiredAt = &now
	}
	e.mu.Unlock()
}

// recordError persists an error to SQLite and updates the in-memory watcher.
func (e *Engine) recordError(watcherID, errMsg, attestationID string) {
	if e.ctx.Err() != nil {
		return
	}
	if err := e.store.RecordError(e.ctx, watcherID, errMsg, attestationID); err != nil {
		e.logger.Errorw("Failed to record watcher error", "watcher_id", watcherID, "error", err)
		return
	}
	e.mu.Lock()
	if w, ok := e.watchers[watcherID]; ok {
		w.ErrorCount++
		w.LastError = errMsg
	}
	e.mu.Unlock()
}

// GetParseError returns the parse error for a watcher that failed to load
// Returns nil if the watcher loaded successfully or doesn't exist
func (e *Engine) GetParseError(watcherID string) error {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.parseErrors[watcherID]
}

// QueryHistoricalMatches queries historical attestations and broadcasts matches for a watcher.
// For semantic watchers with an embedding searcher available, uses vector DB (sorted by similarity).
// For structural watchers, scans all attestations.
func (e *Engine) QueryHistoricalMatches(watcherID string) error {
	e.mu.RLock()
	watcher, exists := e.watchers[watcherID]
	queryEmbedding := e.queryEmbeddings[watcherID]
	e.mu.RUnlock()

	if !exists {
		return errors.Newf("watcher %s not found in engine", watcherID)
	}

	// Semantic watchers: use pre-computed embeddings via vector DB (fast, sorted by similarity)
	if watcher.SemanticQuery != "" && queryEmbedding != nil && e.embeddingSearcher != nil && e.embeddingService != nil {
		return e.queryHistoricalSemantic(watcherID, watcher, queryEmbedding)
	}

	// Structural watchers: scan all attestations
	return e.queryHistoricalStructural(watcherID, watcher)
}

// queryHistoricalSemantic queries pre-computed embeddings via vector similarity search.
// Returns results sorted by similarity score (highest first).
// For compound SE→SE watchers, searches by upstream query (broader) and post-filters by downstream.
func (e *Engine) queryHistoricalSemantic(watcherID string, watcher *storage.Watcher, queryEmbedding []float32) error {
	// For compound watchers, search by upstream (broader), post-filter by downstream
	searchEmbedding := queryEmbedding
	searchThreshold := watcher.SemanticThreshold
	if searchThreshold <= 0 {
		searchThreshold = 0.3
	}

	isCompound := watcher.UpstreamSemanticQuery != ""
	if isCompound {
		upstreamEmbedding := e.queryEmbeddings[watcherID+":upstream"]
		if upstreamEmbedding != nil {
			searchEmbedding = upstreamEmbedding
			searchThreshold = watcher.UpstreamSemanticThreshold
			if searchThreshold <= 0 {
				searchThreshold = 0.3
			}
		}
	}

	// Serialize query embedding as the store keeps it
	queryBlob, err := e.embeddingService.SerializeEmbedding(searchEmbedding)
	if err != nil {
		return errors.Wrapf(err, "failed to serialize query embedding for watcher %s", watcherID)
	}

	results, err := e.embeddingSearcher.Search(queryBlob, 50, searchThreshold, watcher.SemanticClusterID)
	if err != nil {
		return errors.Wrapf(err, "failed to search embeddings for watcher %s", watcherID)
	}

	// Load full attestation records for matched source IDs
	matchCount := 0
	for _, result := range results {
		as, err := e.loadAttestation(result.SourceID)
		if err != nil {
			e.logger.Debugw("Failed to load attestation for semantic match",
				"watcher_id", watcherID,
				"source_id", result.SourceID,
				"error", err)
			continue
		}
		if as == nil {
			continue
		}

		// Only broadcast attestations with rich text content
		if extractAttestationText(as) == "" {
			continue
		}

		// For compound watchers, post-filter by downstream query
		downstreamSimilarity := result.Similarity
		if isCompound {
			text := extractAttestationText(as)
			attestationEmbedding, err := e.embeddingService.GenerateEmbedding(text)
			if err != nil {
				continue
			}
			sim, err := e.embeddingService.ComputeSimilarity(queryEmbedding, attestationEmbedding)
			if err != nil {
				continue
			}
			downstreamThreshold := watcher.SemanticThreshold
			if downstreamThreshold <= 0 {
				downstreamThreshold = 0.3
			}
			if sim < downstreamThreshold {
				continue
			}
			downstreamSimilarity = sim
		}

		matchCount++
		if e.broadcastMatch != nil && watcher.ActionType != storage.ActionTypePluginExecute {
			e.broadcastMatch(watcherID, as, downstreamSimilarity)
		}
	}

	e.logger.Infow("Historical semantic query completed",
		"watcher_id", watcherID,
		"matches_found", matchCount,
		"compound", isCompound,
		"threshold", searchThreshold)

	return nil
}

// queryHistoricalStructural queries attestations matching a watcher's structural filters.
// The subject/predicate/context/actor/time filters go to the backend rather
// than being applied in Go over the whole table.
func (e *Engine) queryHistoricalStructural(watcherID string, watcher *storage.Watcher) error {
	attestations, err := e.reader.GetAttestations(attestationFilter(watcher.Filter))
	if err != nil {
		return errors.Wrapf(err, "failed to read attestations for watcher %s", watcherID)
	}

	// Many rows are of the same few types: each is read once for the run.
	read := e.typesRemembered()
	matchCount := 0
	for _, as := range attestations {
		// Post-filter for attribute filters and `over` (can't be pushed to SQL)
		matched, score, err := e.matchesWatcher(as, watcher, read)
		if err != nil {
			return errors.Wrapf(err, "failed to match historical attestations for watcher %s", watcherID)
		}
		if matched {
			matchCount++
			if e.broadcastMatch != nil && watcher.ActionType != storage.ActionTypePluginExecute {
				e.broadcastMatch(watcherID, as, score)
			}
		}
	}

	e.logger.Infow("Historical structural query completed",
		"watcher_id", watcherID,
		"total_scanned", len(attestations),
		"matches_found", matchCount)

	return nil
}

// typesReader reads the definitions of the named types: every `[name] is type`.
type typesReader func(names []string) ([]*types.As, error)

// typesOf reads the definitions of the named types through the engine's reader.
func (e *Engine) typesOf(names []string) ([]*types.As, error) {
	definitions, err := e.reader.GetAttestations(ats.AttestationFilter{
		Subjects:   names,
		Predicates: []string{typePredicate},
		TimeStart:  types.Unbounded(),
		TimeEnd:    types.Unbounded(),
		Limit:      ats.EveryRow,
	})
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read the type definitions of %v", names)
	}
	return definitions, nil
}

// typePredicate is the predicate a type definition is attested with.
const typePredicate = "type"

// typesRemembered is typesOf reading each set of types once.
func (e *Engine) typesRemembered() typesReader {
	read := make(map[string][]*types.As)
	return func(names []string) ([]*types.As, error) {
		key := strings.Join(names, "\x00")
		if definitions, ok := read[key]; ok {
			return definitions, nil
		}
		definitions, err := e.typesOf(names)
		if err != nil {
			return nil, err
		}
		read[key] = definitions
		return definitions, nil
	}
}

// attestationFilter converts a watcher's AX filter into the store's filter.
// Format and SoActions are display concerns and have no bearing on what is read.
// The limit goes as the watcher says it; the store holds a stated limit to its
// ceiling and gives every row to ats.EveryRow.
func attestationFilter(f types.AxFilter) ats.AttestationFilter {
	return ats.AttestationFilter{
		Subjects:   f.Subjects,
		Predicates: f.Predicates,
		Contexts:   f.Contexts,
		Actors:     f.Actors,
		TimeStart:  f.TimeStart,
		TimeEnd:    f.TimeEnd,
		Limit:      f.Limit,
	}
}

// loadAttestation fetches a single attestation by ID through the backend.
func (e *Engine) loadAttestation(id string) (*types.As, error) {
	return e.reader.GetAttestation(id)
}

// enqueueAttestation serializes an attestation and inserts it into the persistent queue.
func (e *Engine) enqueueAttestation(watcherID string, as *types.As, reason string, attempt int, lastError string) {
	if e.ctx.Err() != nil {
		return
	}
	// Guard against stale in-memory watchers after hot-swap: if the watcher
	// was deleted from the DB (plugin disabled), skip the enqueue to avoid
	// FOREIGN KEY failures on watcher_execution_queue.
	e.mu.RLock()
	_, exists := e.watchers[watcherID]
	e.mu.RUnlock()
	if !exists {
		return
	}
	if reason == "retry" && attempt > maxRetries {
		// Giving up is an outcome the record keeps, not only a log line:
		// error_count moves and the fire history names the attestation, so
		// retries cannot be exhausted in silence.
		e.recordError(watcherID,
			errors.Newf("gave up after %d attempts: %s", maxRetries, lastError).Error(),
			as.ID)
		e.logger.Warnw("Max retries exceeded, giving up",
			"watcher_id", watcherID,
			"attestation_id", as.ID,
			"attempts", attempt)
		return
	}

	attestationJSON, err := json.Marshal(as)
	if err != nil {
		e.logger.Errorw("Failed to serialize attestation for queue",
			"watcher_id", watcherID,
			"attestation_id", as.ID,
			"error", err)
		return
	}

	notBefore := time.Now()
	if reason == "retry" && attempt > 0 {
		backoff := initialBackoff * time.Duration(1<<(attempt-1))
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
		notBefore = notBefore.Add(backoff)
	}

	entry := &QueueEntry{
		WatcherID:       watcherID,
		AttestationJSON: string(attestationJSON),
		Reason:          reason,
		Attempt:         attempt,
		NotBefore:       notBefore,
		LastError:       lastError,
	}

	if err := e.queueStore.Enqueue(entry); err != nil {
		e.logger.Errorw("Failed to enqueue execution",
			"watcher_id", watcherID,
			"attestation_id", as.ID,
			"reason", reason,
			"error", err)
		return
	}

	e.logger.Debugw("Enqueued attestation for deferred execution",
		"watcher_id", watcherID,
		"attestation_id", as.ID,
		"reason", reason,
		"attempt", attempt,
		"not_before", notBefore)
}

// drainLoop processes the persistent execution queue at a fixed interval.
func (e *Engine) drainLoop() {
	ticker := time.NewTicker(drainInterval)
	defer ticker.Stop()

	tickCount := 0
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-ticker.C:
			// Per tick: a drain that panicked once should not mean the queue is
			// never drained again for the life of the node.
			func() {
				defer sacred.Said("watcher.drainOnce")
				e.drainOnce()
			}()
			tickCount++
			if tickCount%purgeEveryNthTick == 0 {
				purged, err := e.queueStore.PurgeCompleted(purgeRetention)
				if err != nil {
					e.logger.Errorw("Completed queue entries were not purged; the queue table keeps growing", "error", err)
				} else if purged > 0 {
					e.logger.Debugw("Purged completed queue entries", "count", purged)
				}
			}
		}
	}
}

// queueWriteFailed surfaces a refused queue write. The drain loop has no caller
// to return to, so the report goes to the log and to the watcher's own error
// record — which is what /api/watchers hands back.
func (e *Engine) queueWriteFailed(watcherID, op string, id int64, err error) {
	if err == nil {
		return
	}
	wrapped := errors.Wrapf(err, "queue %s on entry %d", op, id)
	e.logger.Errorw("Execution queue write failed",
		"watcher_id", watcherID,
		"queue_id", id,
		"op", op,
		"error", wrapped)
	// A queue write failing is about the queue, not about an attestation, so
	// this error names none rather than blaming whichever one was in flight.
	e.recordError(watcherID, wrapped.Error(), "")
}

// drainOnce dequeues and processes one batch of entries (one per watcher, round-robin).
//
// 「[Opus 5.6] A watcher whose plugin is not loaded keeps its rows where they are until the plugin」
// 「[Opus 5.6] is: put back one at a time every minute, 359 of them wrote to k's store every two」
// 「[Opus 5.6] seconds for a plugin k does not load.」
func (e *Engine) drainOnce() {
	now := time.Now()
	plugins, waiting := e.waitingOnPlugins()
	if !slices.Equal(waiting, e.waitedOn) {
		e.waitedOn = waiting
		e.queueStore.dueAt(time.Time{})
	}
	if now.Sub(e.lookedLate) >= queueLooksAnyway {
		// 「[Opus 5.6] A node that just started has its plugins still to load: one row is given up」
		// 「[Opus 5.6] then, and the rest once they had their minute.」
		atMost := drainBatchSize
		if e.lookedLate.IsZero() {
			atMost = 1
		}
		e.lookedLate = now
		for _, id := range waiting {
			e.giveUpWaiting(id, plugins[id], now, atMost)
		}
	}
	if e.queueStore.quiet(now) {
		return
	}
	entries, err := e.queueStore.DequeueRoundRobin(now, drainBatchSize, waiting...)
	if err != nil {
		e.logger.Warnw("Failed to dequeue from execution queue", "error", err)
		return
	}
	if len(entries) == 0 {
		if err := e.queueStore.rest(now, waiting); err != nil {
			e.logger.Warnw("When the execution queue is next due was not read; it is looked at every tick", "error", err)
		}
		return
	}

	for _, entry := range entries {
		if e.ctx.Err() != nil {
			return
		}

		e.mu.RLock()
		watcher, exists := e.watchers[entry.WatcherID]
		limiter := e.rateLimiters[entry.WatcherID]
		e.mu.RUnlock()

		if !exists || !watcher.Enabled {
			e.queueWriteFailed(entry.WatcherID, "complete", entry.ID, e.queueStore.Complete(entry.ID))
			continue
		}

		// 「[Opus 5.6] Its plugin went away since this tick began: the row waits with the others.」
		if required := actionRequiresPlugin(watcher); required != "" && e.pluginExecutor != nil && !e.pluginExecutor.IsPluginLoaded(required) {
			e.queueWriteFailed(entry.WatcherID, "requeue", entry.ID, e.queueStore.Requeue(entry.ID, now))
			continue
		}

		// For rate-limited entries, use Reserve/Cancel to peek at when the next token is available
		if entry.Reason == "rate_limited" {
			if limiter != nil {
				r := limiter.Reserve()
				delay := r.Delay()
				if delay > 0 {
					// Token not available yet — cancel reservation and defer to exact time
					r.Cancel()
					retryAfter := time.Now().Add(delay)
					e.queueWriteFailed(entry.WatcherID, "requeue", entry.ID,
						e.queueStore.Requeue(entry.ID, retryAfter))
					continue
				}
				// delay == 0: token consumed by Reserve, proceed with execution
			}
		}

		// Deserialize attestation
		var as types.As
		if err := json.Unmarshal([]byte(entry.AttestationJSON), &as); err != nil {
			e.logger.Errorw("Failed to deserialize queued attestation",
				"queue_id", entry.ID,
				"watcher_id", entry.WatcherID,
				"error", err)
			e.queueWriteFailed(entry.WatcherID, "fail", entry.ID,
				e.queueStore.Fail(entry.ID, err.Error()))
			continue
		}

		// Execute the action
		var execErr error
		switch watcher.ActionType {
		case storage.ActionTypePython:
			execErr = e.executePython(watcher, &as)
		case storage.ActionTypeWebhook:
			execErr = e.executeWebhook(watcher, &as)
		case storage.ActionTypeElementExecute:
			execErr = e.executeElement(watcher, &as)
		case storage.ActionTypePluginExecute:
			execErr = e.executePlugin(watcher, &as)
		case storage.ActionTypeBuiltinExecute:
			execErr = e.executeBuiltin(watcher, &as)
		case storage.ActionTypeSemanticMatch, storage.ActionTypeTell:
			// Telling happened at match time; there is nothing left to run.
			e.queueWriteFailed(entry.WatcherID, "complete", entry.ID, e.queueStore.Complete(entry.ID))
			continue
		default:
			execErr = errors.Newf("unknown action type: %s", watcher.ActionType)
		}

		if execErr != nil {
			e.logger.Warnw("Queued execution failed",
				"watcher_id", watcher.ID,
				"attestation_id", as.ID,
				"attempt", entry.Attempt,
				"error", execErr)

			e.recordError(watcher.ID, execErr.Error(), as.ID)
			e.queueWriteFailed(entry.WatcherID, "complete", entry.ID, e.queueStore.Complete(entry.ID))

			// Re-enqueue as retry with incremented attempt and backoff
			e.enqueueAttestation(watcher.ID, &as, "retry", entry.Attempt+1, execErr.Error())
		} else {
			e.recordFire(watcher.ID, as.ID)
			e.queueWriteFailed(entry.WatcherID, "complete", entry.ID, e.queueStore.Complete(entry.ID))

			if watcher.ActionType == storage.ActionTypeElementExecute {
				e.updateEdgeCursor(watcher, &as)
			}
		}
	}
}

// 「[Opus 5.6] waitingOnPlugins is the watchers whose action needs a plugin that is not loaded: each」
// 「[Opus 5.6] with that plugin, and their ids in order.」
func (e *Engine) waitingOnPlugins() (map[string]string, []string) {
	if e.pluginExecutor == nil {
		return nil, nil
	}
	needs := map[string]string{}
	e.mu.RLock()
	for id, w := range e.watchers {
		if required := actionRequiresPlugin(w); required != "" && w.Enabled {
			needs[id] = required
		}
	}
	e.mu.RUnlock()
	loaded := map[string]bool{}
	for id, plugin := range needs {
		if _, asked := loaded[plugin]; !asked {
			loaded[plugin] = e.pluginExecutor.IsPluginLoaded(plugin)
		}
		if loaded[plugin] {
			delete(needs, id)
		}
	}
	return needs, slices.Sorted(maps.Keys(needs))
}

// 「[Opus 5.6] giveUpWaiting fails what waited longer than maxPluginWait, and the watcher says so:」
// 「[Opus 5.6] a row would otherwise wait forever on a plugin the node never loads.」
func (e *Engine) giveUpWaiting(watcherID, plugin string, now time.Time, atMost int) {
	late, err := e.queueStore.WaitedSince(watcherID, now.Add(-maxPluginWait), atMost)
	if err != nil {
		e.logger.Warnw("What waited too long for a plugin was not read", "watcher_id", watcherID, "plugin", plugin, "error", err)
		return
	}
	for _, entry := range late {
		why := errors.Newf("gave up after waiting %s for plugin %s, which was not loaded", maxPluginWait, plugin)
		e.recordError(watcherID, why.Error(), queuedAttestationID(entry))
		e.queueWriteFailed(watcherID, "fail", entry.ID, e.queueStore.Fail(entry.ID, why.Error()))
	}
}

// queuedAttestationID names the attestation a queued row carries, for an
// error about the row; empty when the row cannot be read.
func queuedAttestationID(entry *QueueEntry) string {
	var as struct {
		ID string `json:"id"`
	}
	if json.Unmarshal([]byte(entry.AttestationJSON), &as) != nil {
		return ""
	}
	return as.ID
}

// deepCopyAttestation creates a deep copy of an attestation to prevent race conditions.
func deepCopyAttestation(as *types.As) *types.As {
	asCopy := *as
	asCopy.Subjects = append([]string(nil), as.Subjects...)
	asCopy.Predicates = append([]string(nil), as.Predicates...)
	asCopy.Contexts = append([]string(nil), as.Contexts...)
	asCopy.Actors = append([]string(nil), as.Actors...)
	if as.Attributes != nil {
		asCopy.Attributes = make(map[string]any)
		for k, v := range as.Attributes {
			asCopy.Attributes[k] = v
		}
	}
	return &asCopy
}

// pruneOverflowingQueues deletes the oldest queued entries for any watcher
// that exceeds maxQueuePerWatcher. Runs once at startup to recover from bloat.
func (e *Engine) pruneOverflowingQueues() {
	stats, err := e.queueStore.Stats()
	if err != nil {
		e.logger.Warnw("Failed to get queue stats for startup prune", "error", err)
		return
	}
	for watcherID, count := range stats.PerWatcher {
		if count <= maxQueuePerWatcher {
			continue
		}
		pruned, err := e.queueStore.PruneExcess(watcherID, maxQueuePerWatcher)
		if err != nil {
			e.logger.Warnw("Failed to prune excess queue entries",
				"watcher_id", watcherID, "count", count, "error", err)
			continue
		}
		e.logger.Infow("Pruned excess queue entries at startup",
			"watcher_id", watcherID, "before", count, "pruned", pruned, "cap", maxQueuePerWatcher)
	}
}

// GetQueueStore returns the queue store for external access (stats endpoint).
func (e *Engine) GetQueueStore() *QueueStore {
	return e.queueStore
}

// GetStore returns the underlying watcher store for CRUD operations
func (e *Engine) GetStore() storage.Watchers {
	return e.store
}

// SetWatcherStore replaces the store the engine reads and writes watchers
// through. Call before Start: loadWatchers reads from whatever is set then.
func (e *Engine) SetWatcherStore(store storage.Watchers) {
	e.store = store
}

func (e *Engine) DB() *sql.DB {
	return e.db
}
