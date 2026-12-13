package async

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/teranos/QNTX/internal/sqlclose"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// Store handles persistence of async IX jobs
type Store struct {
	db *sql.DB
	// 「[Opus 5.5] jobs is crates/ats-sqlite's job store when db is the Rust store's, nil on」
	// 「[Opus 5.5] any other driver (mattn, in tests and quickdev), which runs createJob,」
	// 「[Opus 5.5] updateJob and keepPayload below: the same statements, in Go.」
	jobs jobWriter
}

// "The job store moves into ats-sqlite, with the payload written once and a
// small status row that gets updated."
//
// 「[Opus 5.5] jobWriter is internal/db/rustdriver's RustDriver, found on db.Driver().」
type jobWriter interface {
	CreateJob(row []byte) error
	UpdateJob(row []byte) (int64, error)
	ForgetPayloads(handler string, atMost int) (int64, error)
}

// NewStore creates a new async job store
func NewStore(db *sql.DB) *Store {
	s := &Store{db: db}
	if db != nil {
		s.jobs, _ = db.Driver().(jobWriter)
	}
	return s
}

// 「[Opus 5.5] jobRow is one async_ix_jobs row as crates/ats-sqlite/src/jobs.rs JobRow」
// 「[Opus 5.5] reads it: each column already NULL or not, as the store keeps it.」
type jobRow struct {
	ID              string     `json:"id"`
	HandlerName     *string    `json:"handler_name"`
	Source          string     `json:"source"`
	Status          JobStatus  `json:"status"`
	ProgressCurrent int        `json:"progress_current"`
	ProgressTotal   int        `json:"progress_total"`
	PulseState      *string    `json:"pulse_state"`
	Error           *string    `json:"error"`
	ErrorDetails    *string    `json:"error_details"`
	Payload         *string    `json:"payload"`
	ParentJobID     *string    `json:"parent_job_id"`
	RetryCount      int        `json:"retry_count"`
	PluginVersion   string     `json:"plugin_version"`
	TraceContext    string     `json:"trace_context"`
	TraceBaggage    string     `json:"trace_baggage"`
	MadeBy          MadeBy     `json:"made_by"`
	UserID          string     `json:"user_id"`
	Namespace       string     `json:"namespace"`
	CreatedAt       time.Time  `json:"created_at"`
	StartedAt       *time.Time `json:"started_at"`
	CompletedAt     *time.Time `json:"completed_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// 「[Opus 5.5] some is s, or NULL for an empty s.」
func some(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func nullable(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	return &s.String
}

func when(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

// 「[Opus 5.5] rowOf is job as the store writes it.」
func rowOf(job *Job) (*jobRow, error) {
	if job.HandlerName == "" {
		return nil, errors.New("job.HandlerName cannot be empty")
	}
	pulseState, err := job.Pulse.column("job " + job.ID)
	if err != nil {
		return nil, err
	}
	var errorDetails *string
	if len(job.ErrorDetails) > 0 {
		detailsBytes, err := json.Marshal(job.ErrorDetails)
		if err != nil {
			return nil, errors.Wrap(err, "failed to marshal error details")
		}
		errorDetails = some(string(detailsBytes))
	}
	startedAt, err := job.Started.column("the start of job " + job.ID)
	if err != nil {
		return nil, err
	}
	completedAt, err := job.Completed.column("the completion of job " + job.ID)
	if err != nil {
		return nil, err
	}
	return &jobRow{
		ID: job.ID, HandlerName: some(job.HandlerName), Source: job.Source, Status: job.Status,
		ProgressCurrent: job.Progress.Current, ProgressTotal: job.Progress.Total,
		PulseState: nullable(pulseState), Error: some(job.Error), ErrorDetails: errorDetails,
		Payload: some(string(job.Payload)), ParentJobID: some(job.ParentJobID),
		RetryCount: job.RetryCount, PluginVersion: job.PluginVersion,
		TraceContext: job.TraceContext, TraceBaggage: job.TraceBaggage,
		MadeBy: job.MadeBy, UserID: job.UserID, Namespace: job.Namespace,
		CreatedAt: job.CreatedAt, StartedAt: when(startedAt), CompletedAt: when(completedAt),
		UpdatedAt: job.UpdatedAt,
	}, nil
}

// 「[Opus 5.5] CreateJob inserts a new job into the database」
func (s *Store) CreateJob(job *Job) error {
	row, err := rowOf(job)
	if err != nil {
		return err
	}
	if s.jobs != nil {
		encoded, err := json.Marshal(row)
		if err != nil {
			return errors.Wrapf(err, "job %s did not encode", job.ID)
		}
		return errors.Wrap(s.jobs.CreateJob(encoded), "failed to create job")
	}
	return errors.Wrap(s.writeJob(func(tx *sql.Tx) error {
		// 「[Opus 5.5] exec_trace_* is absent on purpose: it is written when the job runs, by」
		// 「[Opus 5.5] SetExecutionTrace, and a job being created has not run.」
		_, err := tx.Exec(createJob,
			row.ID, row.HandlerName, row.Source, row.Status,
			row.ProgressCurrent, row.ProgressTotal,
			row.PulseState, row.Error, row.ErrorDetails,
			row.ParentJobID, row.RetryCount, row.PluginVersion,
			row.TraceContext, row.TraceBaggage,
			row.MadeBy, row.UserID, row.Namespace,
			row.CreatedAt, row.UpdatedAt)
		if err != nil || row.Payload == nil {
			return err
		}
		return keepPayload(tx, row)
	}), "failed to create job")
}

const createJob = `
	INSERT INTO async_ix_jobs (
		id, handler_name, source, status,
		progress_current, progress_total,
		pulse_state, error, error_details,
		parent_job_id, retry_count,
		plugin_version,
		trace_context, trace_baggage,
		made_by, user_id, namespace,
		created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

const updateJob = `
	UPDATE async_ix_jobs
	SET handler_name = ?, status = ?, progress_current = ?, progress_total = ?,
	    pulse_state = ?, error = ?, error_details = ?, retry_count = ?,
	    plugin_version = ?, started_at = ?, completed_at = ?, updated_at = ?
	WHERE id = ?`

// 「[Opus 5.5] keepPayload writes row's payload when it differs from the one kept, and」
// 「[Opus 5.5] removes the kept one when row holds none.」
func keepPayload(tx *sql.Tx, row *jobRow) error {
	if row.Payload == nil {
		_, err := tx.Exec(`DELETE FROM async_ix_job_payloads WHERE job_id = ?`, row.ID)
		return err
	}
	_, err := tx.Exec(`
		INSERT INTO async_ix_job_payloads (job_id, payload) VALUES (?, ?)
		ON CONFLICT (job_id) DO UPDATE SET payload = excluded.payload
		WHERE payload IS NOT excluded.payload`, row.ID, *row.Payload)
	return err
}

// 「[Opus 5.5] writeJob runs write in one transaction.」
func (s *Store) writeJob(write func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if err := write(tx); err != nil {
		return sqlclose.With(err, tx.Rollback(), "the job write that failed")
	}
	return tx.Commit()
}

// GetJob retrieves a job by ID
func (s *Store) GetJob(id string) (*Job, error) {
	query := `SELECT ` + StandardJobSelectColumns() + ` FROM async_ix_jobs WHERE id = ?`

	var job Job
	args := GetJobScanArgs()
	targets := GetJobScanTargets(&job, args)

	err := s.db.QueryRow(query, id).Scan(targets...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.Newf("job not found: %s", id)
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to get job")
	}

	if err := ProcessJobScanArgs(&job, args); err != nil {
		return nil, errors.Wrapf(err, "failed to process scan args for job %s", id)
	}

	return &job, nil
}

// SetExecutionTrace records the span a job is running under, so that a child
// created where that span is not reachable — another process, holding only this
// job's id — can read it off the row and hang from it.
//
// Written on its own rather than through UpdateJob, because UpdateJob takes a
// whole Job from a caller that has been mutating it, and a caller whose copy
// has these fields empty would erase them.
func (s *Store) SetExecutionTrace(jobID, traceContext, baggage string) error {
	_, err := s.db.Exec(
		`UPDATE async_ix_jobs SET exec_trace_context = ?, exec_trace_baggage = ? WHERE id = ?`,
		traceContext, baggage, jobID,
	)
	if err != nil {
		return errors.Wrapf(err, "failed to record the execution trace for job %s", jobID)
	}
	return nil
}

// UpdateJob updates an existing job in the database.
//
// The trace columns are deliberately not in the SET list. What caused a job is
// true once, at creation, and a job is updated many times — dequeued, paused,
// resumed, re-queued after a shutdown. Writing the cause on every update would
// let any caller holding a Job with empty trace fields erase it, and the
// re-queue path is exactly such a caller. The execution span has its own writer
// above for the same reason.
//
// 「[Opus 5.5] The payload is written only when job holds a different one than is kept:」
// 「[Opus 5.5] a status change writes the small row and nothing else.」
func (s *Store) UpdateJob(job *Job) error {
	row, err := rowOf(job)
	if err != nil {
		return err
	}
	// 「[Opus 5.5] UpdateJob writes error as it is, empty or not; CreateJob keeps NULL.」
	row.Error = &job.Error
	if s.jobs != nil {
		encoded, err := json.Marshal(row)
		if err != nil {
			return errors.Wrapf(err, "job %s did not encode", job.ID)
		}
		_, err = s.jobs.UpdateJob(encoded)
		return errors.Wrap(err, "failed to update job")
	}
	return errors.Wrap(s.writeJob(func(tx *sql.Tx) error {
		result, err := tx.Exec(updateJob,
			row.HandlerName, row.Status, row.ProgressCurrent, row.ProgressTotal,
			row.PulseState, row.Error, row.ErrorDetails, row.RetryCount,
			row.PluginVersion, row.StartedAt, row.CompletedAt, row.UpdatedAt,
			row.ID)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return err
		}
		return keepPayload(tx, row)
	}), "failed to update job")
}

// newestInStatus is where ListJobs reads, read in order from an index rather than sorted.
const newestInStatus = `FROM async_ix_jobs WHERE status = ? ORDER BY created_at DESC LIMIT ?`

// 「[Fable 5.1] longestUntouchedInStatus is what has gone longest since anything touched it,」
// 「[Fable 5.1] read in order from idx_async_ix_jobs_status_updated (090). A job just put」
// 「[Fable 5.1] back in the queue has a fresh updated_at and so stands behind every other.」
const longestUntouchedInStatus = `FROM async_ix_jobs WHERE status = ? ORDER BY updated_at ASC LIMIT ?`

// 「[Fable 5.1] OldestQueued is the queued job that has waited longest since it was last」
// 「[Fable 5.1] touched, and ErrJobNotFound when none is queued. The worker takes this one:」
// 「[Fable 5.1] on q the hourly wal-checkpoint run JB-WALCHECK-PROCES--ZRK5KZKG sat queued」
// 「[Fable 5.1] from 2026-11-04 16:31 while the worker took every newer job first, and 12,915」
// 「[Fable 5.1] forwards sat with it. Oldest by created_at alone was the next failure: a job」
// 「[Fable 5.1] put back for a handler that never registers (plugin.update, dead since」
// 「[Fable 5.1] 2026-10-01) was taken again every five seconds and nothing behind it ran.」
func (s *Store) OldestQueued() (*Job, error) {
	jobs, err := s.listJobs(`SELECT `+StandardJobSelectColumns()+` `+longestUntouchedInStatus, JobStatusQueued, 1)
	if err != nil {
		return nil, err
	}
	if len(jobs) == 0 {
		return nil, errors.Wrap(ErrJobNotFound, "no queued jobs")
	}
	return jobs[0], nil
}

// ListJobs is the newest jobs in one status, up to limit.
func (s *Store) ListJobs(status JobStatus, limit int) ([]*Job, error) {
	return s.listJobs(`SELECT `+StandardJobSelectColumns()+` `+newestInStatus, status, limit)
}

// ListEveryJob is the newest jobs in every status, up to limit.
func (s *Store) ListEveryJob(limit int) ([]*Job, error) {
	return s.listJobs(`SELECT `+StandardJobSelectColumns()+` FROM async_ix_jobs ORDER BY created_at DESC LIMIT ?`, limit)
}

func (s *Store) listJobs(query string, args ...any) (_ []*Job, err error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, errors.Wrap(err, "failed to list jobs")
	}
	defer func() { err = sqlclose.With(err, rows.Close(), "rows for ListJobs") }()

	return scanJobs(rows, "jobs")
}

