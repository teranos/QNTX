//go:build cgo && rustetcd

package server

import (
	"time"

	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	appcfg "github.com/teranos/QNTX/internal/config"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] placeKeys is the etcd am.toml names, opened for each placing as the node's etcd」
// 「[Fable 5.2] user: an item is placed seldom, and an etcd that came back is asked anew.」
func (s *QNTXServer) placeKeys() (placeKeeper, error) {
	cfg, err := appcfg.Load()
	if err != nil {
		return nil, errors.Wrap(err, "am.toml was not read for the etcd an item is placed in")
	}
	if cfg.Etcd.Endpoint == "" {
		return nil, errors.New("am.toml names no etcd, and an item is placed in the cluster's etcd")
	}
	keys, err := openEtcdKeys(cfg.Etcd.Endpoint, placedPrefix)
	if err != nil {
		return nil, errors.Wrapf(err, "the item was not placed in etcd at %s", cfg.Etcd.Endpoint)
	}
	return etcdPlaceKeys{endpoint: cfg.Etcd.Endpoint, keys: keys}, nil
}

type etcdPlaceKeys struct {
	endpoint string
	keys     *etcdcgo.Keys
}

func (e etcdPlaceKeys) Place(key string, value []byte, goesAfter time.Duration) (bool, error) {
	placed, err := e.keys.Swap(map[string]int64{key: 0}, map[string][]byte{key: value}, nil, etcdcgo.For(goesAfter))
	if err != nil {
		return false, errors.Wrapf(err, "%s was not placed in etcd at %s", key, e.endpoint)
	}
	return placed, nil
}

func (e etcdPlaceKeys) Close() { e.keys.Close() }
