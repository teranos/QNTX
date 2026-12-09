//go:build cgo && rustetcd

package server

import (
	"sync"

	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	appcfg "github.com/teranos/QNTX/internal/config"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] nodesPrefix is where each node holds its presence.」
const nodesPrefix = "/nodes/"

// 「[Opus 5.5] presenceOfNode is /nodes/ in the etcd am.toml names; nil when it names none.」
func presenceOfNode(cfg *appcfg.Config) presenceKeeper {
	if cfg == nil || cfg.Etcd.Endpoint == "" {
		return nil
	}
	return &etcdPresence{endpoint: cfg.Etcd.Endpoint}
}

// 「[Opus 5.5] etcdPresence opens etcd when first asked, and again after any ask it did not」
// 「[Opus 5.5] answer, so an etcd that came back is held in again.」
type etcdPresence struct {
	mu       sync.Mutex
	endpoint string
	keys     *etcdcgo.Keys
}

func (e *etcdPresence) opened() (*etcdcgo.Keys, error) {
	if e.keys != nil {
		return e.keys, nil
	}
	keys, err := openEtcdKeys(e.endpoint, nodesPrefix)
	if err != nil {
		return nil, errors.Wrapf(err, "%s was not opened in etcd at %s", nodesPrefix, e.endpoint)
	}
	e.keys = keys
	return keys, nil
}

func (e *etcdPresence) dropped(err error) error {
	if e.keys != nil {
		e.keys.Close()
		e.keys = nil
	}
	return errors.Wrapf(err, "etcd at %s", e.endpoint)
}

func (e *etcdPresence) Hold(name string, value []byte, lease int64) (int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	keys, err := e.opened()
	if err != nil {
		return 0, err
	}
	held, err := keys.Present(name, value, int64(presenceTTL.Seconds()), lease)
	if err != nil {
		return 0, e.dropped(err)
	}
	return held, nil
}

func (e *etcdPresence) Leave(lease int64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	keys, err := e.opened()
	if err != nil {
		return err
	}
	if err := keys.Absent(lease); err != nil {
		return e.dropped(err)
	}
	return nil
}

func (e *etcdPresence) Present() (map[string][]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	keys, err := e.opened()
	if err != nil {
		return nil, err
	}
	held, err := keys.Held()
	if err != nil {
		return nil, e.dropped(err)
	}
	return held, nil
}
