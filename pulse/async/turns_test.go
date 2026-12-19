package async

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	qntxtest "github.com/teranos/QNTX/internal/testing"
)

// "so some plugins, or maybe even all, are more like workoalds we treat somewhat equally,"
func TestEachHandlerHasATurnBeforeOneHasAnother(t *testing.T) {
	q := NewQueue(qntxtest.CreateTestDB(t))
	put := func(handler string, waited bool) {
		job, err := NewJobWithPayload(handler, "", nil, 0)
		require.NoError(t, err)
		job.Waited = waited
		require.NoError(t, q.Enqueue(job))
		time.Sleep(2 * time.Millisecond)
	}
	for range 4 {
		put("folder", false)
	}
	put("checkpoint", false)
	put("picture", false)
	put("picture", false)

	var took []string
	take := func(except ...string) {
		job, err := q.Dequeue(except...)
		require.NoError(t, err)
		took = append(took, job.HandlerName)
	}
	take()
	take()
	// 「[Opus 5.5] A job a person waits on is nobody's turn.」
	put("folder", true)
	take()
	// 「[Opus 5.5] A handler whose jobs are held has its turn once they are not.」
	take("picture")
	take()
	take()
	take()
	take()
	assert.Equal(t, []string{"folder", "checkpoint", "folder", "folder", "picture", "folder", "picture", "folder"}, took)
	_, err := q.Dequeue()
	assert.ErrorIs(t, err, ErrJobNotFound)
}
