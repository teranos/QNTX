package async

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/otlp"
	"github.com/teranos/QNTX/internal/sacred"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

const (
	// MaxOrphanedJobsToRecover limits how many orphaned jobs we'll attempt to recover
	// on startup to prevent overwhelming the system after a crash
	MaxOrphanedJobsToRecover = 1000

	// DefaultWorkerStopTimeout is the default time to wait for workers to checkpoint and exit
	// during graceful shutdown. Can be overridden via WorkerPoolConfig.
	DefaultWorkerStopTimeout = 20 * time.Second

	// DefaultMaxConsecutiveErrors is the threshold for applying exponential backoff
	// when workers encounter repeated errors
	DefaultMaxConsecutiveErrors = 5

	// DefaultMaxBackoff is the maximum duration for exponential backoff
	// when workers encounter consecutive errors
	DefaultMaxBackoff = 30 * time.Second
)

// RateLimiter interface defines rate limiting operations
type RateLimiter interface {
	Allow() error
	Stats() (callsInWindow int, callsRemaining int)
}

// pulseLogger wraps zap.SugaredLogger with special methods for Pulse operations
// Uses different log levels to create visual distinction:
// - DEBUG level → STARTING (Opening operations)
// - WARN level → CLOSING (Closing operations)
// - INFO level → PULSE (general worker/daemon operations)
type pulseLogger struct {
	*zap.SugaredLogger
}

// Starting logs an Opening event - uses DEBUG level for "STARTING" appearance
func (l pulseLogger) Starting(msg string, keysAndValues ...any) {
	l.Debugw(msg, keysAndValues...)
}

// Closing logs a Closing event - uses WARN level for "CLOSING" appearance
func (l pulseLogger) Closing(msg string, keysAndValues ...any) {
	l.Warnw(msg, keysAndValues...)
}

// Pulse logs general Pulse/worker operations - uses INFO level
func (l pulseLogger) Pulse(msg string, keysAndValues ...any) {
	l.Infow(msg, keysAndValues...)
}

// MaxRetries is the maximum number of retry attempts for failed jobs
const MaxRetries = 2

type JobExecutor interface {
	Execute(ctx context.Context, job *Job) error
}

// WorkerPool manages a pool of workers that process async IX jobs
type WorkerPool struct {
	queue         *Queue
	rateLimiter   RateLimiter // Rate limiting (optional - can be nil for tests)
	db            *sql.DB
	cfg           *config.Config
	poolConfig    WorkerPoolConfig // Store pool configuration for graceful start timing
	workers       int
	parentCtx     context.Context // Parent context from which worker context is derived
	ctx           context.Context
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	executor      JobExecutor
	jobsProcessed int         // Track jobs processed for gradual startup
	activeWorkers int         // Track currently active workers (executing jobs)
	startTime     time.Time   // Track when daemon started
	logger        pulseLogger // Structured logger for Pulse operations (shows STARTING/CLOSING levels)
	mu            sync.Mutex
	holds         func() string        // 「[Opus 5.5] Why the machine is not ready for work (AskMachine); nil where nothing says」
	held          string               // 「[Opus 5.5] What holds answered last」
	plugins       Plugins              // 「[Opus 5.5] What starts and stops the plugin a job needs (RunPlugins); nil where nothing does」
	overloaded    func() string        // 「[Opus 5.5] Why the machine wants less done now (RunPlugins)」
	away          map[string]time.Time // 「[Opus 5.5] Until when the jobs of a handler wait for what they ask (away.go)」
	needs         pluginNeeds          // 「[Opus 5.5] Which run for a job, and which cannot be started (plugins.go)」
}

// WorkerPoolConfig contains configuration for the worker pool
type WorkerPoolConfig struct {
	Workers              int            `json:"workers"`                // Number of concurrent workers
	PollInterval         *time.Duration `json:"poll_interval"`          // Poll interval: nil = gradual ramp-up (default), 0 = no polling, positive = fixed interval
	GracefulStartPhase   time.Duration  `json:"graceful_start_phase"`   // Duration of each graceful start phase (default: 5min, test: 10s)
	WorkerStopTimeout    time.Duration  `json:"worker_stop_timeout"`    // Max time to wait for workers to checkpoint and exit (default: 20s)
	MaxConsecutiveErrors int            `json:"max_consecutive_errors"` // Threshold for applying exponential backoff (default: 5)
	MaxBackoff           time.Duration  `json:"max_backoff"`            // Maximum exponential backoff duration (default: 30s)
}

