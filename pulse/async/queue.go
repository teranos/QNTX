package async

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/teranos/QNTX/ats/identity"
	errors "github.com/teranos/sacred-error"
)

const (
	// MaxJobsLimit is the maximum number of jobs that can be queued
	MaxJobsLimit = 10000
	// SubscriberChannelBufferSize is the buffer size for subscriber channels
	SubscriberChannelBufferSize = 100
)

type Queue struct {
	store       *Store
	mu          sync.RWMutex
	subscribers []chan *Job // Channels to notify of job updates
	counted     heldCounts  // The last count by status, held for CountsHeldFor
	running     runningJobs // What ends each running job's context, by job id
	round       []string    // The handlers whose turn this round was, under mu
}

// "[esc] cancelling it"
//
// 「[Opus 5.5] runningJobs is what ends the context of each job a worker is executing」
// 「[Opus 5.5] now, so a job cancelled while it runs is told so through the context its」
// 「[Opus 5.5] handler already checks.」
type runningJobs struct {
	mu     sync.Mutex
	cancel map[string]context.CancelFunc
}

// 「[Opus 5.5] Running holds what ends a job's context while a worker executes it; the」
// 「[Opus 5.5] answer lets it go once the handler returned.」
func (q *Queue) Running(id string, cancel context.CancelFunc) (done func()) {
	q.running.mu.Lock()
	defer q.running.mu.Unlock()
	if q.running.cancel == nil {
		q.running.cancel = map[string]context.CancelFunc{}
	}
	q.running.cancel[id] = cancel
	return func() {
		q.running.mu.Lock()
		defer q.running.mu.Unlock()
		delete(q.running.cancel, id)
	}
}

