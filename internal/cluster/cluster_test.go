package cluster

import (
	"bytes"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/access"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] inMemory is etcd as the cluster asks it: a revision a put, and a swap that」
// 「[Fable 5.2] writes nothing once one key moved.」
type inMemory struct {
	mu       sync.Mutex
	held     map[string]Kept
	revision int64
	down     bool
}

func (m *inMemory) Read(keys ...string) (map[string]Kept, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return nil, errors.New("etcd does not answer")
	}
	read := map[string]Kept{}
	for _, key := range keys {
		if kept, is := m.held[key]; is {
			read[key] = kept
		}
	}
	return read, nil
}

func (m *inMemory) Held() (map[string][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return nil, errors.New("etcd does not answer")
	}
	all := map[string][]byte{}
	for key, kept := range m.held {
		all[key] = kept.Value
	}
	return all, nil
}

func (m *inMemory) Swap(unchanged map[string]int64, put map[string][]byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return false, errors.New("etcd does not answer")
	}
	for key, revision := range unchanged {
		if m.held[key].Revision != revision {
			return false, nil
		}
	}
	m.revision++
	for key, value := range put {
		m.held[key] = Kept{Value: value, Revision: m.revision}
	}
	return true, nil
}

func nodeKey(n byte) (ed25519.PrivateKey, string) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{n}, ed25519.SeedSize))
	return key, access.EncodeDIDKey(key.Public().(ed25519.PublicKey))
}

// 「[Fable 5.2] theNodes is q, which names k, and k, which takes the key from q; and r, another」
// 「[Fable 5.2] person's, which q does not name.」
func theNodes(t *testing.T, store Store) (q, k, r *Cluster) {
	t.Helper()
	qKey, qDID := nodeKey(1)
	kKey, kDID := nodeKey(2)
	rKey, rDID := nodeKey(3)
	fromQ := func(did string) bool { return did == qDID }
	q = &Cluster{DID: qDID, Node: qKey, Names: []string{kDID}, Store: store, Dir: t.TempDir()}
	k = &Cluster{DID: kDID, Node: kKey, From: fromQ, Store: store, Dir: t.TempDir()}
	r = &Cluster{DID: rDID, Node: rKey, From: fromQ, Store: store, Dir: t.TempDir()}
	return q, k, r
}

func joined(t *testing.T, q, k *Cluster) {
	t.Helper()
	require.NoError(t, q.Join())
	require.ErrorIs(t, k.Join(), ErrNoKey, "k asks first")
	require.NoError(t, q.Join())
	require.NoError(t, k.Join())
}

func derived(t *testing.T, from *Cluster, purpose string) ed25519.PrivateKey {
	t.Helper()
	key, err := access.DeriveKey(from.Node, purpose)
	require.NoError(t, err)
	return key
}

func (c *Cluster) publicOf(t *testing.T, purpose string) ed25519.PublicKey {
	t.Helper()
	return derived(t, c, purpose).Public().(ed25519.PublicKey)
}

const anAgent = "agent:brandon:opus"

// 「[Fable 5.2] One agent, run at one node and then at another, has the same DID on both.」
func TestAnAgentIsTheSameAtEveryNode(t *testing.T) {
	store := &inMemory{held: map[string]Kept{}}
	q, k, _ := theNodes(t, store)
	joined(t, q, k)
	atQ, atK := derived(t, q, anAgent), derived(t, k, anAgent)
	require.NotEqual(t, atQ, atK)

	here, err := q.KeyOf(anAgent, atQ)
	require.NoError(t, err)
	assert.Equal(t, atQ, here, "an agent that exists keeps the key it has")
	there, err := k.KeyOf(anAgent, atK)
	require.NoError(t, err)
	assert.Equal(t, here, there)

	store.down = true
	again, err := k.KeyOf(anAgent, atK)
	require.NoError(t, err, "once held, it is held while etcd is away")
	assert.Equal(t, here, again)
}