// DefaultWorkerPoolConfig returns sensible defaults
func DefaultWorkerPoolConfig() WorkerPoolConfig {
	return WorkerPoolConfig{
		Workers:              1,                           // Single worker to avoid race conditions initially
		PollInterval:         nil,                         // nil = gradual ramp-up (production default)
		GracefulStartPhase:   5 * time.Minute,             // 5min per phase = 15min total graceful start
		WorkerStopTimeout:    DefaultWorkerStopTimeout,    // 20s for checkpoint completion
		MaxConsecutiveErrors: DefaultMaxConsecutiveErrors, // 5 errors before backoff
		MaxBackoff:           DefaultMaxBackoff,           // 30s maximum backoff
	}
}

// NewWorkerPool creates a new worker pool with an empty handler registry.
// IMPORTANT: Callers must register handlers before calling Start().
//
// Phase 2 (Context Propagation): Worker pool now accepts parent context from server
// instead of creating its own. This enables proper shutdown coordination:
// - Server cancels root context during shutdown
// - Workers detect cancellation via ctx.Done() checks
// - Jobs checkpoint progress and exit cleanly
func NewWorkerPool(db *sql.DB, cfg *config.Config, poolCfg WorkerPoolConfig, logger *zap.SugaredLogger) *WorkerPool {
	return NewWorkerPoolWithContext(context.Background(), db, cfg, poolCfg, logger)
}

// NewWorkerPoolWithContext creates a worker pool with a custom context.
// Useful for tests and situations where you need to control the lifecycle.
// Uses no rate limiter - callers can use NewWorkerPoolWithRegistry for full control.
func NewWorkerPoolWithContext(ctx context.Context, db *sql.DB, cfg *config.Config, poolCfg WorkerPoolConfig, logger *zap.SugaredLogger) *WorkerPool {
	registry := NewHandlerRegistry()
	return NewWorkerPoolWithRegistry(ctx, db, cfg, poolCfg, logger, registry, nil)
}

// NewWorkerPoolWithRegistry creates a worker pool with a custom handler registry.
// Use this when you need to:
// - Register custom job handlers
// - Configure stream broadcasting for WebSocket LLM streaming
// - Override default handler behavior
//
// Note: rateLimiter can be nil for simple setups or tests.
func NewWorkerPoolWithRegistry(ctx context.Context, db *sql.DB, cfg *config.Config, poolCfg WorkerPoolConfig, logger *zap.SugaredLogger, registry *HandlerRegistry, rateLimiter RateLimiter) *WorkerPool {
	// Validate config: PollInterval (if set) must be >= 0 (nil = gradual ramp-up, 0 = no polling, positive = fixed interval)
	if poolCfg.PollInterval != nil && *poolCfg.PollInterval < 0 {
		panic("WorkerPoolConfig.PollInterval must be >= 0")
	}

	// Create child context so we can cancel workers independently if needed
	// But cancellation of parent context will also cancel child
	workerCtx, cancel := context.WithCancel(ctx)

	// Wrap logger with pulse-specific methods
	pLogger := pulseLogger{logger.Named("pulse")}

	// Create executor backed by handler registry
	executor := NewRegistryExecutor(registry, nil) // No fallback - all job types should be registered

	return &WorkerPool{
		queue:       NewQueue(db),
		rateLimiter: rateLimiter,
		db:          db,
		cfg:         cfg,
		poolConfig:  poolCfg, // Store for graceful start timing
		workers:     poolCfg.Workers,
		parentCtx:   ctx, // Store parent context for context recreation
		ctx:         workerCtx,
		cancel:      cancel,
		executor:    executor,
		logger:      pLogger,
	}
}

// "leveraging the resource aware part of Pulse?"
// "so it should, based on Mycelia readings,"
//
// 「[Opus 5.5] AskMachine has the pool ask holds before it takes a job: why the machine is not ready」
// 「[Opus 5.5] for work, empty where it is. Asked of before Start.」
func (wp *WorkerPool) AskMachine(holds func() string) {
	wp.holds = holds
}

// 「[Opus 5.5] WorkHeld is why the machine is given no work now, as AskMachine's holds says it; empty」
// 「[Opus 5.5] where it is ready. For a job that rests between its parts.」
func (wp *WorkerPool) WorkHeld() string {
	if wp.holds == nil {
		return ""
	}
	return wp.holds()
}

// 「[Opus 5.5] machineHolds is whether the machine is not ready for work now, said in the log each」
// 「[Opus 5.5] time that changes.」
func (wp *WorkerPool) machineHolds() bool {
	if wp.holds == nil {
		return false
	}
	why := wp.holds()
	wp.mu.Lock()
	changed := (why == "") != (wp.held == "")
	wp.held = why
	wp.mu.Unlock()
	if changed && why != "" {
		wp.logger.Pulse("Jobs wait until the machine is ready for work", "why", why)
	} else if changed {
		wp.logger.Pulse("The machine is ready for work, and jobs are taken again")
	}
	return why != ""
}

