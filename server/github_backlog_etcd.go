//go:build cgo && rustetcd

package server

import (
	"sync"

	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	appcfg "github.com/teranos/QNTX/internal/config"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] backlogKeysOfNode is the etcd am.toml names, as the keys work waits at; nil」
// 「[Fable 5.2] when it names none.」
func (s *QNTXServer) backlogKeysOfNode() backlogKeeper {
	cfg, err := appcfg.Load()
	if err != nil || cfg.Etcd.Endpoint == "" {
		return nil
	}
	return &etcdBacklogKeys{endpoint: cfg.Etcd.Endpoint}
}

// 「[Fable 5.2] etcdBacklogKeys opens etcd when first asked, and again after anything it did」
// 「[Fable 5.2] not take, so an etcd that came back is asked afresh.」
type etcdBacklogKeys struct {
	mu       sync.Mutex
	endpoint string
	keys     *etcdcgo.Keys
}

func (e *etcdBacklogKeys) swap(unchanged map[string]int64, put map[string][]byte, del []string) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.keys == nil {
		keys, err := openEtcdKeys(e.endpoint, backlogPrefix)
		if err != nil {
			return false, errors.Wrapf(err, "the backlog in etcd at %s was not opened", e.endpoint)
		}
		e.keys = keys
	}
	swapped, err := e.keys.Swap(unchanged, put, del)
	if err != nil {
		e.keys.Close()
		e.keys = nil
		return false, errors.Wrapf(err, "the backlog in etcd at %s", e.endpoint)
	}
	return swapped, nil
}

// 「[Fable 5.2] Put only while etcd does not hold the key: revision 0.」
func (e *etcdBacklogKeys) Place(key string, item []byte) (bool, error) {
	return e.swap(map[string]int64{key: 0}, map[string][]byte{key: item}, nil)
}

func (e *etcdBacklogKeys) Take(key string) error {
	_, err := e.swap(map[string]int64{}, map[string][]byte{}, []string{key})
	return err
}
