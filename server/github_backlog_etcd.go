//go:build cgo && rustetcd

package server

import (
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	appcfg "github.com/teranos/QNTX/internal/config"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] backlogKeysOfNode is the etcd am.toml names, as the keys work waits at; nil」
// 「[] when it names none.」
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

// 「[Fable 5.2] opened is the keys, opened when first asked.」
func (e *etcdBacklogKeys) opened() (*etcdcgo.Keys, error) {
	if e.keys == nil {
		keys, err := openEtcdKeys(e.endpoint, backlogPrefix)
		if err != nil {
			return nil, errors.Wrapf(err, "the backlog in etcd at %s was not opened", e.endpoint)
		}
		e.keys = keys
	}
	return e.keys, nil
}

// 「[Fable 5.2] failed lets go of the keys after what etcd did not take.」
func (e *etcdBacklogKeys) failed(err error) error {
	e.keys.Close()
	e.keys = nil
	return errors.Wrapf(err, "the backlog in etcd at %s", e.endpoint)
}

func (e *etcdBacklogKeys) Held(key string) ([]byte, int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	keys, err := e.opened()
	if err != nil {
		return nil, 0, err
	}
	read, err := keys.Read(key)
	if err != nil {
		return nil, 0, e.failed(err)
	}
	return read[key].Value, read[key].Revision, nil
}

func (e *etcdBacklogKeys) Waiting() (map[string][]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	keys, err := e.opened()
	if err != nil {
		return nil, err
	}
	held, err := keys.Held()
	if err != nil {
		return nil, e.failed(err)
	}
	whole := make(map[string][]byte, len(held))
	for name, value := range held {
		whole[backlogPrefix+strings.TrimPrefix(name, "/")] = value
	}
	return whole, nil
}

func (e *etcdBacklogKeys) Put(key string, revision int64, value []byte, goesAfter time.Duration) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	keys, err := e.opened()
	if err != nil {
		return false, err
	}
	put, err := keys.SwapFor(map[string]int64{key: revision}, map[string][]byte{key: value}, nil, int64(goesAfter/time.Second))
	if err != nil {
		return false, e.failed(err)
	}
	return put, nil
}