// Start begins processing jobs with the worker pool
// Opening: Recover orphaned jobs before starting workers
func (wp *WorkerPool) Start() {
	wp.mu.Lock()

	// Check if context was cancelled (after Stop()) - if so, create new one
	// This must happen BEFORE spawning workers to avoid races
	select {
	case <-wp.ctx.Done():
		// Context cancelled - create new child context from parent
		wp.ctx, wp.cancel = context.WithCancel(wp.parentCtx)
		wp.logger.Starting("Recreated worker context after previous shutdown")
	default:
		// Context still active
	}

	wp.startTime = time.Now()
	wp.jobsProcessed = 0
	wp.mu.Unlock()

	// Opening: Graceful start - recover jobs orphaned by server crash
	// Workers start either way: a pool that refuses to run because of a stale
	// row is worse than one running beside it. The failure is not quiet.
	if err := wp.recoverOrphanedJobs(); err != nil {
		wp.logger.SugaredLogger.Errorw("Starting with orphaned jobs unrecovered", "error", err)
	}

	// Through sacred and counted there. A worker runs a job's executor, which
	// is somebody else's code; a panic in one used to end the node, and short
	// of that would have left Stop waiting its full timeout on a worker the
	// runtime had already taken.
	for i := 0; i < wp.workers; i++ {
		sacred.GoTracked(&wp.wg, fmt.Sprintf("pulse.worker %d", i), func() { wp.worker(i, false) })
	}
	// "results streaming in real-time"
	// 「[Opus 5.5] One worker more, kept for jobs a person waits on: a job nobody waits on never」
	// 「[Opus 5.5] takes it. On k on 2026-12-08 a search waited ten minutes on the one worker,」
	// 「[Opus 5.5] busy with a quote.landed since before the search was made.」
	sacred.GoTracked(&wp.wg, "pulse.worker waited", func() { wp.worker(wp.workers, true) })
}

// recoverOrphanedJobs finds jobs stuck in "running" state and re-queues them gradually
// This handles ungraceful shutdowns (crash, kill -9, power loss)
//
// Opening Strategy:
// - Re-queue orphaned jobs gradually over 15 minutes (not all at once)
// - Respects pulse budgets and rate limits during recovery
// - Prevents system overload after crash
// - Prioritizes jobs with checkpoints (can resume faster)
func (wp *WorkerPool) recoverOrphanedJobs() error {
	// Find all jobs that are still marked as "running"
	runningStatus := JobStatusRunning
	orphanedJobs, err := wp.queue.store.ListJobs(runningStatus, MaxOrphanedJobsToRecover)
	if err != nil {
		err = errors.Wrap(err, "failed to list running jobs")
		err = errors.WithDetail(err, fmt.Sprintf("Status: %s", runningStatus))
		err = errors.WithDetail(err, fmt.Sprintf("Limit: %d", MaxOrphanedJobsToRecover))
		return err
	}

	if len(orphanedJobs) == 0 {
		return nil // No orphaned jobs
	}

	wp.logger.Starting("Opening - found orphaned jobs from previous crash", "count", len(orphanedJobs))

	// Fail all orphaned jobs immediately. Scheduled jobs will create fresh
	// ones on their next tick. No gradual recovery needed — failing is instant.
	failed := 0
	var stuck []string
	for _, job := range orphanedJobs {
		if err := wp.failOrphanedJob(job); err != nil {
			wp.logger.SugaredLogger.Errorw("Orphaned job could not be cleared and stays running",
				"job_id", job.ID, "error", err)
			stuck = append(stuck, job.ID)
			continue
		}
		failed++
	}
	wp.logger.Starting("Orphaned jobs cleared", "failed", failed, "total", len(orphanedJobs))

	if len(stuck) > 0 {
		return errors.Newf("%d of %d orphaned jobs are still marked running: %v",
			len(stuck), len(orphanedJobs), stuck)
	}
	return nil
}

// OrphanedError is what a job a restart cut off is failed with. The restart
// failed it, not its handler.
const OrphanedError = "orphaned: server restart while running"

