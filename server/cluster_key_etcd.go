//go:build cgo && rustetcd

package server

import (
	"sync"

	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	"github.com/teranos/QNTX/internal/cluster"
	appcfg "github.com/teranos/QNTX/internal/config"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] clusterPrefix is where the cluster keeps what is its own.」
const clusterPrefix = "/cluster/"

// 「[Fable 5.2] clusterStore is /cluster/ in the etcd am.toml names; nil when it names none.」
func clusterStore(cfg *appcfg.Config) cluster.Store {
	if cfg.Etcd.Endpoint == "" {
		return nil
	}
	return &etcdCluster{endpoint: cfg.Etcd.Endpoint}
}

// 「[Fable 5.2] etcdCluster opens etcd when first asked, and again after any ask it did not answer.」
type etcdCluster struct {
	mu       sync.Mutex
	endpoint string
	keys     *etcdcgo.Keys
}

func (e *etcdCluster) asked(does func(*etcdcgo.Keys) error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.keys == nil {
		keys, err := openEtcdKeys(e.endpoint, clusterPrefix)
		if err != nil {
			return errors.Wrapf(err, "%s was not opened in etcd at %s", clusterPrefix, e.endpoint)
		}
		e.keys = keys
	}
	if err := does(e.keys); err != nil {
		e.keys.Close()
		e.keys = nil
		return errors.Wrapf(err, "etcd at %s", e.endpoint)
	}
	return nil
}

func (e *etcdCluster) Read(keys ...string) (map[string]cluster.Kept, error) {
	read := map[string]cluster.Kept{}
	return read, e.asked(func(k *etcdcgo.Keys) error {
		held, err := k.Read(keys...)
		for at, kept := range held {
			read[at] = cluster.Kept{Value: kept.Value, Revision: kept.Revision}
		}
		return err
	})
}

func (e *etcdCluster) Held() (map[string][]byte, error) {
	all := map[string][]byte{}
	return all, e.asked(func(k *etcdcgo.Keys) error {
		held, err := k.Held()
		for name, value := range held {
			all[clusterPrefix+name] = value
		}
		return err
	})
}

func (e *etcdCluster) Swap(unchanged map[string]int64, put map[string][]byte) (swapped bool, err error) {
	err = e.asked(func(k *etcdcgo.Keys) (err error) {
		// 「[Opus 5.6] The cluster's key, its names and what a node asked to be let in with: a node」
		// 「[Opus 5.6] that is away for a year is still of the cluster.」
		swapped, err = k.Swap(unchanged, put, nil, etcdcgo.UntilTakenOut)
		return err
	})
	return swapped, err
}
