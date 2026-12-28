package server

import (
	"net/http"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/pulse/async"
)

const (
	// Default and max limits for job listing queries
	defaultJobLimit = 50
	maxJobLimit     = 200
)

// HandlePulseJobs handles requests to /api/pulse/jobs
// GET: List all async jobs (active, completed, failed)
func (s *QNTXServer) HandlePulseJobs(w http.ResponseWriter, r *http.Request) {
	s.logger.Infow("Pulse list async jobs",
		"method", r.Method,
		"path", r.URL.Path,
		"remote", r.RemoteAddr)

	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	s.handleListAsyncJobs(w, r)
}

// HandlePulseJob handles requests to /api/pulse/jobs/{id}
// GET: Get async job details
// 「[Opus 5.5] DELETE: Cancel the job, queued or running」
// Sub-resources: /api/pulse/jobs/{id}/executions, /api/pulse/jobs/{id}/children, /api/pulse/jobs/{id}/stages, /api/pulse/jobs/{id}/tasks/:task_id/logs
func (s *QNTXServer) HandlePulseJob(w http.ResponseWriter, r *http.Request) {
	// Extract job ID from URL path
	pathParts := extractPathParts(r.URL.Path, "/api/pulse/jobs/")
	if len(pathParts) == 0 || pathParts[0] == "" {
		writeError(w, http.StatusBadRequest, governance.Say("missing-job-id"))
		return
	}
	jobID := pathParts[0]

	// Check if this is a request for child jobs
	if len(pathParts) > 1 && pathParts[1] == "children" {
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		s.logger.Infow("Pulse get children", "job_id", jobID)
		s.handleGetJobChildren(w, r, jobID)
		return
	}

	// Check if this is a request for stages
	if len(pathParts) > 1 && pathParts[1] == "stages" {
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		s.logger.Infow("Pulse get stages", "job_id", jobID)
		s.handleGetJobStages(w, r, jobID)
		return
	}

	// Check if this is a request for executions (schedule execution history)
	if len(pathParts) > 1 && pathParts[1] == "executions" {
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		s.logger.Infow("Pulse get executions", "job_id", jobID)
		s.HandleJobExecutions(w, r, jobID)
		return
	}

	// Check if this is a request for task logs: /api/pulse/jobs/:job_id/tasks/:task_id/logs
	if len(pathParts) >= 4 && pathParts[1] == "tasks" && pathParts[3] == "logs" {
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		taskID := pathParts[2]
		s.logger.Infow("Pulse get task logs", "job_id", jobID, "task_id", taskID)
		s.handleGetTaskLogsForJob(w, r, jobID, taskID)
		return
	}

	// "[esc] cancelling it"
	if len(pathParts) == 1 && r.Method == http.MethodDelete {
		s.logger.Infow("Pulse cancel job", "job_id", jobID)
		if err := s.daemon.GetQueue().CancelJob(jobID, "cancelled through "+r.URL.Path); err != nil {
			writeWrappedError(w, s.logger, err, governance.Say("the-job-was-not-cancelled"), http.StatusConflict)
			return
		}
		s.handleGetAsyncJob(w, r, jobID)
		return
	}

	// Handle single async job operations
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	s.handleGetAsyncJob(w, r, jobID)
}

// handleListAsyncJobs lists all async jobs (active + completed + failed)
func (s *QNTXServer) handleListAsyncJobs(w http.ResponseWriter, r *http.Request) {
	// Check if daemon is available

	queue := s.daemon.GetQueue()

	// Parse limit from query params
	limit := parseIntQueryParam(r, "limit", defaultJobLimit, 1, maxJobLimit)

	// Fetch all job types
	var allJobs []*async.Job

	// A query that failed and a query that found nothing produce the same
	// empty slice, so continuing here returns a partial list under HTTP 200
	// with a count that says it is the whole list.
	activeJobs, err := queue.ListActiveJobs(limit)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-list-active-jobs"), http.StatusInternalServerError)
		return
	}
	allJobs = append(allJobs, activeJobs...)

	completedJobs, err := queue.ListJobs(async.JobStatusCompleted, limit)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-list-completed-jobs"), http.StatusInternalServerError)
		return
	}
	allJobs = append(allJobs, completedJobs...)

	failedJobs, err := queue.ListJobs(async.JobStatusFailed, limit)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-list-failed-jobs"), http.StatusInternalServerError)
		return
	}
	allJobs = append(allJobs, failedJobs...)

	// Return jobs as JSON
	response := map[string]any{
		"jobs":  allJobs,
		"count": len(allJobs),
	}

	respond(w, s.logger, http.StatusOK, response)
}

// handleGetAsyncJob retrieves a specific async job by ID
func (s *QNTXServer) handleGetAsyncJob(w http.ResponseWriter, r *http.Request, jobID string) {
	queue := s.daemon.GetQueue()
	job, err := queue.GetJob(jobID)
	if err != nil {
		handleError(w, s.logger, err, "failed to get async job")
		return
	}

	respond(w, s.logger, http.StatusOK, job)
}
