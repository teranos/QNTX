//go:build cgo && rustetcd

package etcdcgo

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/teranos/QNTX/internal/access"
	"github.com/teranos/QNTX/internal/cluster"
	"github.com/teranos/QNTX/internal/testing/etcdtest"
	errors "github.com/teranos/sacred-error"
)

// "It's like our net in and out for QNTX is quite high, and i dont know what it's for when not a lot is being done."

func requests(t *testing.T) int {
	t.Helper()
	return etcdtest.Requests(t, endpoint(t))
}

// 「[Opus 5.6] clusterKeys is /cluster/ as the server hands it to the cluster (server/cluster_key_etcd.go).」
type clusterKeys struct{ *Keys }

func (k clusterKeys) Read(keys ...string) (map[string]cluster.Kept, error) {
	held, err := k.Keys.Read(keys...)
	read := make(map[string]cluster.Kept, len(held))
	for at, kept := range held {
		read[at] = cluster.Kept{Value: kept.Value, Revision: kept.Revision}
	}
	return read, err
}

func (k clusterKeys) Held() (map[string][]byte, error) {
	held, err := k.Keys.Held()
	all := make(map[string][]byte, len(held))
	for name, value := range held {
		all["/cluster/"+name] = value
	}
	return all, err
}

func (k clusterKeys) Swap(unchanged map[string]int64, put map[string][]byte) (bool, error) {
	return k.Keys.Swap(unchanged, put, nil, UntilTakenOut)
}

// 「[Opus 5.6] Four nodes stand in the cluster, as q, k, l and t do, and it owns five keys. Every node」
// 「[Opus 5.6] makes this pass every ten seconds, with nothing to do in it.」
func TestAPassOfANodeThatStandsInTheCluster(t *testing.T) {
	keys, err := OpenKeys(endpoint(t), "/cluster/")
	if err != nil {
		t.Fatalf("OpenKeys: %v", err)
	}
	t.Cleanup(keys.Close)
	t.Cleanup(func() {
		if err := keys.Set(nil, UntilTakenOut); err != nil {
			t.Errorf("/cluster/ was not emptied: %v", err)
		}
	})

	own := make([]ed25519.PrivateKey, 4)
	dids := make([]string, 4)
	for i := range own {
		own[i] = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{byte(i + 1)}, ed25519.SeedSize))
		dids[i] = access.EncodeDIDKey(own[i].Public().(ed25519.PublicKey))
	}
	nodes := make([]*cluster.Cluster, 4)
	for i := range nodes {
		nodes[i] = &cluster.Cluster{DID: dids[i], Node: own[i], Store: clusterKeys{keys}, Dir: t.TempDir(),
			From: func(did string) bool { return did == dids[0] }}
	}
	nodes[0].Names = dids[1:]
	for range 3 {
		for i, node := range nodes {
			if err := node.Join(); err != nil && !errors.Is(err, cluster.ErrNoKey) {
				t.Fatalf("node %d did not join: %v", i, err)
			}
		}
	}
	for i := range 5 {
		if _, err := nodes[0].KeyOf(fmt.Sprintf("agent:%d", i), own[0]); err != nil {
			t.Fatalf("KeyOf: %v", err)
		}
	}
	for i, node := range nodes {
		if err := node.Join(); err != nil {
			t.Fatalf("node %d does not stand in the cluster: %v", i, err)
		}
	}

	for i, node := range nodes {
		before := requests(t)
		if err := node.Join(); err != nil {
			t.Fatalf("node %d: %v", i, err)
		}
		if asked := requests(t) - before; asked != 3 {
			t.Errorf("a pass of node %d asked etcd %d times, want 3", i, asked)
		}
	}
}

// "lease based node presence ?"
//
// 「[Opus 5.6] Who is there, read of four nodes, is one request.」
func TestWhoIsThereIsOneRequest(t *testing.T) {
	keys, err := OpenKeys(endpoint(t), fmt.Sprintf("/nodes-go/%d_%d/", os.Getpid(), time.Now().UnixNano()))
	if err != nil {
		t.Fatalf("OpenKeys: %v", err)
	}
	t.Cleanup(keys.Close)
	if err := keys.Set(map[string][]byte{"K": []byte("{}"), "Q": []byte("{}"), "T": []byte("{}"), "l": []byte("{}")}, UntilTakenOut); err != nil {
		t.Fatalf("Set: %v", err)
	}
	before := requests(t)
	held, err := keys.Held()
	if err != nil || len(held) != 4 {
		t.Fatalf("held %d (%v), want 4", len(held), err)
	}
	if asked := requests(t) - before; asked != 1 {
		t.Errorf("four nodes were read in %d requests, want 1", asked)
	}
}
