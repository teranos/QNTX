package schedule

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"

	"github.com/teranos/QNTX/ats/identity"
	"github.com/teranos/QNTX/internal/sacred"
	"github.com/teranos/QNTX/internal/util"
	"github.com/teranos/QNTX/pulse/async"
	errors "github.com/teranos/sacred-error"
)

// NOTE: Ticker is now domain-agnostic (Issue #152 resolved)
// The ticker uses pre-computed handler_name and payload from scheduled jobs.
// A job with no handler_name is refused rather than guessed at.

// ExecutionBroadcaster defines interface for broadcasting execution events
// This avoids circular dependency between schedule and server packages
type ExecutionBroadcaster interface {
	BroadcastPulseExecutionStarted(scheduledJobID, executionID, handlerName string)
	BroadcastPulseExecutionFailed(scheduledJobID, executionID, handlerName, errorMsg string, errorDetails []string, durationMs int)
}

// BackupProvider performs hot database backups.
type BackupProvider interface {
	Backup(destPath string) error
}

// shortID returns id[:8] when possible; the raw id when shorter than 8;
// "" when empty. Prevents `slice bounds out of range [:8]` panics in log
// statements when an ID producer returns an unexpectedly short value —
// e.g. `identity.GenerateExecutionID()` on a build without `qntxwasm`.
func shortID(id string) string {
	if len(id) >= 8 {
		return id[:8]
	}
	return id
}

// Ticker manages periodic execution of scheduled ATS jobs
// Runs every second to check for jobs that need execution
type Ticker struct {
	store           *Store
	queue           *async.Queue
	workerPool      *async.WorkerPool // For system metrics in ticker display
	broadcaster     ExecutionBroadcaster
	interval        time.Duration
	ctx             context.Context
	cancel          context.CancelFunc
	wg              sync.WaitGroup
	logger          *zap.SugaredLogger
	pulseLog        *zap.SugaredLogger // Logger with Pulse symbol pre-attached
	mu              sync.Mutex
	lastTickAt      time.Time
	ticksSinceStart int64
	lastActiveWork  int // Track last active work count to detect changes
	backupProvider  BackupProvider
	backupDBPath    string        // source db path, used to derive backup destination
	backupInterval  time.Duration // how often to backup (0 = disabled)
	lastBackupAt    time.Time
	backupRunning   atomic.Bool
	// 「[Opus 5.5] startedAt and registered are how the ticker tells a schedule whose handler」
	// 「[Opus 5.5] is gone from one whose plugin is still loading.」
	startedAt  time.Time
	registered func(handlerName string) bool
}

// TickerConfig contains configuration for the Pulse ticker
type TickerConfig struct {
	Interval time.Duration // How often to check for scheduled jobs (default: 1 second)
}

// DefaultTickerConfig returns sensible defaults
func DefaultTickerConfig() TickerConfig {
	return TickerConfig{
		Interval: 1 * time.Second,
	}
}

// NewTicker creates a new Pulse ticker
// The ticker checks for scheduled jobs at the configured interval
func NewTicker(store *Store, queue *async.Queue, workerPool *async.WorkerPool, broadcaster ExecutionBroadcaster, cfg TickerConfig, logger *zap.SugaredLogger) *Ticker {
	return NewTickerWithContext(context.Background(), store, queue, workerPool, broadcaster, cfg, logger)
}

// NewTickerWithContext creates a ticker with a parent context
func NewTickerWithContext(ctx context.Context, store *Store, queue *async.Queue, workerPool *async.WorkerPool, broadcaster ExecutionBroadcaster, cfg TickerConfig, log *zap.SugaredLogger) *Ticker {
	tickerCtx, cancel := context.WithCancel(ctx)

	var registered func(string) bool
	if workerPool != nil && workerPool.Registry() != nil {
		registered = workerPool.Registry().Has
	}
	return &Ticker{
		startedAt:   time.Now(),
		registered:  registered,
		store:       store,
		queue:       queue,
		workerPool:  workerPool,
		broadcaster: broadcaster,
		interval:    cfg.Interval,
		ctx:         tickerCtx,
		cancel:      cancel,
		logger:      log,
		pulseLog:    log,
	}
}

