package server

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/pulse/schedule"
)

// =======================
// API Response Types
// =======================

// ListExecutionsResponse carries proto types, so it is one too. A proto
// message holds a sync.Mutex through MessageState and cannot be copied, which
// is why these travel as pointers and go vet says so when they do not.
type ListExecutionsResponse = protocol.ListExecutionsResponse

// =======================
// HTTP Handlers
// =======================

// HandleJobExecutions handles requests for execution history
// GET /api/pulse/jobs/{job_id}/executions?limit=50&offset=0&status=completed
// This is called from HandlePulseJob when the path ends with /executions
func (s *QNTXServer) HandleJobExecutions(w http.ResponseWriter, r *http.Request, jobID string) {
	// Only support GET
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	// Parse query parameters
	limit := parseIntQueryParam(r, "limit", 50, 1, 100)
	offset := parseIntQueryParam(r, "offset", 0, 0, 1000000)
	statusFilter := r.URL.Query().Get("status")

	// Validate status filter if provided
	if statusFilter != "" {
		validStatuses := map[string]bool{
			schedule.ExecutionStatusRunning:   true,
			schedule.ExecutionStatusCompleted: true,
			schedule.ExecutionStatusFailed:    true,
		}
		if !validStatuses[statusFilter] {
			writeError(w, http.StatusBadRequest, governance.Say("invalid-status", "status-filter", fmt.Sprintf("%s", statusFilter)))
			return
		}
	}

	// Get executions from store
	t0 := time.Now()
	execStore := s.newExecutionStore()
	executions, total, err := execStore.ListExecutions(jobID, limit, offset, statusFilter)
	queryDur := time.Since(t0)

	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("failed-to-list-executions-for-job", "job-id", fmt.Sprintf("%s", jobID)), http.StatusInternalServerError)
		return
	}

	s.logger.Infow("HandleJobExecutions timing",
		"job_id", jobID,
		"query_ms", queryDur.Milliseconds(),
		"rows", len(executions),
		"total", total,
	)

	// The store already hands back pointers, and a proto message must stay one.
	respond(w, s.logger, http.StatusOK, &ListExecutionsResponse{
		Executions: executions,
		Count:      int32(len(executions)),
		Total:      int32(total),
		HasMore:    offset+len(executions) < total,
	})
}

// HandlePulseExecution handles requests for individual execution
// GET /api/pulse/executions/{execution_id}
// GET /api/pulse/executions/{execution_id}/logs
func (s *QNTXServer) HandlePulseExecution(w http.ResponseWriter, r *http.Request) {
	// Only support GET
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	// Extract execution ID from path
	parts := extractPathParts(r.URL.Path, "/api/pulse/executions/")
	if len(parts) == 0 {
		writeError(w, http.StatusBadRequest, governance.Say("invalid-path-format"))
		return
	}
	executionID := parts[0]

	// Check if requesting logs
	isLogsRequest := len(parts) > 1 && parts[1] == "logs"

	// Get execution from store
	execStore := s.newExecutionStore()
	execution, err := execStore.GetExecution(executionID)
	if err != nil {
		handleError(w, s.logger, err, fmt.Sprintf("failed to get execution %s", executionID))
		return
	}

	// Handle logs request
	if isLogsRequest {
		if execution.Logs == nil || *execution.Logs == "" {
			writeError(w, http.StatusNotFound, governance.Say("no-logs-available"))
			return
		}

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		deliver(w, s.logger, []byte(*execution.Logs), "execution logs")
		return
	}

	// Handle execution details request
	respond(w, s.logger, http.StatusOK, execution)
}

// =======================
// Helper Functions
// =======================

// parseIntQueryParam extracts an integer query parameter with validation
func parseIntQueryParam(r *http.Request, name string, defaultValue, min, max int) int {
	valueStr := r.URL.Query().Get(name)
	if valueStr == "" {
		return defaultValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil {
		return defaultValue
	}

	if value < min {
		return min
	}
	if value > max {
		return max
	}

	return value
}

// Note: writeJSON and writeError functions removed - use writeJSON/writeError from response.go

// newExecutionStore creates a new execution store instance using the dedicated pulse read connection.
func (s *QNTXServer) newExecutionStore() *schedule.ExecutionStore {
	return schedule.NewExecutionStore(s.pulseReadDB)
}