// 「[Opus 5.5] CancelJob ends a job that has not ended: queued, paused or running. It is」
// 「[Opus 5.5] kept as cancelled with the reason, and a running one has its context ended.」
// 「[Opus 5.5] A job that already ended is refused, with how it ended.」
func (q *Queue) CancelJob(id string, reason string) error {
	q.mu.Lock()
	job, err := q.store.GetJob(id)
	if err != nil {
		q.mu.Unlock()
		return errors.Wrapf(err, "failed to cancel job %s", id)
	}
	if job.Status == JobStatusCompleted || job.Status == JobStatusFailed || job.Status == JobStatusCancelled {
		q.mu.Unlock()
		err := errors.Newf("job %s already ended: %s", id, job.Status)
		return errors.WithDetail(err, fmt.Sprintf("Handler: %s", job.HandlerName))
	}
	job.Cancel(reason)
	if err := q.store.UpdateJob(job); err != nil {
		q.mu.Unlock()
		err = errors.Wrapf(err, "failed to cancel job %s", id)
		return errors.WithDetail(err, fmt.Sprintf("Handler: %s", job.HandlerName))
	}
	q.forgetCounts()
	q.notifySubscribers(job)
	q.mu.Unlock()
	q.running.mu.Lock()
	cancel := q.running.cancel[id]
	q.running.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

// 「[Opus 5.5] Cancelled is whether a job was cancelled: what its handler answers after」
// 「[Opus 5.5] that changes nothing of how it ended.」
func (q *Queue) Cancelled(id string) bool {
	job, err := q.GetJob(id)
	return err == nil && job.Status == JobStatusCancelled
}

// "it has to be a place where we do like a stupid query"

// CountsHeldFor is how long one count by status answers for. The status
// broadcaster asks twice a second when the queue is busy, the ticker and the
// system metrics ask too, and each ask was a GROUP BY over every job the queue
// ever ran: 162 slow ones an hour on q, 18.8 s the slowest. A badge five
// seconds behind is a badge; the table walked every second is the outage.
const CountsHeldFor = 5 * time.Second

// heldCounts is a count by status and when it was taken.
type heldCounts struct {
	mu     sync.Mutex
	at     time.Time
	counts map[JobStatus]int
}

// countByStatus is the store's count, taken again once the held one is older
// than CountsHeldFor or forgotten by a write.
func (q *Queue) countByStatus() (map[JobStatus]int, error) {
	q.counted.mu.Lock()
	defer q.counted.mu.Unlock()
	if q.counted.counts != nil && time.Since(q.counted.at) < CountsHeldFor {
		return q.counted.counts, nil
	}
	counts, err := q.store.CountByStatus()
	if err != nil {
		return nil, err
	}
	q.counted.counts, q.counted.at = counts, time.Now()
	return counts, nil
}

// forgetCounts drops the held count: a write changed what it says.
func (q *Queue) forgetCounts() {
	q.counted.mu.Lock()
	q.counted.counts = nil
	q.counted.mu.Unlock()
}

// NewQueue creates a new job queue
func NewQueue(db *sql.DB) *Queue {
	return &Queue{
		store:       NewStore(db),
		subscribers: make([]chan *Job, 0),
	}
}

// Enqueue adds a new job to the queue.
//
// The job carries whatever cause it was already given. Use EnqueueContext from
// inside a span — a running handler is one — to have the job inherit it.
func (q *Queue) Enqueue(job *Job) error {
	return q.EnqueueContext(context.Background(), job)
}

// EnqueueContext adds a job to the queue and stamps the span in ctx onto it, so
// that when a worker runs the job — later, on another goroutine, after the span
// that caused it is long finished — the execution continues that trace instead
// of appearing in Sentry with no cause.
//
// This is the whole of how a trace crosses the queue: written here, read in
// startJobSpan. No span in ctx means nothing is stamped, which is the honest
// answer for a job nothing in particular asked for.
func (q *Queue) EnqueueContext(ctx context.Context, job *Job) error {
	if traceparent, bag := traceparentOf(ctx); traceparent != "" {
		job.TraceContext = traceparent
		job.TraceBaggage = bag
	}

	// No span here, but a named parent, is the shape of a child created in
	// another process: a plugin calling back over gRPC holds the parent's id
	// and nothing else. The parent left its execution span on its row for
	// exactly this, so the causality already in the database is enough.
	//
	// A parent that cannot be read costs the trace and nothing else. Refusing
	// the child here would be a new way for enqueue to fail, and a child whose
	// parent is gone is a case the worker already rules on: it cancels it at
	// execution, naming the parent. Losing the trace shows up as a child that
	// starts its own, which is the visible version of the same fact.
	if job.TraceContext == "" && job.ParentJobID != "" {
		if parent, err := q.store.GetJob(job.ParentJobID); err == nil {
			job.TraceContext = parent.ExecTraceContext
			job.TraceBaggage = parent.ExecTraceBaggage
		}
	}

	// 「[Opus 5.5] A job no handler name could ever run is refused here, where its caller」
	// 「[Opus 5.5] hears it; one sent with no id is given one, so it can be addressed (#832).」
	if job.HandlerName == "" {
		return errors.Newf("a job with no handler name cannot run (source %q)", job.Source)
	}
	if job.ID == "" {
		id, err := identity.GenerateJobID(job.HandlerName, job.Source)
		if err != nil {
			return errors.Wrapf(err, "a job for %s came with no id, and none was made", job.HandlerName)
		}
		job.ID = id
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	if err := q.store.CreateJob(job); err != nil {
		err = errors.Wrap(err, "failed to enqueue job")
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", job.ID))
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", job.HandlerName))
		err = errors.WithDetail(err, fmt.Sprintf("Source: %s", job.Source))
		return err
	}

	// Notify subscribers of new job
	q.notifySubscribers(job)

	return nil
}

// Dequeue gets the next queued job and marks it as running
//
// 「[Opus 5.5] Jobs of the handlers in except are left queued.」
func (q *Queue) Dequeue(except ...string) (*Job, error) {
	return q.dequeue(func() (*Job, error) { return q.next(except) })
}

// "so some plugins, or maybe even all, are more like workoalds we treat somewhat equally,"
//
// 「[Opus 5.5] next is the job a person waits on, and where there is none the one whose handler's turn」
// 「[Opus 5.5] it is: each handler with a job queued has one a round, its longest untouched. On k on」
// 「[Opus 5.5] 2026-12-19 a start left 153 folders of a vault, and the wal-checkpoint, a push and the」
// 「[Opus 5.5] pictures of every note stood behind all of them.」
func (q *Queue) next(except []string) (*Job, error) {
	job, err := q.store.OldestWaited(except...)
	if !errors.Is(err, ErrJobNotFound) {
		return job, err
	}
	job, err = q.store.OldestQueued(append(slices.Clone(except), q.round...)...)
	if errors.Is(err, ErrJobNotFound) && len(q.round) > 0 {
		q.round = nil
		job, err = q.store.OldestQueued(except...)
	}
	if err == nil {
		q.round = append(q.round, job.HandlerName)
	}
	return job, err
}

// 「[Opus 5.5] DequeueWaited is Dequeue of the jobs a person waits on alone.」
func (q *Queue) DequeueWaited(except ...string) (*Job, error) {
	return q.dequeue(func() (*Job, error) { return q.store.OldestWaited(except...) })
}

func (q *Queue) dequeue(next func() (*Job, error)) (*Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	// "we also need to fix the actual issue, why is pulse failing in the first place"
	//
	// 「[Fable 5.1] The oldest queued job, not the newest: ListJobs reads newest first, and a」
	// 「[Fable 5.1] worker that dequeued from it starved whatever was not taken at once.」
	job, err := next()
	if err != nil {
		if errors.Is(err, ErrJobNotFound) {
			return nil, err
		}
		return nil, errors.Wrap(err, "failed to get queued jobs")
	}
	job.Start()

	if err := q.store.UpdateJob(job); err != nil {
		err = errors.Wrap(err, "failed to mark job as running")
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", job.ID))
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", job.HandlerName))
		err = errors.WithDetail(err, fmt.Sprintf("Source: %s", job.Source))
		return nil, err
	}

	// Notify subscribers of job update
	q.notifySubscribers(job)

	return job, nil
}

// GetJob retrieves a job by ID
func (q *Queue) GetJob(id string) (*Job, error) {
	q.mu.RLock()
	defer q.mu.RUnlock()

	return q.store.GetJob(id)
}

// UpdateJob updates a job's state
func (q *Queue) UpdateJob(job *Job) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if err := q.store.UpdateJob(job); err != nil {
		err = errors.Wrap(err, "failed to update job")
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", job.ID))
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", job.HandlerName))
		err = errors.WithDetail(err, fmt.Sprintf("Status: %s", job.Status))
		return err
	}

	// Notify subscribers of job update
	q.notifySubscribers(job)

	return nil
}

// PauseJob pauses a running job
func (q *Queue) PauseJob(id string, reason string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	job, err := q.store.GetJob(id)
	if err != nil {
		err = errors.Wrapf(err, "failed to pause job %s", id)
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", id))
		err = errors.WithDetail(err, fmt.Sprintf("Pause reason: %s", reason))
		return err
	}

	if job.Status != JobStatusRunning {
		err := errors.Newf("job %s is not running (status: %s)", id, job.Status)
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", id))
		err = errors.WithDetail(err, fmt.Sprintf("Current status: %s", job.Status))
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", job.HandlerName))
		return err
	}

	job.Pause(reason)

	if err := q.store.UpdateJob(job); err != nil {
		err = errors.Wrap(err, "failed to pause job")
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", job.ID))
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", job.HandlerName))
		err = errors.WithDetail(err, fmt.Sprintf("Pause reason: %s", reason))
		return err
	}

	// Notify subscribers of job update
	q.notifySubscribers(job)

	return nil
}

// ResumeJob resumes a paused job
func (q *Queue) ResumeJob(id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	job, err := q.store.GetJob(id)
	if err != nil {
		err = errors.Wrapf(err, "failed to resume job %s", id)
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", id))
		return err
	}

	if job.Status != JobStatusPaused {
		err := errors.Newf("job %s is not paused (status: %s)", id, job.Status)
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", id))
		err = errors.WithDetail(err, fmt.Sprintf("Current status: %s", job.Status))
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", job.HandlerName))
		return err
	}

	job.Resume()

	if err := q.store.UpdateJob(job); err != nil {
		err = errors.Wrap(err, "failed to resume job")
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", job.ID))
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", job.HandlerName))
		return err
	}

	// Notify subscribers of job update
	q.notifySubscribers(job)

	return nil
}

// CompleteJob marks a job as completed and cancels any orphaned children
func (q *Queue) CompleteJob(id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	job, err := q.store.GetJob(id)
	if err != nil {
		err = errors.Wrapf(err, "failed to complete job %s", id)
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", id))
		return err
	}

	job.Complete()

	if err := q.store.UpdateJob(job); err != nil {
		err = errors.Wrap(err, "failed to complete job")
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", job.ID))
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", job.HandlerName))
		err = errors.WithDetail(err, fmt.Sprintf("Source: %s", job.Source))
		return err
	}

	// Notify subscribers of job update
	q.notifySubscribers(job)

	// DO NOT cancel children on successful completion - child jobs are the output of parent jobs
	// (e.g., vacancies scraper creates JD ingestion jobs that should continue processing)
	// Children are only cancelled when parent is explicitly deleted by user (see DeleteJobWithChildren)

	return nil
}

// FailJob marks a job as failed with an error and cancels any orphaned children
func (q *Queue) FailJob(id string, jobErr error) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	job, err := q.store.GetJob(id)
	if err != nil {
		err = errors.Wrapf(err, "failed to mark job %s as failed", id)
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", id))
		return err
	}

	job.Fail(jobErr)

	if err := q.store.UpdateJob(job); err != nil {
		err = errors.Wrap(err, "failed to mark job as failed")
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", job.ID))
		err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", job.HandlerName))
		err = errors.WithDetail(err, fmt.Sprintf("Source: %s", job.Source))

		// Preserve structured details from original job error
		if details := errors.GetAllDetails(jobErr); len(details) > 0 {
			for _, detail := range details {
				err = errors.WithDetail(err, detail)
			}
		}
		// Also include the error message itself
		err = errors.WithDetail(err, fmt.Sprintf("Job error: %s", jobErr.Error()))
		return err
	}

	// Notify subscribers of job update
	q.notifySubscribers(job)

	// DO NOT cancel children on failure - child jobs are independent work that should continue
	// (e.g., if vacancies scraper fails after creating some JD jobs, those jobs should still process)
	// Children are only cancelled when parent is explicitly deleted by user (see DeleteJobWithChildren)

	return nil
}

