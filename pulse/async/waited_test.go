package async

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	qntxtest "github.com/teranos/QNTX/internal/testing"
)

// "results streaming in real-time"
//
// 「[Opus 5.5] A job a person waits on is taken before every job nobody waits on, however」
// 「[Opus 5.5] long those were queued; among jobs nobody waits on the order is as it was.」
func TestAJobAPersonWaitsOnIsTakenBeforeOlderOnes(t *testing.T) {
	q := NewQueue(qntxtest.CreateTestDB(t))
	payload, _ := json.Marshal(map[string]string{"q": "words"})
	made := func(handler string, waited bool) *Job {
		job, err := NewJobWithPayload(handler, fmt.Sprintf("%s %d", handler, time.Now().UnixNano()), payload, 0)
		if err != nil {
			t.Fatal(err)
		}
		job.Waited = waited
		if err := q.Enqueue(job); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
		return job
	}
	first := made("test.background", false)
	second := made("test.background", false)
	searched := made("test.search", true)

	for _, want := range []*Job{searched, first, second} {
		got, err := q.Dequeue()
		if err != nil {
			t.Fatal(err)
		}
		if got.ID != want.ID {
			t.Fatalf("the worker took %s (%s), want %s (%s)", got.ID, got.HandlerName, want.ID, want.HandlerName)
		}
	}
}
