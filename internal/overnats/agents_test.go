package overnats

import (
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type heardChange struct {
	did string
	seq uint64
}

// "Phases 6 is really like the North Star here"
//
// 「[Opus 5.5] A node that says its agents changed is heard by every other node on the」
// 「[Opus 5.5] NATS, with its did and its count, and by itself not at all. Nothing else is」
// 「[Opus 5.5] said: what the agents do is asked through the node's gate.」
func TestANodeIsHeardWhenItsAgentsChange(t *testing.T) {
	qDID, qKey := aKey(1)
	kDID, kKey := aKey(2)
	url := onNATS(t, qKey, kKey)
	q, k := linked(t, url, qDID, qKey), linked(t, url, kDID, kKey)

	heard := make(chan heardChange, 4)
	require.NoError(t, q.HearAgentsChanged(func(did string, seq uint64) { heard <- heardChange{did, seq} }))
	require.NoError(t, q.conn.FlushTimeout(5*time.Second))

	require.NoError(t, q.AgentsChanged(1))
	require.NoError(t, k.AgentsChanged(7))
	require.NoError(t, k.conn.FlushTimeout(5*time.Second))
	select {
	case got := <-heard:
		assert.Equal(t, heardChange{did: kDID, seq: 7}, got, "q hears k, and not itself")
	case <-time.After(5 * time.Second):
		t.Fatal("q never heard that k's agents changed")
	}

	said := make(chan *nats.Msg, 1)
	_, err := k.conn.ChanSubscribe(agentsChanged+keyOf(kDID), said)
	require.NoError(t, err)
	require.NoError(t, k.conn.FlushTimeout(5*time.Second))
	require.NoError(t, k.AgentsChanged(8))
	select {
	case m := <-said:
		assert.Equal(t, "8", string(m.Data), "the count and nothing else")
		assert.Empty(t, m.Header)
	case <-time.After(5 * time.Second):
		t.Fatal("k's saying was not on NATS")
	}
	select {
	case got := <-heard:
		assert.Equal(t, heardChange{did: kDID, seq: 8}, got)
	case <-time.After(5 * time.Second):
		t.Fatal("q never heard k's second change")
	}
}

// 「[Opus 5.5] What does not read as a count is said, and nobody is told of it.」
func TestAChangeThatDoesNotReadIsNotHeard(t *testing.T) {
	qDID, qKey := aKey(1)
	kDID, kKey := aKey(2)
	url := onNATS(t, qKey, kKey)
	q, k := linked(t, url, qDID, qKey), linked(t, url, kDID, kKey)

	heard := make(chan heardChange, 4)
	require.NoError(t, q.HearAgentsChanged(func(did string, seq uint64) { heard <- heardChange{did, seq} }))
	require.NoError(t, q.conn.FlushTimeout(5*time.Second))

	require.NoError(t, k.conn.Publish(agentsChanged+keyOf(kDID), []byte("everything")))
	require.NoError(t, k.AgentsChanged(2))
	require.NoError(t, k.conn.FlushTimeout(5*time.Second))
	select {
	case got := <-heard:
		assert.Equal(t, heardChange{did: kDID, seq: 2}, got, "only what reads is heard")
	case <-time.After(5 * time.Second):
		t.Fatal("q never heard k's change that reads")
	}
}