// DeleteJobWithChildren deletes a job and cancels/fails all its child tasks
// This ensures that when a parent job is deleted, all associated scoring tasks are stopped
func (q *Queue) DeleteJobWithChildren(jobID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	// Get all child tasks for this parent job
	children, err := q.store.ListTasksByParent(jobID)
	if err != nil {
		err = errors.Wrapf(err, "failed to list child tasks for job %s", jobID)
		err = errors.WithDetail(err, fmt.Sprintf("Parent job ID: %s", jobID))
		return err
	}

	// Cancel each child task based on its current status
	for _, child := range children {
		switch child.Status {
		case JobStatusQueued, JobStatusRunning, JobStatusPaused:
			// Queued tasks are cancelled immediately (they haven't started yet),
			// running ones too (workers will detect parent deletion), and so are paused ones.
			child.Cancel("parent job deleted")
			if err := q.store.UpdateJob(child); err != nil {
				err = errors.Wrapf(err, "failed to cancel child task %s", child.ID)
				err = errors.WithDetail(err, fmt.Sprintf("Child job ID: %s", child.ID))
				err = errors.WithDetail(err, fmt.Sprintf("Parent job ID: %s", jobID))
				err = errors.WithDetail(err, fmt.Sprintf("Handler: %s", child.HandlerName))
				return err
			}
			q.notifySubscribers(child)

			// JobStatusCompleted, JobStatusFailed, JobStatusCancelled: leave them as-is for history
		}
	}

	// Now delete the parent job from database
	q.forgetCounts()
	if err := q.store.DeleteJob(jobID); err != nil {
		err = errors.Wrapf(err, "failed to delete parent job %s", jobID)
		err = errors.WithDetail(err, fmt.Sprintf("Job ID: %s", jobID))
		err = errors.WithDetail(err, fmt.Sprintf("Child tasks cancelled: %d", len(children)))
		return err
	}

	return nil
}

