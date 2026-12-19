//go:build cgo && rustetcd

package server

import (
	"sync"

	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	appcfg "github.com/teranos/QNTX/internal/config"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] machineSaysOfNode reads what a machine says from the etcd am.toml names. It is」
// 「[Opus 5.5] opened when first asked, and again after anything it did not answer.」
func machineSaysOfNode() func(machine string) (machineSaid, error) {
	var mu sync.Mutex
	var keys *etcdcgo.Keys
	return func(machine string) (machineSaid, error) {
		mu.Lock()
		defer mu.Unlock()
		if keys == nil {
			cfg, err := appcfg.Load()
			if err != nil {
				return machineSaid{}, errors.Wrap(err, "am.toml was not read for the etcd machines say themselves in")
			}
			if cfg.Etcd.Endpoint == "" {
				return machineSaid{}, errors.New("this node names no etcd machines say themselves in")
			}
			opened, err := openEtcdKeys(cfg.Etcd.Endpoint, machinePrefix)
			if err != nil {
				return machineSaid{}, errors.Wrapf(err, "what machines say in etcd at %s was not opened", cfg.Etcd.Endpoint)
			}
			keys = opened
		}
		read, err := keys.Read(machinePrefix + machine)
		if err != nil {
			keys.Close()
			keys = nil
			return machineSaid{}, errors.Wrapf(err, "%s%s was not read", machinePrefix, machine)
		}
		return machineSaidOf(read[machinePrefix+machine].Value)
	}
}