// failOrphanedJob marks an orphaned running job as failed so the scheduler
// can create a fresh one on its next tick. Re-queuing orphans is unsafe:
// the job may have partially mutated state before the crash.
func (wp *WorkerPool) failOrphanedJob(job *Job) error {
	job.Status = JobStatusFailed
	job.Error = OrphanedError
	job.Completed = At(time.Now())

	if err := wp.queue.UpdateJob(job); err != nil {
		err = errors.Wrapf(err, "failed to fail orphaned job %s", job.ID)
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", job.ID))
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", job.HandlerName))
		err = errors.WithDetail(err, fmt.Sprintf("Source: %s", job.Source))
		return err
	}

	wp.logger.Starting("Failed orphaned job", "job_id", job.ID, "handler", job.HandlerName)
	return nil
}

// gradualRecovery re-queues orphaned jobs gradually over 15 minutes
// This prevents overwhelming the system after a crash
//
// Warm Start Strategy:
// - Phase 1 (0-10s): Jobs 2-10 at 1 job per second (9 jobs total)
// - Phase 2 (10s-15min): Remaining jobs spread over 15 minutes
// Stop gracefully stops the worker pool
// Closing: Workers checkpoint and exit cleanly on context cancellation
// Uses a configurable timeout (default 20s) to allow jobs to checkpoint without blocking indefinitely
func (wp *WorkerPool) Stop() {
	wp.cancel()

	// Wait for workers to checkpoint and exit (with configurable timeout)
	done := make(chan struct{})
	sacred.Go("pulse.workerPool.awaitStop", func() {
		wp.wg.Wait()
		close(done)
	})

	// As configured: DefaultWorkerPoolConfig says 20s, and 0 waits for nobody.
	timeout := wp.poolConfig.WorkerStopTimeout
	select {
	case <-done:
		wp.logger.Pulse("WorkerPool.Stop() complete - all workers exited cleanly")
	case <-time.After(timeout):
		wp.logger.Closing("WorkerPool.Stop() timeout - workers may still be checkpointing", "timeout", timeout)
		// Workers will continue checkpointing in background, but we return to avoid blocking shutdown
	}
}

// worker processes jobs from the queue
func (wp *WorkerPool) worker(id int, waited bool) {
	// Start with slow ramp-up: 1 second between jobs (or PollInterval if configured)
	interval := wp.intervalOf(waited)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Error backoff state
	errorCount := 0
	maxConsecutiveErrors := wp.poolConfig.MaxConsecutiveErrors
	backoffDuration := time.Second
	maxBackoff := wp.poolConfig.MaxBackoff

	for {
		select {
		case <-wp.ctx.Done():
			return
		case <-ticker.C:
			// 「[Opus 5.5] A tick takes jobs until none is queued, not one: on q one job per worker」
			// 「[Opus 5.5] per five seconds held GitHub's deliveries 1h55m behind, and the quote loop」
			// 「[Opus 5.5] read a pull request only after it had merged. The interval is how long an」
			// 「[Opus 5.5] empty queue waits, and a job put back does not take the worker again.」
			for {
				ran, err := wp.takeNext(waited)
				if err != nil {
					// 「[Opus 5.5] Check if error is due to shutdown (context cancelled or database closed)」
					select {
					case <-wp.ctx.Done():
						// 「[Opus 5.5] Context cancelled - exit silently without logging」
						return
					default:
						// 「[Opus 5.5] Check if error is due to database being closed during shutdown」
						if errors.Is(err, sql.ErrConnDone) {
							// 「[Opus 5.5] Database closed during shutdown - exit silently」
							return
						}
						// 「[Opus 5.5] Real error - log it and apply backoff」
						errorCount++
						wp.logger.SugaredLogger.Errorw("Worker error processing job",
							"worker_id", id,
							"error", err,
							"consecutive_errors", errorCount)

						// 「[Opus 5.5] Apply exponential backoff after multiple consecutive errors」
						if errorCount >= maxConsecutiveErrors {
							wp.logger.SugaredLogger.Warnw("Worker backing off due to consecutive errors",
								"worker_id", id,
								"backoff", backoffDuration,
								"consecutive_errors", errorCount)
							time.Sleep(backoffDuration)
							// 「[Opus 5.5] Exponential backoff: double each time, cap at maxBackoff」
							backoffDuration = min(backoffDuration*2, maxBackoff)
						}
					}
				} else {
					// 「[Opus 5.5] Success - reset error backoff」
					if errorCount > 0 {
						wp.logger.SugaredLogger.Infow("Worker recovered from errors",
							"worker_id", id,
							"previous_error_count", errorCount)
					}
					errorCount = 0
					backoffDuration = time.Second
				}
				if err != nil || !ran {
					break
				}
				select {
				case <-wp.ctx.Done():
					return
				default:
				}
			}

			// Update ticker interval based on startup phase
			newInterval := wp.intervalOf(waited)
			if newInterval != interval {
				ticker.Reset(newInterval)
				interval = newInterval
			}
		}
	}
}

