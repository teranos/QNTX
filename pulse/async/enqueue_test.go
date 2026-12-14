package async

import (
	"testing"

	qntxtest "github.com/teranos/QNTX/internal/testing"
)

// 「[Opus 5.5] A job sent with no id is given one, and can be read back by it (#832).」
func TestAJobWithNoIdIsGivenOne(t *testing.T) {
	queue := NewQueue(qntxtest.CreateTestDB(t))
	job, err := createTestJob("data.batch-import", "enqueue-test", 1)
	if err != nil {
		t.Fatal(err)
	}
	job.ID = ""

	if err := queue.Enqueue(job); err != nil {
		t.Fatal(err)
	}
	if job.ID == "" {
		t.Fatal("the job is still without an id")
	}
	if _, err := queue.GetJob(job.ID); err != nil {
		t.Errorf("the job is not found by the id it was given: %v", err)
	}
}

// 「[Opus 5.5] A job with no handler name is refused, not queued to wait and fail.」
func TestAJobWithNoHandlerIsRefused(t *testing.T) {
	queue := NewQueue(qntxtest.CreateTestDB(t))
	job, err := createTestJob("data.batch-import", "enqueue-test", 1)
	if err != nil {
		t.Fatal(err)
	}
	job.HandlerName = ""

	if err := queue.Enqueue(job); err == nil {
		t.Fatal("a job with no handler name was queued")
	}
}