// CountByStatus returns how many jobs hold each status. Counting by listing
// capped the answer at the row limit and paid to decode every row to reach
// len(); this is served from idx_async_ix_jobs_status without reading the table.
func (s *Store) CountByStatus() (_ map[JobStatus]int, err error) {
	rows, err := s.db.Query(`SELECT status, COUNT(*) FROM async_ix_jobs GROUP BY status`)
	if err != nil {
		return nil, errors.Wrap(err, "failed to count jobs by status")
	}
	defer func() { err = sqlclose.With(err, rows.Close(), "rows for CountByStatus") }()

	counts := make(map[JobStatus]int)
	for rows.Next() {
		var status JobStatus
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, errors.Wrap(err, "failed to scan a job status count")
		}
		counts[status] = count
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Wrap(err, "failed to iterate job status counts")
	}
	return counts, nil
}

// ListActiveJobs returns all jobs that are currently queued or running
func (s *Store) ListActiveJobs(limit int) (_ []*Job, err error) {
	query := `SELECT ` + StandardJobSelectColumns() + `
		FROM async_ix_jobs
		WHERE status IN ('queued', 'running', 'paused')
		ORDER BY created_at DESC
		LIMIT ?`

	rows, err := s.db.Query(query, limit)
	if err != nil {
		return nil, errors.Wrap(err, "failed to list active jobs")
	}
	defer func() { err = sqlclose.With(err, rows.Close(), "rows for ListActiveJobs") }()

	return scanJobs(rows, "active jobs")
}