// ListJobs is the newest jobs in one status, up to limit.
func (q *Queue) ListJobs(status JobStatus, limit int) ([]*Job, error) {
	q.mu.RLock()
	defer q.mu.RUnlock()

	return q.store.ListJobs(status, limit)
}

// ListEveryJob is the newest jobs in every status, up to limit.
func (q *Queue) ListEveryJob(limit int) ([]*Job, error) {
	q.mu.RLock()
	defer q.mu.RUnlock()

	return q.store.ListEveryJob(limit)
}

// FailedHandlersSince is the handlers whose jobs failed since a time, most
// failures first (Store.FailedHandlersSince).
func (q *Queue) FailedHandlersSince(since time.Time, limit int) ([]HandlerFailures, error) {
	q.mu.RLock()
	defer q.mu.RUnlock()

	return q.store.FailedHandlersSince(since, limit)
}

// ListActiveJobs returns all active (queued, running, paused) jobs
func (q *Queue) ListActiveJobs(limit int) ([]*Job, error) {
	q.mu.RLock()
	defer q.mu.RUnlock()

	return q.store.ListActiveJobs(limit)
}

// Subscribe returns a channel that receives job updates.
// The caller is responsible for calling Unsubscribe when done.
// The returned channel is buffered to prevent blocking the notifier.
func (q *Queue) Subscribe() chan *Job {
	q.mu.Lock()
	defer q.mu.Unlock()

	ch := make(chan *Job, SubscriberChannelBufferSize) // Buffered to avoid blocking
	q.subscribers = append(q.subscribers, ch)
	return ch
}