// 「[Opus 5.5] waitedInterval is how long the worker kept for jobs a person waits on goes」
// 「[Opus 5.5] between looks while none is queued: what a person waits on starts within it.」
const waitedInterval = 300 * time.Millisecond

// 「[Opus 5.5] intervalOf is a worker's interval: the kept worker's never longer than waitedInterval.」
func (wp *WorkerPool) intervalOf(waited bool) time.Duration {
	interval := wp.getWorkerInterval()
	if waited && (interval <= 0 || interval > waitedInterval) {
		return waitedInterval
	}
	return interval
}

// getWorkerInterval returns the current worker polling interval
// Starts at 1 second for gradual ramp-up, increases to 5 seconds after warmup
// If PollInterval is explicitly configured, use that instead of gradual ramp-up
func (wp *WorkerPool) getWorkerInterval() time.Duration {
	wp.mu.Lock()
	defer wp.mu.Unlock()

	// If PollInterval is set (not nil), use that value directly
	// nil = gradual ramp-up (default), 0 = no polling, positive = fixed interval
	if wp.poolConfig.PollInterval != nil {
		return *wp.poolConfig.PollInterval
	}

	// PollInterval is nil: use gradual ramp-up logic for production
	// Warmup period: first 20 jobs OR first 2 minutes, use 1-second intervals
	elapsed := time.Since(wp.startTime)
	if wp.jobsProcessed < 20 || elapsed < 2*time.Minute {
		return 1 * time.Second // Slow startup
	}

	// After warmup, use normal 5-second interval
	return 5 * time.Second
}

// 「[Opus 5.5] processNextJob takes the next job, if one is queued, and runs it.」
func (wp *WorkerPool) processNextJob() error {
	_, err := wp.takeNext(false)
	return err
}