// scanJobs is a helper that scans multiple jobs from query rows
// Reduces repetition across ListJobs, ListActiveJobs, ListTasksByParent
func scanJobs(rows *sql.Rows, context string) ([]*Job, error) {
	var jobs []*Job
	for rows.Next() {
		var job Job
		if err := ScanJobFromRows(rows, &job); err != nil {
			return nil, errors.Wrap(err, "failed to scan job")
		}
		jobs = append(jobs, &job)
	}

	if err := rows.Err(); err != nil {
		return nil, errors.Wrapf(err, "error iterating %s", context)
	}

	return jobs, nil
}

// DeleteJob removes a job from the database
func (s *Store) DeleteJob(id string) error {
	query := `DELETE FROM async_ix_jobs WHERE id = ?`

	result, err := s.db.Exec(query, id)
	if err != nil {
		return errors.Wrap(err, "failed to delete job")
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return errors.Wrap(err, "failed to get rows affected")
	}

	if rows == 0 {
		return errors.Newf("job not found: %s", id)
	}

	return nil
}

// ListTasksByParent returns all tasks (jobs with parent_job_id) for a given parent
func (s *Store) ListTasksByParent(parentJobID string) (_ []*Job, err error) {
	query := `SELECT ` + StandardJobSelectColumns() + `
		FROM async_ix_jobs
		WHERE parent_job_id = ?
		ORDER BY created_at ASC`

	rows, err := s.db.Query(query, parentJobID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to list tasks by parent")
	}
	defer func() { err = sqlclose.With(err, rows.Close(), "rows for ListTasksByParent") }()

	return scanJobs(rows, "tasks")
}