// 「[Fable 5.2] What a namespace's secrets were sealed with at one node is what opens them at another.」
func TestANamespacesSecretsOpenAtEveryNode(t *testing.T) {
	q, k, _ := theNodes(t, &inMemory{held: map[string]Kept{}})
	joined(t, q, k)
	brandon, err := q.KeyOf("keys:brandon", derived(t, q, "keys:brandon"))
	require.NoError(t, err)
	assert.Equal(t, derived(t, q, "keys:brandon"), brandon, "what was sealed before still opens")
	there, err := k.KeyOf("keys:brandon", derived(t, k, "keys:brandon"))
	require.NoError(t, err)
	assert.Equal(t, brandon, there)
	ground, err := k.KeyOf("keys:Ground", derived(t, k, "keys:Ground"))
	require.NoError(t, err)
	assert.NotEqual(t, brandon, ground, "one namespace's is not another's")
}

// 「[Fable 5.2] r asks with its own key and gets nothing, and what it puts in the store for k is」
// 「[Fable 5.2] refused there.」
func TestANodeNotNamedGetsNoKeyAndHandsNoneOn(t *testing.T) {
	store := &inMemory{held: map[string]Kept{}}
	q, k, r := theNodes(t, store)
	require.NoError(t, q.Join())
	require.ErrorIs(t, r.Join(), ErrNoKey)
	require.NoError(t, q.Join())
	require.ErrorIs(t, r.Join(), ErrNoKey)
	_, err := r.aead()
	require.ErrorIs(t, err, ErrNoKey)
	require.NotContains(t, store.held, sealedFor+r.DID)

	box, err := k.box()
	require.NoError(t, err)
	planted, err := r.sealTo(k.DID, box.PublicKey(), bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	store.held[sealedFor+k.DID] = Kept{Value: planted, Revision: 99}
	err = k.Join()
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrNoKey)
	_, err = k.aead()
	require.ErrorIs(t, err, ErrNoKey)
}

// 「[Fable 5.2] k's etcd is in memory: emptied, it is given back the same key and the same agents.」
func TestAnEmptiedStoreIsGivenBackWhatItHeld(t *testing.T) {
	store := &inMemory{held: map[string]Kept{}}
	q, k, _ := theNodes(t, store)
	joined(t, q, k)
	_, err := q.KeyOf(anAgent, derived(t, q, anAgent))
	require.NoError(t, err)
	before := idOf(q.key)

	store.held = map[string]Kept{}
	// 「[Fable 5.2] And q started again, with what is on its disk.」
	q = &Cluster{DID: q.DID, Node: q.Node, Names: q.Names, Store: store, Dir: q.Dir}
	require.NoError(t, q.Join())
	assert.Equal(t, before, idOf(q.key))
	require.NoError(t, k.Join())
	there, err := k.KeyOf(anAgent, derived(t, k, anAgent))
	require.NoError(t, err)
	assert.Equal(t, derived(t, q, anAgent), there)
}

// 「[Fable 5.2] A node the key has not reached does not run an agent of the cluster's as another.」
func TestWithoutTheKeyAnAgentOfTheClusterIsNotAnother(t *testing.T) {
	store := &inMemory{held: map[string]Kept{}}
	q, k, _ := theNodes(t, store)
	require.NoError(t, q.Join())
	atK := derived(t, k, anAgent)
	alone, err := k.KeyOf(anAgent, atK)
	require.NoError(t, err)
	assert.Equal(t, atK, alone, "the cluster has no such agent: it is who it was")
	_, err = q.KeyOf(anAgent, derived(t, q, anAgent))
	require.NoError(t, err)
	_, err = k.KeyOf(anAgent, atK)
	require.ErrorIs(t, err, ErrNoKey)
}

func TestTheKeyIsNowhereToBeRead(t *testing.T) {
	store := &inMemory{held: map[string]Kept{}}
	q, k, _ := theNodes(t, store)
	joined(t, q, k)
	for at, kept := range store.held {
		assert.False(t, bytes.Contains(kept.Value, q.key), at)
	}
	onDisk, err := os.ReadFile(filepath.Join(q.Dir, "key"))
	require.NoError(t, err)
	assert.False(t, bytes.Contains(onDisk, q.key))
}