// 「[Opus 5.5] takeNext is processNextJob saying whether a job ran to its end, completed or」
// 「[Opus 5.5] failed. A job put back on the queue, paused, or none queued did not run.」
func (wp *WorkerPool) takeNext(waited bool) (ran bool, err error) {
	// Check if worker pool is shutting down
	select {
	case <-wp.ctx.Done():
		return false, nil // Graceful shutdown - don't process new jobs
	default:
		// Continue processing
	}

	// Dequeue next job
	// 「[Opus 5.5] While the machine is not ready for work, only what a person waits on is taken (#70).」
	dequeue := wp.queue.Dequeue
	if waited || wp.machineHolds() {
		dequeue = wp.queue.DequeueWaited
	}
	job, err := dequeue(append(wp.handlersHeld(), wp.handlersAway()...)...)
	if errors.Is(err, ErrJobNotFound) {
		// No jobs available
		return false, nil
	}
	if err != nil {
		err = errors.Wrap(err, "failed to dequeue job")
		return false, err
	}

	// Rate limiting prevents API violations
	if paused, err := wp.checkRateLimit(job); paused || err != nil {
		if err != nil {
			err = errors.Wrapf(err, "rate limit check failed for job %s", job.ID)
			err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", job.ID))
			err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", job.HandlerName))
			err = errors.WithDetail(err, fmt.Sprintf("Source: %s", job.Source))
			return false, err
		}
		return false, nil // Job paused, no error
	}

	// Update pulse state with current rate stats
	wp.updateJobPulseState(job)

	// Track job for gradual startup
	wp.mu.Lock()
	wp.jobsProcessed++
	wp.mu.Unlock()

	// Check if parent job was deleted before executing child task
	if job.ParentJobID != "" {
		parent, err := wp.queue.GetJob(job.ParentJobID)
		if err != nil {
			// Parent was deleted - cancel this child task
			job.Cancel("parent job deleted")
			return true, errors.Wrapf(wp.queue.UpdateJob(job), "failed to update cancelled child job %s (parent deleted)", job.ID)
		}
		if parent.Status == JobStatusFailed || parent.Status == JobStatusCancelled {
			// Parent failed or was cancelled - cancel this child task
			job.Cancel(fmt.Sprintf("parent job %s", parent.Status))
			return true, errors.Wrapf(wp.queue.UpdateJob(job), "failed to update child job %s (parent %s %s)", job.ID, job.ParentJobID, parent.Status)
		}
	}

	// Track active worker count (increment before execution, decrement after)
	wp.mu.Lock()
	wp.activeWorkers++
	wp.mu.Unlock()
	defer func() {
		wp.mu.Lock()
		wp.activeWorkers--
		wp.mu.Unlock()
	}()

	// Execute the job — write structured logs to task_logs for observability
	execStart := time.Now()
	span, execCtx := wp.startJobSpan(job)
	defer wp.finishJobSpan(span, job)
	// 「[Fable 5.1] Deferred after, so it runs before: the OpenTelemetry span reads」
	// 「[Fable 5.1] how the execution ended off the Sentry span while it is open.」
	defer finishOTelJobSpan(execCtx, span, job)
	wp.writeTaskLog(job.ID, job.HandlerName, "info", fmt.Sprintf("Starting %s", job.HandlerName))

	// 「[Opus 5.5] A job cancelled while it runs has this context ended (Queue.CancelJob).」
	execCtx, stop := context.WithCancel(execCtx)
	defer stop()
	defer wp.queue.Running(job.ID, stop)()
	executed := wp.execute(execCtx, job)
	if wp.queue.Cancelled(job.ID) {
		execDur := time.Since(execStart)
		wp.writeTaskLog(job.ID, job.HandlerName, "info", fmt.Sprintf("Cancelled after %dms", execDur.Milliseconds()))
		markSpan(span, sentry.SpanStatusCanceled, "cancelled")
		return true, nil
	}
	if errors.Is(executed, errGivenBack) {
		markSpan(span, sentry.SpanStatusAborted, "given_back")
		job.Status, job.UpdatedAt = JobStatusQueued, time.Now()
		return false, errors.Wrapf(wp.queue.UpdateJob(job), "job %s was not put back on the queue", job.ID)
	}
	if errors.Is(executed, ErrAway) && wp.ctx.Err() == nil {
		wp.wentAway(job.HandlerName, executed)
		wp.writeTaskLog(job.ID, job.HandlerName, "warn", fmt.Sprintf("Waits again after %dms: %s", time.Since(execStart).Milliseconds(), executed))
		markSpan(span, sentry.SpanStatusUnavailable, "waits_for_an_answer")
		job.Status, job.UpdatedAt = JobStatusQueued, time.Now()
		return false, errors.Wrapf(wp.queue.UpdateJob(job), "job %s was not put back on the queue", job.ID)
	}
	wp.answered(job.HandlerName)
	if err := executed; err != nil {
		execDur := time.Since(execStart)
		wp.writeTaskLog(job.ID, job.HandlerName, "error", fmt.Sprintf("Failed after %dms: %s", execDur.Milliseconds(), err))
		// Closing: Check if error is due to context cancellation
		select {
		case <-wp.ctx.Done():
			// Context was cancelled - requeue job with checkpoint intact (don't fail it)
			wp.logger.Closing("Job cancelled during execution, re-queuing with checkpoint", "job_id", job.ID)
			markSpan(span, sentry.SpanStatusAborted, "requeued_shutdown")
			job.Status, job.UpdatedAt = JobStatusQueued, time.Now()
			if updateErr := wp.queue.UpdateJob(job); updateErr != nil {
				wp.logger.SugaredLogger.Errorw("Failed to re-queue cancelled job", "job_id", job.ID, "error", updateErr)
			}
			return false, nil // Return nil to avoid logging as error
		default:
			// 「[Fable 5.1] Handler not registered yet (e.g. plugins still loading) — re-queue,」
			// 「[Fable 5.1] touched, so it stands behind every other queued job. A handler that」
			// 「[Fable 5.1] has not registered within HandlerGrace of the job's creation is not」
			// 「[Fable 5.1] loading; the job fails below, with that as its error, instead of」
			// 「[Fable 5.1] being taken again forever. On q, plugin.update had no handler since」
			// 「[Fable 5.1] 2026-10-01 and its one queued row held the worker.」
			if errors.Is(err, ErrHandlerNotRegistered) && time.Since(job.CreatedAt) < HandlerGrace {
				wp.logger.SugaredLogger.Debugw("Handler not registered yet, re-queuing job",
					"job_id", job.ID, "handler", job.HandlerName)
				markSpan(span, sentry.SpanStatusUnavailable, "requeued_no_handler")
				job.Status, job.UpdatedAt = JobStatusQueued, time.Now()
				if updateErr := wp.queue.UpdateJob(job); updateErr != nil {
					wp.logger.SugaredLogger.Errorw("Failed to re-queue job for missing handler",
						"job_id", job.ID, "error", updateErr)
				}
				return false, nil
			}
			// Real error - fail the job
			markSpan(span, sentry.SpanStatusInternalError, "failed")
			span.SetData("error", err.Error())
			return true, errors.Wrapf(wp.queue.FailJob(job.ID, err), "failed to mark job %s as failed (handler: %s)", job.ID, job.HandlerName)
		}
	}

	// Mark job as completed
	execDur := time.Since(execStart)
	markSpan(span, sentry.SpanStatusOK, "completed")
	wp.writeTaskLog(job.ID, job.HandlerName, "info", fmt.Sprintf("Completed in %dms", execDur.Milliseconds()))
	return true, errors.Wrapf(wp.queue.CompleteJob(job.ID), "failed to mark job %s as completed (handler: %s)", job.ID, job.HandlerName)
}