// SetBackupProvider configures periodic database backups via the ticker.
// interval of 0 disables backups.
func (t *Ticker) SetBackupProvider(bp BackupProvider, dbPath string, interval time.Duration) {
	t.backupProvider = bp
	t.backupDBPath = dbPath
	t.backupInterval = interval
}

// Start begins the ticker loop
func (t *Ticker) Start() {
	// If this ends, nothing scheduled runs again. Through sacred so that is a
	// logged error rather than a node that quietly stops keeping time.
	sacred.GoTracked(&t.wg, "pulse.ticker", t.run)
	t.pulseLog.Debugw("Pulse ticker started", "interval", t.interval)
}

// Stop gracefully stops the ticker
func (t *Ticker) Stop() {
	t.cancel()
	t.wg.Wait()
	t.pulseLog.Infow("Pulse ticker stopped")
}

// run is the main ticker loop
func (t *Ticker) run() {
	ticker := time.NewTicker(t.interval)
	defer ticker.Stop()

	for {
		select {
		case <-t.ctx.Done():
			return
		case tickTime := <-ticker.C:
			t.mu.Lock()
			t.lastTickAt = tickTime
			t.ticksSinceStart++
			t.mu.Unlock()

			// TODO(#478): Add a health check that verifies sync tree size matches attestation count
			// periodically. If the WASM engine fails, the Merkle tree drifts from storage silently.
			// See https://github.com/teranos/QNTX/pull/478 for context.

			// Periodic backup
			t.checkBackup(tickTime)

			// Log time until next job
			t.logNextJobInfo(tickTime)

			if err := t.checkScheduledJobs(tickTime); err != nil {
				// Don't spam logs - log errors at warn level
				t.pulseLog.Errorw("Pulse tick failed; scheduled jobs due this tick did not run", "error", err, "tick", t.ticksSinceStart)
			}
		}
	}
}

// logNextJobInfo logs time until the next scheduled job
func (t *Ticker) logNextJobInfo(now time.Time) {
	nextJob, err := t.store.GetNextScheduledJob()
	if errors.Is(err, ErrNotFound) {
		nextJob = nil // nothing scheduled — the summary below says so
	} else if err != nil {
		t.pulseLog.Warnw("Failed to get next scheduled job", "error", err)
		return
	}

	// Get queue stats for activity indicator
	stats, err := t.queue.GetStats()
	if err != nil {
		t.pulseLog.Errorw("Queue stats unavailable; the pulse line will understate active work", "error", err)
		// Continue without stats
		stats = &async.QueueStats{}
	}

	// Create visual indicator based on active work (queued + running)
	activeWork := stats.Queued + stats.Running

	// Only log when work count decreases (job finished) or goes from 0→N
	// with N>1. A single scheduled job (0→1→0) produces one line per cycle
	// instead of two.
	t.mu.Lock()
	prev := t.lastActiveWork
	t.lastActiveWork = activeWork
	t.mu.Unlock()

	if activeWork == prev {
		return // No change
	}
	if activeWork > prev && activeWork <= 1 {
		return // Single job started — wait for completion to log
	}

	// A next run that will not parse is a log line, not a reason to stop
	// ticking, so it reads as nothing scheduled and says why.
	var nextRun time.Time
	if nextJob != nil && nextJob.NextRunAt != "" {
		parsed, err := time.Parse(time.RFC3339, nextJob.NextRunAt)
		if err != nil {
			t.pulseLog.Warnw("Pulse - next run is not a timestamp",
				"job_id", nextJob.Id, "next_run_at", nextJob.NextRunAt, "error", err)
		} else {
			nextRun = parsed
		}
	}

	if nextRun.IsZero() {
		if activeWork > 0 {
			t.pulseLog.Infow(fmt.Sprintf("Pulse - no scheduled executions, %d jobs active", activeWork))
		} else {
			t.pulseLog.Infow("Pulse - no scheduled executions")
		}
		return
	}

	timeUntil := nextRun.Sub(now)
	if timeUntil < 0 {
		timeUntil = 0
	}

	// Build enhanced ticker message with system metrics
	msg := fmt.Sprintf("Pulse - next scheduled execution '%s' in %s", nextJob.HandlerName, timeUntil.Round(time.Second))
	if activeWork > 0 {
		msg += fmt.Sprintf(", %d jobs active", activeWork)
	}

	// Add system metrics if worker pool is available
	if t.workerPool != nil {
		metrics := t.workerPool.GetSystemMetrics()
		msg += fmt.Sprintf(" │ Workers: %d/%d active │ Mem: %.1f/%.1fGB (%.0f%%)",
			metrics.WorkersActive, metrics.WorkersTotal,
			metrics.MemoryUsedGB, metrics.MemoryTotalGB, metrics.MemoryPercent)
	}

	t.pulseLog.Debugw(msg)
}

