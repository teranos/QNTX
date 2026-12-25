//go:build cgo && rustetcd

package server

import (
	"sync"

	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	appcfg "github.com/teranos/QNTX/internal/config"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// "regardless of policy, we are being terribly inefficient"
//
// 「[Opus 5.5] machineSaysOfNode reads what a machine says from the etcd am.toml names. It is」
// 「[Opus 5.5] opened when first asked, and again after anything it did not answer.」
// 「[Opus 5.6] Opened, the machine's key is watched: its mycelia says a change to etcd, etcd says it」
// 「[Opus 5.6] here, and a look reads what was said last. Each look was a read before, which etcd's」
// 「[Opus 5.6] leader asks every member about.」
// 「[Opus 5.6] A watch that broke is said in the log, and the same look reads and watches once more: the」
// 「[Opus 5.6] watch ends when the members lose their leader, which is when a machine may be saying no.」
func machineSaysOfNode(logger *zap.SugaredLogger) func(machine string) (machineSaid, error) {
	var mu sync.Mutex
	watched := map[string]*etcdcgo.Watch{}
	return func(machine string) (machineSaid, error) {
		mu.Lock()
		defer mu.Unlock()
		watch := watched[machine]
		if watch == nil {
			cfg, err := appcfg.Load()
			if err != nil {
				return machineSaid{}, errors.Wrap(err, "am.toml was not read for the etcd machines say themselves in")
			}
			if cfg.Etcd.Endpoint == "" {
				return machineSaid{}, errors.New("this node names no etcd machines say themselves in")
			}
			opened, err := watchEtcdKey(cfg.Etcd.Endpoint, machinePrefix+machine)
			if err != nil {
				return machineSaid{}, errors.Wrapf(err, "what machines say in etcd at %s was not opened", cfg.Etcd.Endpoint)
			}
			watch, watched[machine] = opened, opened
		}
		said, err := watch.Now()
		if err != nil {
			logger.Errorw("The watch of what the machine says broke, and it is read and watched again", "machine", machine, "error", err)
			if err = watch.Again(); err == nil {
				said, err = watch.Now()
			}
		}
		if err != nil {
			watch.Close()
			delete(watched, machine)
			return machineSaid{}, errors.Wrapf(err, "%s%s was not read", machinePrefix, machine)
		}
		return machineSaidOf(said.Value)
	}
}
