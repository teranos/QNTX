// pulse_job_children.go — GET /api/pulse/jobs/{id}/children
// Returns child async jobs spawned by a parent scheduled job's most recent execution.
package server

import (
	"net/http"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/pulse/async"
	"github.com/teranos/QNTX/pulse/schedule"
)

// handleGetJobChildren returns all child jobs for a given parent job
func (s *QNTXServer) handleGetJobChildren(w http.ResponseWriter, r *http.Request, scheduledJobID string) {
	// The incoming ID is a scheduled job ID (SP...), but child tasks are linked to async job IDs (JB...).
	// We need to find the most recent execution's async_job_id for this scheduled job.
	execStore := schedule.NewExecutionStore(s.pulseReadDB)

	asyncJobID, err := execStore.GetAsyncJobIDForScheduledJob(scheduledJobID)
	if err != nil {
		s.logger.Errorw("Failed to find async job for scheduled job",
			"scheduled_job_id", scheduledJobID,
			"error", err)
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-find-async-job-for-scheduled"), http.StatusInternalServerError)
		return
	}

	if asyncJobID == "" {
		// No executions yet for this scheduled job - return empty list
		respond(w, s.logger, http.StatusOK, JobChildrenResponse{
			ParentJobID: scheduledJobID,
			Children:    []ChildJobInfo{},
		})
		return
	}

	// Fetch child jobs using the async job ID
	queue := async.NewQueue(s.pulseReadDB)
	childJobs, err := queue.ListTasksByParent(asyncJobID)
	if err != nil {
		s.logger.Errorw("Failed to fetch child jobs",
			"scheduled_job_id", scheduledJobID,
			"async_job_id", asyncJobID,
			"error", err)
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-fetch-child-jobs"), http.StatusInternalServerError)
		return
	}

	// Convert to response format
	children := make([]ChildJobInfo, 0, len(childJobs))
	for _, job := range childJobs {
		var progressPct float64
		if job.Progress.Total > 0 {
			progressPct = float64(job.Progress.Current) / float64(job.Progress.Total) * 100
		}

		child := ChildJobInfo{
			ID:          job.ID,
			HandlerName: job.HandlerName,
			Source:      job.Source,
			Status:      string(job.Status),
			ProgressPct: progressPct,
			CreatedAt:   job.CreatedAt.Format(time.RFC3339),
		}

		if job.Error != "" {
			child.Error = job.Error
		}

		startedAt, startedYet, err := job.Started.When("the start of child job " + job.ID)
		if err != nil {
			writeWrappedError(w, s.logger, err, governance.Say("failed-to-read-child-jobs"), http.StatusInternalServerError)
			return
		}
		if startedYet {
			started := startedAt.Format(time.RFC3339)
			child.StartedAt = &started
		}

		completedAt, completedYet, err := job.Completed.When("the completion of child job " + job.ID)
		if err != nil {
			writeWrappedError(w, s.logger, err, governance.Say("failed-to-read-child-jobs"), http.StatusInternalServerError)
			return
		}
		if completedYet {
			completed := completedAt.Format(time.RFC3339)
			child.CompletedAt = &completed
		}

		children = append(children, child)
	}

	respond(w, s.logger, http.StatusOK, JobChildrenResponse{
		ParentJobID: asyncJobID,
		Children:    children,
	})
}