// checkBackup runs a hot backup if the backup interval has elapsed.
// Rotates .bak1 → .bak2, keeping 2 backups. .bak1 is always the newest.
// Runs the backup in a goroutine so the ticker loop is never blocked.
func (t *Ticker) checkBackup(now time.Time) {
	if t.backupProvider == nil || t.backupInterval == 0 {
		return
	}
	if !t.lastBackupAt.IsZero() && now.Sub(t.lastBackupAt) < t.backupInterval {
		return
	}
	if t.backupRunning.Load() {
		return
	}

	// Mark backup started and update lastBackupAt so we don't re-trigger
	t.backupRunning.Store(true)
	t.lastBackupAt = now

	bak1 := t.backupDBPath + ".bak1"
	bak2 := t.backupDBPath + ".bak2"

	// A backup that panicked took the node with it and left no backup, which is
	// the one job where failing quietly is worst.
	sacred.Go("pulse.backup", func() {
		defer t.backupRunning.Store(false)

		// Rotate: .bak1 → .bak2. A rotation that failed means the backup
		// below overwrites the only earlier copy's slot without saying so.
		if err := os.Rename(bak1, bak2); err != nil && !os.IsNotExist(err) {
			t.pulseLog.Warnw("Backup rotation failed; the previous backup is not preserved as .bak2",
				"from", bak1, "to", bak2, "error", err)
		}

		start := time.Now()
		if err := t.backupProvider.Backup(bak1); err != nil {
			t.pulseLog.Errorw("Database backup failed", "dest", bak1, "error", err)
			return
		}
		duration := time.Since(start)
		t.pulseLog.Infow("Database backup complete", "dest", bak1, "duration", duration.Round(time.Millisecond))
	})
}

// checkScheduledJobs finds scheduled jobs ready to run and enqueues them
func (t *Ticker) checkScheduledJobs(now time.Time) error {
	// Query for active jobs that are due to run (with context for graceful cancellation)
	jobs, err := t.store.ListJobsDueContext(t.ctx, now)
	if err != nil {
		err = errors.Wrap(err, "failed to list scheduled jobs")
		err = errors.WithDetail(err, fmt.Sprintf("Current time: %s", now.Format(time.RFC3339)))
		return err
	}

	if len(jobs) == 0 {
		return nil // No jobs to run
	}

	// Process each job
	for _, job := range jobs {
		// Check for context cancellation before processing next job
		select {
		case <-t.ctx.Done():
			return t.ctx.Err()
		default:
		}

		// "0 ticker interval = no ticking": a schedule with no interval is
		// held, and never run.
		if job.IntervalSeconds == 0 {
			continue
		}
		if t.pausedForGoneHandler(job) {
			continue
		}

		if err := t.executeScheduledJob(job, now); err != nil {
			t.pulseLog.Errorw("Failed to execute scheduled job",
				"job_id", job.Id,
				"handler_name", job.HandlerName,
				"error", err)
			// Continue with other jobs even if one fails
			continue
		}
	}

	return nil
}