// HandlerFailures is one error a handler failed with, and how often.
type HandlerFailures struct {
	Handler  string
	Failures int
	Error    string
}

// FailedHandlersSince is the errors handlers failed with since a time, the
// most frequent first, at most limit of them. A job a restart cut off is left
// out: the restart failed it, not its handler.
func (s *Store) FailedHandlersSince(since time.Time, limit int) (_ []HandlerFailures, err error) {
	rows, err := s.db.Query(`
		SELECT handler_name, COUNT(*), error
		FROM async_ix_jobs
		WHERE status = 'failed' AND updated_at >= ? AND error != ?
		GROUP BY handler_name, error
		ORDER BY COUNT(*) DESC, handler_name, error
		LIMIT ?`,
		since, OrphanedError, limit)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to count the failed handlers since %s", since.Format(time.RFC3339))
	}
	defer func() { err = sqlclose.With(err, rows.Close(), "rows for FailedHandlersSince") }()

	var failed []HandlerFailures
	for rows.Next() {
		var f HandlerFailures
		var said sql.NullString
		if err := rows.Scan(&f.Handler, &f.Failures, &said); err != nil {
			return nil, errors.Wrap(err, "failed to read a failed handler")
		}
		f.Error = said.String
		failed = append(failed, f)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Wrap(err, "failed to read the failed handlers")
	}
	return failed, nil
}