// startJobSpan opens the span that covers one handler execution, and returns
// the context the handler runs under.
//
// This is the same duration writeTaskLog already records, with one difference
// that decides what can be asked of it: here it is a number. "Completed in
// 4821ms" in a log message answers one run; a span answers p95 per handler
// across every node, without anything parsing prose to get there.
//
// The hub is cloned per job because workers run concurrently and a span is set
// on the hub's scope — one shared hub would have two workers writing the same
// field. The context is derived from wp.ctx, so shutdown still reaches the
// handler, and any span a handler starts from it nests here rather than
// arriving as a root of its own.
//
// With tracing off this costs a hub clone and a struct: the SDK drops the span
// at sample() before it measures anything.
func (wp *WorkerPool) startJobSpan(job *Job) (*sentry.Span, context.Context) {
	ctx := sentry.SetHubOnContext(wp.ctx, sentry.CurrentHub().Clone())

	// The op is what the Trace Explorer groups on, so it names the shape of the
	// work — a queue consumer — and the handler rides as the description. A
	// handler per op would be one group per handler and no way to ask about
	// Pulse as a whole.
	// continueFrom is what makes a child job's execution land in its
	// parent's trace rather than as a root of its own. A job with nothing
	// stored — every job enqueued outside a span, and every row written before
	// the trace columns existed — passes an empty header, which the SDK reads
	// as no cause to inherit and leaves the span head of its own trace.
	cause := continueFrom(job.TraceContext, job.TraceBaggage)
	// "Where is all of our spans usage going towards?"
	// 「[Opus 5.5] When the spans OTLP ships go to Sentry's own ingest, the job's」
	// 「[Opus 5.5] OpenTelemetry span is its one span there: it continues the trace the」
	// 「[Opus 5.5] row holds, and the Sentry transaction continues under it unsent. Its」
	// 「[Opus 5.5] scope still links a job's errors to that trace, and a routine job is」
	// 「[Opus 5.5] dropped as a whole once it ended (otlp.DropRoutine).」
	unsent := false
	if otlp.SaidIsSentry() {
		if own, recording := startOTelRootJobSpan(ctx, job); recording {
			traceparent, _ := traceparentOf(own)
			ctx, cause, unsent = own, continueFrom(traceparent, job.TraceBaggage), true
		}
	}
	options := []sentry.SpanOption{
		sentry.WithOpName("queue.process"),
		sentry.WithDescription(job.HandlerName),
		sentry.WithTransactionSource(sentry.SourceTask),
		cause,
	}
	if unsent {
		options = append(options, sentry.WithSpanSampled(sentry.SampledFalse))
	}
	span := sentry.StartTransaction(ctx, job.HandlerName, options...)

	span.SetData("messaging.message.id", job.ID)
	span.SetData("messaging.destination.name", job.HandlerName)
	span.SetData("job.source", job.Source)
	span.SetData("job.retry_count", job.RetryCount)
	span.SetData("job.progress_total", job.Progress.Total)
	if job.ParentJobID != "" {
		// The causality Stage 2 will carry as a real parent span. Until then it
		// is an attribute you can filter a flat list by.
		span.SetData("job.parent_job_id", job.ParentJobID)
	}
	if job.PluginVersion != "" {
		span.SetData("job.plugin_version", job.PluginVersion)
	}

	// Leave this span on the row. A child of this job is often created in
	// another process — a plugin calling back over gRPC with only a parent id —
	// where this span cannot be reached. The row is where that child looks.
	//
	// Only when the span is actually sampled: with tracing off there is nothing
	// worth a write, and every job would pay for an UPDATE nobody reads.
	// 「[Fable 5.1] Or when the OpenTelemetry span is recorded: a child then inherits」
	// 「[Fable 5.1] this trace id whether or not Sentry sampled it.」
	if unsent {
		ctx = span.Context()
	} else {
		ctx = startOTelJobSpan(span, job)
	}
	if span.Sampled == sentry.SampledTrue || recordingOTel(ctx) {
		traceparent, bag := traceparentOf(ctx)
		if err := wp.queue.store.SetExecutionTrace(job.ID, traceparent, bag); err != nil {
			wp.logger.SugaredLogger.Warnw("Execution trace not recorded; children of this job will start their own traces",
				"job_id", job.ID, "handler", job.HandlerName, "error", err)
		}
	}

	return span, ctx
}