// 「[Opus 5.5] pausedForGoneHandler pauses a schedule whose handler has not registered within」
// 「[Opus 5.5] async.HandlerGrace of the node starting, and says so once. On q the plugin.update」
// 「[Opus 5.5] schedule outlived its handler by two months: every three minutes it queued a job」
// 「[Opus 5.5] that could only wait an hour and fail.」
func (t *Ticker) pausedForGoneHandler(job *Job) bool {
	if t.registered == nil || job.HandlerName == "" || t.registered(job.HandlerName) {
		return false
	}
	if time.Since(t.startedAt) < async.HandlerGrace {
		return false
	}
	if err := t.store.UpdateJobState(job.Id, StatePaused); err != nil {
		t.pulseLog.Errorw("A schedule whose handler is not registered was not paused",
			"scheduled_job_id", job.Id, "handler", job.HandlerName, "error", err)
		return true
	}
	t.pulseLog.Warnw("A schedule's handler is not registered; the schedule is paused",
		"scheduled_job_id", job.Id, "handler", job.HandlerName, "grace", async.HandlerGrace.String())
	return true
}

// executeScheduledJob creates an async job for the scheduled job and updates next_run_at
func (t *Ticker) executeScheduledJob(scheduled *Job, now time.Time) error {
	startTime := time.Now()

	t.pulseLog.Debugw("Pulse executing scheduled job",
		"job_id", scheduled.Id,
		"job_short", shortID(scheduled.Id),
		"handler_name", scheduled.HandlerName,
		"handler_name", scheduled.HandlerName,
		"source_url", scheduled.SourceUrl)

	// Create execution record. An id that cannot be minted fails the run
	// loudly; an execution recorded under "" is invisible to everything
	// that later asks about it.
	executionID, err := identity.GenerateExecutionID()
	if err != nil {
		return errors.Wrapf(err, "failed to mint an execution id for job %s", scheduled.Id)
	}
	execution := &Execution{
		Id:             executionID,
		ScheduledJobId: scheduled.Id,
		Status:         ExecutionStatusRunning,
		StartedAt:      startTime.Format(time.RFC3339),
		CreatedAt:      startTime.Format(time.RFC3339),
		UpdatedAt:      startTime.Format(time.RFC3339),
	}

	execStore := NewExecutionStore(t.store.db)
	if err := execStore.CreateExecution(execution); err != nil {
		t.pulseLog.Errorw("Failed to create execution record",
			"job_id", scheduled.Id,
			"error", err)
		// Continue anyway - execution tracking is nice-to-have
	}

	// Broadcast execution started event
	if t.broadcaster != nil {
		t.broadcaster.BroadcastPulseExecutionStarted(scheduled.Id, execution.Id, scheduled.HandlerName)
	}

	// Enqueue the async job (domain-agnostic - uses pre-computed handler/payload)
	asyncJobID, err := t.enqueueAsyncJob(scheduled)

	// Calculate execution duration
	completedAt := time.Now()
	durationMs := int32(completedAt.Sub(startTime).Milliseconds())
	execution.CompletedAt = util.Ptr(completedAt.Format(time.RFC3339))
	execution.DurationMs = &durationMs
	execution.UpdatedAt = completedAt.Format(time.RFC3339)

	if err != nil {
		// Execution failed
		execution.Status = ExecutionStatusFailed
		errorMsg := err.Error()
		execution.ErrorMessage = &errorMsg

		t.pulseLog.Errorw("Pulse FAILED",
			"handler_name", scheduled.HandlerName,
			"job_id", scheduled.Id,
			"job_short", shortID(scheduled.Id),
			"execution_id", execution.Id,
			"exec_short", shortID(execution.Id),
			"duration_ms", durationMs,
			"error", err)

		// Extract structured error details for broadcast
		errorDetails := errors.GetAllDetails(err)

		// Broadcast execution failed event
		if t.broadcaster != nil {
			t.broadcaster.BroadcastPulseExecutionFailed(scheduled.Id, execution.Id, scheduled.HandlerName, errorMsg, errorDetails, int(durationMs))
		}
	} else {
		// Execution succeeded
		execution.Status = ExecutionStatusCompleted
		execution.AsyncJobId = &asyncJobID
		summary := fmt.Sprintf("Created async job %s", asyncJobID)
		execution.ResultSummary = &summary

		// Calculate next run time
		nextRun := now.Add(time.Duration(scheduled.IntervalSeconds) * time.Second)
		nextRunRelative := time.Until(nextRun).Round(time.Minute)

		t.pulseLog.Debugw("Pulse OK",
			"handler_name", scheduled.HandlerName,
			"async_job_id", asyncJobID,
			"async_short", shortID(asyncJobID),
			"job_id", scheduled.Id,
			"job_short", shortID(scheduled.Id),
			"execution_id", execution.Id,
			"exec_short", shortID(execution.Id),
			"next_in", nextRunRelative,
			"duration_ms", durationMs,
			"next_run_at", nextRun.Format(time.RFC3339))

		// Update the scheduled job with next run time
		if err := t.store.UpdateJobAfterExecution(scheduled.Id, now, asyncJobID, nextRun); err != nil {
			err = errors.Wrap(err, "failed to update scheduled job")
			err = errors.WithDetail(err, fmt.Sprintf("Scheduled job ID: %s", scheduled.Id))
			err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", scheduled.HandlerName))
			err = errors.WithDetail(err, fmt.Sprintf("Async job ID: %s", asyncJobID))
			return err
		}
	}

	// Update execution record with final status
	if err := execStore.UpdateExecution(execution); err != nil {
		t.pulseLog.Errorw("Failed to update execution record",
			"execution_id", execution.Id,
			"error", err)
		// Not critical - continue
	}

	return nil
}

