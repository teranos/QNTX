package cluster

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 「[Fable 5.2] q is gone, and l joins: k holds the key and hands it on. q comes back with nothing」
// 「[Fable 5.2] on its disk and nothing sealed for it, and gets the same key from l.」
func TestNoNodeHasToBeThereForAnotherToJoin(t *testing.T) {
	store := &inMemory{held: map[string]Kept{}}
	q, k, _ := theNodes(t, store)
	lKey, lDID := nodeKey(4)
	q.Names = append(q.Names, lDID)
	joined(t, q, k)
	before := idOf(q.key)

	l := &Cluster{DID: lDID, Node: lKey, From: k.From, Store: store, Dir: t.TempDir()}
	require.ErrorIs(t, l.Join(), ErrNoKey)
	require.NoError(t, k.Join())
	require.NoError(t, l.Join())
	assert.Equal(t, before, idOf(l.key))

	delete(store.held, sealedFor+q.DID)
	q = &Cluster{DID: q.DID, Node: q.Node, Names: q.Names, Store: store, Dir: t.TempDir()}
	require.ErrorIs(t, q.Join(), ErrNoKey)
	require.NoError(t, l.Join())
	require.NoError(t, q.Join())
	assert.Equal(t, before, idOf(q.key))
}

// 「[Fable 5.2] Who is in the cluster is one node's word: an older one put back is not taken, and」
// 「[Fable 5.2] neither is another node's.」
func TestWhoIsInTheClusterIsOneNodesWord(t *testing.T) {
	store := &inMemory{held: map[string]Kept{}}
	q, k, r := theNodes(t, store)
	joined(t, q, k)
	older := store.held[namesAt]

	_, lDID := nodeKey(4)
	q.Names = append(q.Names, lDID)
	require.NoError(t, q.Join())
	require.NoError(t, k.Join())
	in, err := k.whoIsIn(older)
	require.NoError(t, err)
	assert.True(t, in.has(lDID), "the older one put back is not taken")

	r.Names = []string{k.DID}
	_, err = r.namesThem(names{N: 90}, names{}, store.held[namesAt])
	require.NoError(t, err)
	before := idOf(k.key)
	require.Error(t, k.Join())
	assert.Equal(t, before, idOf(k.key), "k keeps the key it has")
}

// 「[Fable 5.2] A store that answers nothing takes no agent from a node that was never in the」
// 「[Fable 5.2] cluster. One that was told it is in it, and has no key yet, waits.」
func TestANodeNotYetInTheClusterRunsWhatItRan(t *testing.T) {
	store := &inMemory{held: map[string]Kept{}, down: true}
	q, k, _ := theNodes(t, store)
	atK := derived(t, k, anAgent)
	alone, err := k.KeyOf(anAgent, atK)
	require.NoError(t, err)
	assert.Equal(t, atK, alone)

	store.down = false
	require.NoError(t, q.Join())
	require.ErrorIs(t, k.Join(), ErrNoKey)
	store.down = true
	_, err = k.KeyOf(anAgent, atK)
	require.Error(t, err)
}