// 「[Opus 5.5] ForgetPayloads empties the payload of at most atMost of handler's jobs that」
// 「[Opus 5.5] are done or dropped, and says how many. Their rows stay; what they were run」
// 「[Opus 5.5] with is not needed again.」
func (s *Store) ForgetPayloads(ctx context.Context, handler string, atMost int) (int, error) {
	if s.jobs != nil {
		n, err := s.jobs.ForgetPayloads(handler, atMost)
		return int(n), errors.Wrapf(err, "failed to forget the payloads of %s", handler)
	}
	// 「[Opus 5.5] Read from the payloads, so a pass never walks past jobs whose payload is gone.」
	result, err := s.db.ExecContext(ctx, `
		DELETE FROM async_ix_job_payloads WHERE job_id IN (
			SELECT p.job_id FROM async_ix_job_payloads p
			CROSS JOIN async_ix_jobs j ON j.id = p.job_id
			WHERE j.handler_name = ? AND j.status IN ('completed', 'cancelled')
			LIMIT ?)`, handler, atMost)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to forget the payloads of %s", handler)
	}
	n, err := result.RowsAffected()
	return int(n), errors.Wrapf(err, "failed to count the payloads of %s forgotten", handler)
}

// CleanupOldJobs removes completed/failed jobs older than the specified duration
func (s *Store) CleanupOldJobs(olderThan time.Duration, atMost int, keep ...string) (int, error) {
	cutoff := time.Now().Add(-olderThan)

	// A pass takes at most atMost rows, so the write lock is held for one batch
	// and not for a quarter year of history at once. A handler named in keep is
	// never removed: a forward's completed row is what refuses the delivery's
	// redelivery, and its failed row is what the sweep queues again. A parent
	// whose child is still queued, running or paused stays: the worker cancels
	// a child whose parent is gone.
	args := make([]any, 0, len(keep)+2)
	args = append(args, cutoff)
	holders := ""
	for _, name := range keep {
		holders += " AND j.handler_name != ?"
		args = append(args, name)
	}
	args = append(args, atMost)
	query := `
		DELETE FROM async_ix_jobs
		WHERE id IN (
			SELECT j.id FROM async_ix_jobs j
			WHERE j.status IN ('completed', 'failed', 'cancelled')
			  AND j.updated_at < ?` + holders + `
			  AND NOT EXISTS (
				SELECT 1 FROM async_ix_jobs c
				WHERE c.parent_job_id = j.id AND c.status IN ('queued', 'running', 'paused'))
			LIMIT ?
		)
	`

	result, err := s.db.Exec(query, args...)
	if err != nil {
		return 0, errors.Wrap(err, "failed to cleanup old jobs")
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return 0, errors.Wrap(err, "failed to get rows affected")
	}

	return int(rows), nil
}