// resolvePayloadLastRun checks if the payload contains "since":"last_run" and
// replaces it with the actual last_run_at timestamp from the scheduled job.
// This enables incremental processing for scheduled jobs.
func (t *Ticker) resolvePayloadLastRun(scheduled *Job) []byte {
	// Check if payload contains "last_run" (quick check before parsing)
	if !strings.Contains(string(scheduled.Payload), `"last_run"`) {
		return scheduled.Payload
	}

	// Parse payload to check/modify since field
	var payloadMap map[string]any
	if err := json.Unmarshal(scheduled.Payload, &payloadMap); err != nil {
		// Can't parse - return original
		return scheduled.Payload
	}

	since, ok := payloadMap["since"].(string)
	if !ok || since != "last_run" {
		return scheduled.Payload
	}

	// Resolve last_run to actual timestamp
	if scheduled.LastRunAt != "" {
		payloadMap["since"] = scheduled.LastRunAt
		t.pulseLog.Debugw("Resolved --since last_run to timestamp",
			"job_id", scheduled.Id,
			"last_run_at", scheduled.LastRunAt)
	} else {
		// No last run - remove since filter (process all)
		delete(payloadMap, "since")
		t.pulseLog.Debugw("No last_run_at, removing --since filter (first run)",
			"job_id", scheduled.Id)
	}

	// Re-serialize
	resolved, err := json.Marshal(payloadMap)
	if err != nil {
		return scheduled.Payload
	}
	return resolved
}

