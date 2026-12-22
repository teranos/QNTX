package server

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] landingsCounted answers Landings after a pause, and says how often it was asked.」
type landingsCounted struct {
	asked atomic.Int32
	pause time.Duration
	err   error
}

func (l *landingsCounted) Landings() ([]Landing, error) {
	l.asked.Add(1)
	time.Sleep(l.pause)
	if l.err != nil {
		return nil, l.err
	}
	return []Landing{{Namespace: "default", Attestations: 3}, {Namespace: "Ground", Attestations: 4}}, nil
}

// "but it's not worth breaking your back on getting that number as real time as possible"
func TestCounted_AnswersForTenTimesWhatItTook(t *testing.T) {
	now := time.Now()
	c := &counted{at: now, took: time.Second}
	assert.True(t, c.fresh(now.Add(9*time.Second)))
	assert.False(t, c.fresh(now.Add(11*time.Second)))
	assert.False(t, (&counted{}).fresh(now), "never counted is not fresh")
}

// 「[Opus 5.5] Asked by many at once, the node counts once and answers them all with it.」
func TestHeldAttestations_OneCountForEveryoneAskingMeanwhile(t *testing.T) {
	node := bareNode()
	landings := &landingsCounted{pause: 50 * time.Millisecond}
	node.landingReporter = landings

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			held, err := node.heldAttestations()
			assert.NoError(t, err)
			assert.Equal(t, 7, held)
		})
	}
	wg.Wait()
	assert.EqualValues(t, 1, landings.asked.Load())

	_, err := node.heldAttestations()
	require.NoError(t, err)
	assert.EqualValues(t, 1, landings.asked.Load(), "a fresh count is answered from, not counted again")
}

// 「[Opus 5.5] Health says degraded from what writing and counting found, and from nothing else.」
func TestAttestationStoreFailing_SaysWhatWritingFound(t *testing.T) {
	node := bareNode()
	assert.False(t, node.attestationStoreFailing(), "nothing written and nothing counted is not unwell")

	node.attestationWriteFailed.Store(true)
	assert.True(t, node.attestationStoreFailing())
	node.attestationWriteFailed.Store(false)
	assert.False(t, node.attestationStoreFailing())

	node.landingReporter = &landingsCounted{err: errors.New("the landing file did not count")}
	_, err := node.heldAttestations()
	require.Error(t, err)
	assert.True(t, node.attestationStoreFailing())
}
