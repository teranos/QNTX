package cluster

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/access"
)

// 「[Fable 5.2] An agent only q ever ran: q and etcd are both gone, and k runs it as the same agent.」
func TestANodeCanBeNextForWhatItNeverRan(t *testing.T) {
	store := &inMemory{held: map[string]Kept{}}
	q, k, _ := theNodes(t, store)
	joined(t, q, k)
	atQ, err := q.KeyOf(anAgent, derived(t, q, anAgent))
	require.NoError(t, err)

	took := map[string]string{}
	k.Took = func(purpose, did string) { took[purpose] = did }
	require.NoError(t, k.Join())
	assert.Equal(t, map[string]string{anAgent: access.EncodeDIDKey(q.publicOf(t, anAgent))}, took)

	store.down = true
	atK, err := k.KeyOf(anAgent, derived(t, k, anAgent))
	require.NoError(t, err)
	assert.Equal(t, atQ, atK)
}

// 「[Fable 5.2] A key planted in the store is said to be wrong, and the others are held.」
func TestAPlantedKeyIsNotHeld(t *testing.T) {
	store := &inMemory{held: map[string]Kept{}}
	q, k, _ := theNodes(t, store)
	joined(t, q, k)
	_, err := q.KeyOf(anAgent, derived(t, q, anAgent))
	require.NoError(t, err)
	store.held[ownsAt+"agent:planted"] = Kept{Value: store.held[ownsAt+anAgent].Value, Revision: 70}

	require.Error(t, k.Join())
	_, is, err := k.kept("of-agent:planted")
	require.NoError(t, err)
	assert.False(t, is)
	_, is, err = k.kept("of-" + anAgent)
	require.NoError(t, err)
	assert.True(t, is)
}
