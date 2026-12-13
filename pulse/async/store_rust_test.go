//go:build rustsqlite && !quickdev

package async

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats/storage/sqlitecgo"
	"github.com/teranos/QNTX/internal/db/rustdriver"
	errors "github.com/teranos/sacred-error"
)

// "The job store moves into ats-sqlite, with the payload written once and a
// small status row that gets updated."
//
// 「[Opus 5.5] On the Rust store's *sql.DB the queue writes through crates/ats-sqlite's」
// 「[Opus 5.5] job store; a forward queued, run and failed keeps the body it was made with.」
func TestTheRustStoreKeepsAJobsPayloadThroughItsStatuses(t *testing.T) {
	store, err := sqlitecgo.NewFileStore(filepath.Join(t.TempDir(), "jobs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	db := sql.OpenDB(rustdriver.Connector("jobs-test", store.StorePtr(), store.ReadConnPtr(), store.Mu(), store.MuRead()))

	q := NewQueue(db)
	require.NotNil(t, q.store.jobs, "the Rust store's driver is the job store")

	body := `{"url":"http://10.88.0.2:8770/github/webhook","body":"aGVsbG8="}`
	now := time.Now()
	job := &Job{ID: "JB-FORWARD-1", HandlerName: "github.forward", Source: "webhook",
		Status: JobStatusQueued, Payload: []byte(body), MadeBy: MadeByNoCaller, CreatedAt: now, UpdatedAt: now,
		Pulse: NoPulse(), Started: NotYet(), Completed: NotYet()}
	require.NoError(t, q.Enqueue(job))

	taken, err := q.Dequeue()
	require.NoError(t, err)
	require.Equal(t, body, string(taken.Payload))
	require.NoError(t, q.FailJob(taken.ID, errors.New("the far node did not answer")))

	failed, err := q.GetJob(job.ID)
	require.NoError(t, err)
	require.Equal(t, JobStatusFailed, failed.Status)
	require.Equal(t, body, string(failed.Payload))
	require.Equal(t, "the far node did not answer", failed.Error)
	_, started, err := failed.Started.When("the failed forward's start")
	require.NoError(t, err)
	require.True(t, started)

	// 「[Opus 5.5] A caller handing back a different payload has it kept; none removes it.」
	failed.Payload = []byte(`{"checkpoint":2}`)
	require.NoError(t, q.UpdateJob(failed))
	got, err := q.GetJob(job.ID)
	require.NoError(t, err)
	require.Equal(t, `{"checkpoint":2}`, string(got.Payload))

	got.Payload = nil
	got.Complete()
	require.NoError(t, q.UpdateJob(got))
	got, err = q.GetJob(job.ID)
	require.NoError(t, err)
	require.Empty(t, got.Payload)

	var kept int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM async_ix_job_payloads`).Scan(&kept))
	require.Zero(t, kept)
}