// Unsubscribe removes a subscriber channel from the queue.
// The channel is NOT closed by this method - callers should close it themselves
// after unsubscribing if needed. This prevents double-close panics.
func (q *Queue) Unsubscribe(ch chan *Job) {
	q.mu.Lock()
	defer q.mu.Unlock()

	for i, sub := range q.subscribers {
		if sub == ch {
			// Remove from slice without closing - caller manages channel lifecycle
			q.subscribers = append(q.subscribers[:i], q.subscribers[i+1:]...)
			return
		}
	}
}

// notifySubscribers sends job updates to all subscribers.
// REQUIRES: q.mu must be held by caller (either Lock or RLock).
// Uses non-blocking send to avoid stalling if a subscriber is slow.
func (q *Queue) notifySubscribers(job *Job) {
	q.forgetCounts()
	for _, ch := range q.subscribers {
		select {
		case ch <- job:
			// Sent successfully
		default:
			// Channel full, skip (non-blocking)
		}
	}
}

// ListTasksByParent returns all tasks for a given parent job
func (q *Queue) ListTasksByParent(parentJobID string) ([]*Job, error) {
	q.mu.RLock()
	defer q.mu.RUnlock()

	return q.store.ListTasksByParent(parentJobID)
}

// Cleanup removes at most atMost completed or failed jobs older than olderThan,
// none of a handler named in keep and no parent with a child still to run; it
// says how many went. A caller removing more calls again; between calls the
// locks are free.
func (q *Queue) Cleanup(ctx context.Context, olderThan time.Duration, atMost int, keep ...string) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	q.forgetCounts()
	return q.store.CleanupOldJobs(olderThan, atMost, keep...)
}