// 「[Fable 5.1] CancelQueuedBefore cancels at most atMost queued jobs of handler created before」
// 「[Fable 5.1] cutoff, with reason as their error, and answers them as they now stand. A」
// 「[Fable 5.1] queued job the worker never reached is not run late; it is dropped, and said.」
func (s *Store) CancelQueuedBefore(handler string, cutoff time.Time, reason string, atMost int) ([]*Job, error) {
	jobs, err := s.listJobs(`SELECT `+StandardJobSelectColumns()+`
		FROM async_ix_jobs WHERE handler_name = ? AND status = ? AND created_at < ?
		ORDER BY created_at ASC LIMIT ?`, handler, JobStatusQueued, cutoff, atMost)
	if err != nil {
		return nil, errors.Wrapf(err, "the queued %s jobs before %s were not read", handler, cutoff.Format(time.RFC3339))
	}
	if len(jobs) == 0 {
		return nil, nil
	}
	now := time.Now()
	completedAt, err := At(now).column("the cancel of queued " + handler + " jobs")
	if err != nil {
		return nil, err
	}
	args := []any{JobStatusCancelled, reason, completedAt, now}
	marks := make([]string, 0, len(jobs))
	for _, job := range jobs {
		marks = append(marks, "?")
		args = append(args, job.ID)
	}
	// 「[Fable 5.1] status = queued again: a job the worker took between the read and here is」
	// 「[Fable 5.1] its, not this pass's.」
	args = append(args, JobStatusQueued)
	result, err := s.db.Exec(`
		UPDATE async_ix_jobs
		SET status = ?, error = ?, completed_at = ?, updated_at = ?
		WHERE id IN (`+strings.Join(marks, ", ")+`) AND status = ?
	`, args...)
	if err != nil {
		return nil, errors.Wrapf(err, "the queued %s jobs before %s were not cancelled", handler, cutoff.Format(time.RFC3339))
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get rows affected")
	}
	cancelled := make([]*Job, 0, changed)
	for _, job := range jobs {
		job.Cancel(reason)
		cancelled = append(cancelled, job)
		if len(cancelled) == int(changed) {
			break
		}
	}
	return cancelled, nil
}

// ErrJobNotFound says a job lookup miss out loud, so a miss and a broken
// query can never be confused, and no caller carries a nil it forgot to check.
var ErrJobNotFound = errors.New("job not found")

// FindActiveJobBySourceAndHandler finds an active (queued, running, or paused) job by source URL and handler name, made for the same caller in the same namespace.
// Returns nil if no active job found for this source.
func (s *Store) FindActiveJobBySourceAndHandler(source, handlerName, userID, namespace string) (*Job, error) {
	query := `SELECT ` + StandardJobSelectColumns() + `
		FROM async_ix_jobs
		WHERE source = ?
		  AND handler_name = ?
		  AND user_id = ?
		  AND namespace = ?
		  AND status IN ('queued', 'running', 'paused')
		ORDER BY created_at DESC
		LIMIT 1`

	var job Job
	args := GetJobScanArgs()
	targets := GetJobScanTargets(&job, args)

	err := s.db.QueryRow(query, source, handlerName, userID, namespace).Scan(targets...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.Wrapf(ErrJobNotFound, "no active job for %s/%s", source, handlerName)
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to find active job by source and handler")
	}

	if err := ProcessJobScanArgs(&job, args); err != nil {
		return nil, errors.Wrapf(err, "failed to process scan args for active job (source=%s, handler=%s)", source, handlerName)
	}

	return &job, nil
}

// FindRecentJobBySourceAndHandler finds a recently completed/failed job by source URL and handler name.
// Returns nil if no job completed/failed within the specified duration.
// This enables time-based deduplication to prevent re-processing recently handled URLs.
func (s *Store) FindRecentJobBySourceAndHandler(source string, handlerName string, within time.Duration) (*Job, error) {
	// Calculate cutoff timestamp
	cutoff := time.Now().Add(-within)

	query := `SELECT ` + StandardJobSelectColumns() + `
		FROM async_ix_jobs
		WHERE source = ?
		  AND handler_name = ?
		  AND status IN ('completed', 'failed')
		  AND completed_at > ?
		ORDER BY completed_at DESC
		LIMIT 1`

	var job Job
	args := GetJobScanArgs()
	targets := GetJobScanTargets(&job, args)

	err := s.db.QueryRow(query, source, handlerName, cutoff).Scan(targets...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.Wrapf(ErrJobNotFound, "no recent job for %s/%s", source, handlerName)
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to find recent job by source and handler")
	}

	if err := ProcessJobScanArgs(&job, args); err != nil {
		return nil, errors.Wrapf(err, "failed to process scan args for recent job (source=%s, handler=%s)", source, handlerName)
	}

	return &job, nil
}