// enqueueAsyncJob creates and enqueues an async job from the scheduled job.
// This is domain-agnostic - it uses the pre-computed handler_name and payload.
// Jobs must have HandlerName and Payload set at creation time by the application.
//
// Special handling for "since":"last_run" in payload:
// If the payload contains this value, it will be resolved to the actual
// last_run_at timestamp from the scheduled job, enabling incremental processing.
func (t *Ticker) enqueueAsyncJob(scheduled *Job) (string, error) {
	// Require pre-computed handler - jobs should be created by the application
	// with handler_name and payload populated
	if scheduled.HandlerName == "" {
		err := errors.Newf("scheduled job %s missing handler_name (job may need re-creation)", scheduled.Id)
		err = errors.WithDetail(err, fmt.Sprintf("Scheduled job ID: %s", scheduled.Id))
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", scheduled.HandlerName))
		return "", err
	}

	handlerName := scheduled.HandlerName
	payload := t.resolvePayloadLastRun(scheduled)
	sourceURL := scheduled.SourceUrl

	// Check for existing active job with same source URL (deduplication).
	// No active job is the common answer, not a failure of the check.
	existingJob, err := t.queue.FindActiveJobBySourceAndHandler(sourceURL, handlerName, scheduled.UserId, scheduled.Namespace)
	if err != nil && !errors.Is(err, async.ErrJobNotFound) {
		err = errors.Wrap(err, "failed to check for duplicate job")
		err = errors.WithDetail(err, fmt.Sprintf("Source URL: %s", sourceURL))
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", handlerName))
		return "", err
	}

	if err == nil {
		// 「[Fable 5.1] Job already exists and is active - return existing job ID. A run still」
		// 「[Fable 5.1] queued a whole interval later was never taken: on q the wal-checkpoint」
		// 「[Fable 5.1] run of 2026-11-04 16:31 was found here every hour for three days, and」
		// 「[Fable 5.1] the schedule recorded a completed execution each time. That is said.」
		waited := time.Since(existingJob.CreatedAt)
		if existingJob.Status == async.JobStatusQueued && waited > time.Duration(scheduled.IntervalSeconds)*time.Second {
			t.pulseLog.Warnw("A scheduled run is still queued from an earlier tick; nothing ran",
				"scheduled_job_id", scheduled.Id,
				"handler", handlerName,
				// "so we know what line, like what namespace"
				"namespace", scheduled.Namespace,
				"existing_job_id", existingJob.ID,
				"queued_for", waited.Round(time.Second).String(),
				"interval_seconds", scheduled.IntervalSeconds)
			return existingJob.ID, nil
		}
		t.pulseLog.Debugw("Skipping duplicate job",
			"source_url", sourceURL,
			"handler", handlerName,
			"existing_job_id", existingJob.ID,
			"existing_status", existingJob.Status)
		return existingJob.ID, nil
	}

	// Create async job with handler name and payload
	job, err := async.NewJobWithPayload(
		handlerName,
		sourceURL,
		payload,
		0,
	)
	if err != nil {
		err = errors.Wrap(err, "failed to create async job")
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", handlerName))
		err = errors.WithDetail(err, fmt.Sprintf("Source URL: %s", sourceURL))
		err = errors.WithDetail(err, fmt.Sprintf("Scheduled job ID: %s", scheduled.Id))
		return "", err
	}
	// The run goes where the schedule's creator acted, as them, or is made by
	// no caller, as the schedule says.
	made, err := async.MadeByOf(scheduled.MadeBy)
	if err != nil {
		return "", errors.Wrapf(err, "scheduled job %s (handler %s) says who made it", scheduled.Id, handlerName)
	}
	job.MadeBy = made
	job.UserID = scheduled.UserId
	job.Namespace = scheduled.Namespace

	// Enqueue the job
	if err := t.queue.Enqueue(job); err != nil {
		err = errors.Wrap(err, "failed to enqueue job")
		err = errors.WithDetail(err, fmt.Sprintf("Async job ID: %s", job.ID))
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", handlerName))
		err = errors.WithDetail(err, fmt.Sprintf("Source URL: %s", sourceURL))
		return "", err
	}

	t.pulseLog.Debugw("Enqueued async job",
		"source_url", sourceURL,
		"job_id", job.ID,
		"handler", handlerName,
		"scheduled_job_id", scheduled.Id)

	return job.ID, nil
}

// GetStats returns ticker statistics
func (t *Ticker) GetStats() map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()

	return map[string]any{
		"last_tick_at":      t.lastTickAt,
		"ticks_since_start": t.ticksSinceStart,
		"interval":          t.interval,
	}
}
