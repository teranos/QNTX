//go:build cgo && rustetcd

package server

import (
	"time"

	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	appcfg "github.com/teranos/QNTX/internal/config"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] deployKeys is the etcd am.toml names, opened for each ask as the node's etcd
// 「[Opus 5.5] user: a deploy is asked seldom, and an etcd that came back is asked anew.」」
func (s *QNTXServer) deployKeys() (deployKeeper, error) {
	cfg, err := appcfg.Load()
	if err != nil {
		return nil, errors.Wrap(err, "am.toml was not read for the etcd a deploy is asked in")
	}
	if cfg.Etcd.Endpoint == "" {
		return nil, errors.New("am.toml names no etcd, and a deploy is asked in the cluster's etcd")
	}
	keys, err := openEtcdKeys(cfg.Etcd.Endpoint, "/deploy/")
	if err != nil {
		return nil, errors.Wrapf(err, "the deploy was not asked in etcd at %s", cfg.Etcd.Endpoint)
	}
	return etcdDeployKeys{endpoint: cfg.Etcd.Endpoint, keys: keys}, nil
}

type etcdDeployKeys struct {
	endpoint string
	keys     *etcdcgo.Keys
}

func (e etcdDeployKeys) Put(key, value string, goesAfter time.Duration) error {
	if _, err := e.keys.Swap(map[string]int64{}, map[string][]byte{key: []byte(value)}, nil, etcdcgo.For(goesAfter)); err != nil {
		return errors.Wrapf(err, "the deploy was not asked in etcd at %s", e.endpoint)
	}
	return nil
}

func (e etcdDeployKeys) Read(key string) (string, bool, error) {
	read, err := e.keys.Read(key)
	if err != nil {
		return "", false, errors.Wrapf(err, "%s was not read from etcd at %s", key, e.endpoint)
	}
	held, there := read[key]
	return string(held.Value), there, nil
}

func (e etcdDeployKeys) Close() { e.keys.Close() }