// 「[Opus 5.5] ForgetPayloads empties the payloads of at most atMost of handler's done or」
// 「[Opus 5.5] dropped jobs, and says how many. A caller forgetting more calls again.」
func (q *Queue) ForgetPayloads(ctx context.Context, handler string, atMost int) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.store.ForgetPayloads(ctx, handler, atMost)
}

// 「[Fable 5.1] CancelQueuedBefore cancels at most atMost queued jobs of handler older than」
// 「[Fable 5.1] olderThan, with reason as their error, tells the subscribers of each, and」
// 「[Fable 5.1] says how many.」
func (q *Queue) CancelQueuedBefore(handler string, olderThan time.Duration, reason string, atMost int) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	cancelled, err := q.store.CancelQueuedBefore(handler, time.Now().Add(-olderThan), reason, atMost)
	if err != nil {
		return 0, err
	}
	for _, job := range cancelled {
		q.notifySubscribers(job)
	}
	return len(cancelled), nil
}

// QueueStats returns statistics about the queue
type QueueStats struct {
	Queued    int `json:"queued"`
	Running   int `json:"running"`
	Paused    int `json:"paused"`
	Completed int `json:"completed"`
	Failed    int `json:"failed"`
	Total     int `json:"total"`
}

// GetStats returns queue statistics
func (q *Queue) GetStats() (*QueueStats, error) {
	q.mu.RLock()
	defer q.mu.RUnlock()

	counts, err := q.countByStatus()
	if err != nil {
		return nil, err
	}

	// Total stays the sum of the five reported statuses rather than every status
	// present, so cancelled jobs keep counting for nothing as they did before.
	stats := &QueueStats{
		Queued:    counts[JobStatusQueued],
		Running:   counts[JobStatusRunning],
		Paused:    counts[JobStatusPaused],
		Completed: counts[JobStatusCompleted],
		Failed:    counts[JobStatusFailed],
	}
	stats.Total = stats.Queued + stats.Running + stats.Paused + stats.Completed + stats.Failed

	return stats, nil
}

// GetJobCounts returns quick counts of queued and running jobs (for system metrics)
func (q *Queue) GetJobCounts() (queued int, running int, err error) {
	q.mu.RLock()
	defer q.mu.RUnlock()

	counts, err := q.countByStatus()
	if err != nil {
		return 0, 0, err
	}

	return counts[JobStatusQueued], counts[JobStatusRunning], nil
}

// FindActiveJobBySourceAndHandler finds an active (queued, running, or paused) job by source URL and handler name, made for the same caller in the same namespace.
// Returns nil if no active job found for this source.
func (q *Queue) FindActiveJobBySourceAndHandler(source, handlerName, userID, namespace string) (*Job, error) {
	q.mu.RLock()
	defer q.mu.RUnlock()

	return q.store.FindActiveJobBySourceAndHandler(source, handlerName, userID, namespace)
}

// FindRecentJobBySourceAndHandler finds a recently completed/failed job by source URL and handler name.
// Returns nil if no job completed/failed within the specified duration.
// This enables time-based deduplication to prevent re-processing recently handled URLs.
func (q *Queue) FindRecentJobBySourceAndHandler(source string, handlerName string, within time.Duration) (*Job, error) {
	q.mu.RLock()
	defer q.mu.RUnlock()

	return q.store.FindRecentJobBySourceAndHandler(source, handlerName, within)
}
