package server

import (
	"crypto/ed25519"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/access"
	"github.com/teranos/QNTX/internal/cluster"
	"github.com/teranos/QNTX/internal/nodedid"
)

// 「[Fable 5.2] sharedEtcd is the etcd two nodes share, as the cluster asks it.」
type sharedEtcd struct {
	mu       sync.Mutex
	held     map[string]cluster.Kept
	revision int64
}

func (e *sharedEtcd) Read(keys ...string) (map[string]cluster.Kept, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	read := map[string]cluster.Kept{}
	for _, key := range keys {
		if kept, is := e.held[key]; is {
			read[key] = kept
		}
	}
	return read, nil
}

func (e *sharedEtcd) Held() (map[string][]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	all := map[string][]byte{}
	for key, kept := range e.held {
		all[key] = kept.Value
	}
	return all, nil
}

func (e *sharedEtcd) Swap(unchanged map[string]int64, put map[string][]byte) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for key, revision := range unchanged {
		if e.held[key].Revision != revision {
			return false, nil
		}
	}
	e.revision++
	for key, value := range put {
		e.held[key] = cluster.Kept{Value: value, Revision: e.revision}
	}
	return true, nil
}

func aNode(n byte) *QNTXServer {
	seed := make([]byte, ed25519.SeedSize)
	seed[0] = n
	key := ed25519.NewKeyFromSeed(seed)
	return &QNTXServer{nodeDID: &nodedid.Handler{PrivateKey: key, DID: access.EncodeDIDKey(key.Public().(ed25519.PublicKey))}}
}

// 「[Fable 5.2] The namespace garden at two nodes of one cluster: one agent, and secrets that open」
// 「[Fable 5.2] at both, with what each had sealed before there was a cluster.」
func TestANamespaceIsTheSameAtEveryNodeOfTheCluster(t *testing.T) {
	q, k := aNode(1), aNode(2)
	atQBefore, err := q.sealKey("garden", "set at q before")
	require.NoError(t, err)
	atKBefore, err := k.sealKey("garden", "set at k before")
	require.NoError(t, err)
	_, err = k.unsealKey("garden", atQBefore)
	require.Error(t, err, "two nodes in no cluster share nothing")

	etcd := &sharedEtcd{held: map[string]cluster.Kept{}}
	q.cluster = &cluster.Cluster{DID: q.nodeDID.DID, Node: q.nodeDID.PrivateKey, Names: []string{k.nodeDID.DID}, Store: etcd, Dir: t.TempDir()}
	k.cluster = &cluster.Cluster{DID: k.nodeDID.DID, Node: k.nodeDID.PrivateKey, Store: etcd, Dir: t.TempDir(),
		From: func(did string) bool { return did == q.nodeDID.DID }}
	require.NoError(t, q.cluster.Join())
	require.ErrorIs(t, k.cluster.Join(), cluster.ErrNoKey)
	require.NoError(t, q.cluster.Join())
	require.NoError(t, k.cluster.Join())

	after, err := q.sealKey("garden", "set at q")
	require.NoError(t, err)
	for _, held := range []struct {
		at           *QNTXServer
		sealed, says string
	}{{q, atQBefore, "set at q before"}, {k, atQBefore, "set at q before"}, {k, atKBefore, "set at k before"}, {q, after, "set at q"}, {k, after, "set at q"}} {
		opened, err := held.at.unsealKey("garden", held.sealed)
		require.NoError(t, err, held.says)
		assert.Equal(t, held.says, opened)
	}

	purpose := agentPurpose("garden", "opus")
	atQ, err := q.clustersAgent(q.nodeDID.PrivateKey, "garden", purpose, t.TempDir())
	require.NoError(t, err)
	atK, err := k.clustersAgent(k.nodeDID.PrivateKey, "garden", purpose, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, atQ.did, atK.did)

	for _, own := range []string{"system", access.NamespaceDefaultOfOld} {
		purpose := agentPurpose(own, "opus")
		atQ, err := q.clustersAgent(q.nodeDID.PrivateKey, own, purpose, t.TempDir())
		require.NoError(t, err)
		atK, err := k.clustersAgent(k.nodeDID.PrivateKey, own, purpose, t.TempDir())
		require.NoError(t, err)
		assert.NotEqual(t, atQ.did, atK.did, own)
	}
}