// finishJobSpan closes the span, reading the fields the handler moved while it
// ran. Progress is written through the same *Job the executor was given, so it
// is only true once it has returned.
func (wp *WorkerPool) finishJobSpan(span *sentry.Span, job *Job) {
	span.SetData("job.progress_current", job.Progress.Current)
	span.Finish()
}

// markSpan records how the execution ended. The status is what Sentry counts a
// failure rate from; the outcome is ours, because "re-queued because plugins
// had not finished loading" and "the handler returned an error" are both
// not-OK and are not the same thing to look at.
func markSpan(span *sentry.Span, status sentry.SpanStatus, outcome string) {
	span.Status = status
	span.SetData("pulse.outcome", outcome)
}

// checkRateLimit verifies the rate limit and pauses the job if exceeded.
// Returns true if job was paused (caller should return), false to continue.
func (wp *WorkerPool) checkRateLimit(job *Job) (paused bool, err error) {
	// If no rate limiter configured, skip rate limiting (tests, simple setups)
	if wp.rateLimiter == nil {
		return false, nil
	}

	if err := wp.rateLimiter.Allow(); err != nil {
		if pauseErr := wp.queue.PauseJob(job.ID, "rate_limited"); pauseErr != nil {
			pauseErr = errors.Wrapf(pauseErr, "failed to pause job %s", job.ID)
			pauseErr = errors.WithDetail(pauseErr, fmt.Sprintf("Job ID: %s", job.ID))
			pauseErr = errors.WithDetail(pauseErr, fmt.Sprintf("Handler: %s", job.HandlerName))
			pauseErr = errors.WithDetail(pauseErr, fmt.Sprintf("Pause reason: rate_limited"))
			return false, pauseErr
		}
		// Log rate limit status for visibility
		callsInWindow, callsRemaining := wp.rateLimiter.Stats()
		wp.logger.SugaredLogger.Infow("Rate limit reached - job paused",
			"job_id", job.ID,
			"calls_in_window", callsInWindow,
			"calls_total", callsInWindow+callsRemaining,
			"calls_remaining", callsRemaining,
			"reason", "rate_limited")
		return true, nil
	}
	return false, nil
}

// updateJobPulseState updates the job with current rate limiter stats.
func (wp *WorkerPool) updateJobPulseState(job *Job) {
	// If no rate limiter is configured, skip pulse state updates (tests, simple setups)
	if wp.rateLimiter == nil {
		return
	}

	callsInWindow, callsRemaining := wp.rateLimiter.Stats()
	job.UpdatePulseState(PulseState{
		CallsThisMinute: callsInWindow,
		CallsRemaining:  callsRemaining,
		IsPaused:        false,
		PauseReason:     "",
	})
	if err := wp.queue.UpdateJob(job); err != nil {
		wp.logger.SugaredLogger.Errorw("Job pulse state is stale; rate numbers will not move",
			"job_id", job.ID, "error", err)
	}
}

// writeTaskLog writes a structured log entry to task_logs for observability.
// Every handler execution gets automatic start/complete/fail logs without
// the handler needing to know about task_logs.
func (wp *WorkerPool) writeTaskLog(jobID, stage, level, message string) {
	_, err := wp.db.Exec(
		`INSERT INTO task_logs (job_id, stage, timestamp, level, message) VALUES (?, ?, ?, ?, ?)`,
		jobID, stage, time.Now().Format(time.RFC3339), level, message,
	)
	if err != nil {
		wp.logger.SugaredLogger.Errorw("Task log lost; this stage will be missing from the job's record",
			"job_id", jobID, "stage", stage, "level", level, "error", err)
	}
}

// GetQueue returns the job queue (useful for enqueuing jobs)
func (wp *WorkerPool) GetQueue() *Queue {
	return wp.queue
}

// Workers returns the number of concurrent workers configured for this pool
func (wp *WorkerPool) Workers() int {
	return wp.workers
}

// Registry returns the handler registry for registering custom job handlers.
// Use this to register handlers before calling Start():
//
//	pool := async.NewWorkerPool(db, cfg, poolCfg, logger)
//	role.RegisterRoleHandlers(pool.Registry(), db, cfg, nil)
//	pool.Start()
func (wp *WorkerPool) Registry() *HandlerRegistry {
	if registryExec, ok := wp.executor.(*RegistryExecutor); ok {
		return registryExec.registry
	}
	return nil
}
