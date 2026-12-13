package async

import (
	"database/sql"
	"encoding/json"

	errors "github.com/teranos/sacred-error"
)

// JobScanArgs holds all the variables needed for scanning a job from a database row.
// This follows the same pattern as contact/scan.go and organization/scan.go.
type JobScanArgs struct {
	HandlerName      sql.NullString
	Payload          sql.NullString
	PulseStateJSON   sql.NullString
	ErrorMsg         sql.NullString
	ErrorDetailsJSON sql.NullString
	ParentJobID      sql.NullString
	StartedAt        sql.NullTime
	CompletedAt      sql.NullTime
}

// GetJobScanArgs returns a JobScanArgs struct with all variables ready for scanning
func GetJobScanArgs() *JobScanArgs {
	return &JobScanArgs{}
}

// GetJobScanTargets returns a slice of interface{} pointers for the job and scan args,
// in the order expected by the standard job SELECT query
func GetJobScanTargets(job *Job, args *JobScanArgs) []any {
	return []any{
		&job.ID,
		&args.HandlerName,
		&job.Source,
		&job.Status,
		&job.Progress.Current,
		&job.Progress.Total,
		&args.PulseStateJSON,
		&args.ErrorMsg,
		&args.ErrorDetailsJSON,
		&args.Payload,
		&args.ParentJobID,
		&job.RetryCount,
		&job.PluginVersion,
		&job.TraceContext,
		&job.TraceBaggage,
		&job.ExecTraceContext,
		&job.ExecTraceBaggage,
		&job.MadeBy,
		&job.UserID,
		&job.Namespace,
		&job.CreatedAt,
		&args.StartedAt,
		&args.CompletedAt,
		&job.UpdatedAt,
	}
}

// ProcessJobScanArgs processes the scanned arguments and populates the job struct.
// Returns an error if JSON unmarshaling fails.
func ProcessJobScanArgs(job *Job, args *JobScanArgs) error {
	// Set handler name
	if args.HandlerName.Valid {
		job.HandlerName = args.HandlerName.String
	}

	// Set payload (raw JSON, no unmarshaling needed)
	if args.Payload.Valid {
		job.Payload = []byte(args.Payload.String)
	}

	// Parse pulse state. A job carrying none is kept as NULL, and was kept as
	// an empty column before that.
	job.Pulse = NoPulse()
	if args.PulseStateJSON.Valid && args.PulseStateJSON.String != "" {
		pulseState, err := UnmarshalPulseState(args.PulseStateJSON.String)
		if err != nil {
			return errors.Wrapf(err, "failed to unmarshal pulse state for job %s", job.ID)
		}
		job.Pulse = Pulsed(*pulseState)
	}

	// Set optional fields
	if args.ErrorMsg.Valid {
		job.Error = args.ErrorMsg.String
	}
	if args.ErrorDetailsJSON.Valid && args.ErrorDetailsJSON.String != "" {
		if err := json.Unmarshal([]byte(args.ErrorDetailsJSON.String), &job.ErrorDetails); err != nil {
			return errors.Wrapf(err, "failed to unmarshal error details for job %s", job.ID)
		}
	}
	if args.ParentJobID.Valid {
		job.ParentJobID = args.ParentJobID.String
	}
	job.Started = momentOfColumn(args.StartedAt)
	job.Completed = momentOfColumn(args.CompletedAt)

	return nil
}

// ScanJobFromRow scans a single job from a sql.Row
func ScanJobFromRow(row *sql.Row, job *Job) error {
	args := GetJobScanArgs()
	targets := GetJobScanTargets(job, args)

	if err := row.Scan(targets...); err != nil {
		return errors.Wrap(err, "failed to scan job from row")
	}

	return ProcessJobScanArgs(job, args)
}

// ScanJobFromRows scans a single job from sql.Rows (for use in loops)
func ScanJobFromRows(rows *sql.Rows, job *Job) error {
	args := GetJobScanArgs()
	targets := GetJobScanTargets(job, args)

	if err := rows.Scan(targets...); err != nil {
		return errors.Wrap(err, "failed to scan job from rows")
	}

	return ProcessJobScanArgs(job, args)
}

// StandardJobSelectColumns returns the standard column list for job SELECT queries
func StandardJobSelectColumns() string {
	return `id, handler_name, source, status,
		progress_current, progress_total,
		pulse_state, error, error_details,
		(SELECT payload FROM async_ix_job_payloads WHERE job_id = async_ix_jobs.id) AS payload,
		parent_job_id, retry_count, plugin_version,
		trace_context, trace_baggage,
		exec_trace_context, exec_trace_baggage,
		made_by, user_id, namespace,
		created_at, started_at, completed_at, updated_at`
}
