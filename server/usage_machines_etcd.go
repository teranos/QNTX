//go:build cgo && rustetcd

package server

import (
	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] etcdMachines is what machines say they sent, and what they may send, in the etcd am.toml names.」
type etcdMachines struct {
	said, may *etcdPrefix
}

func machinesAtEtcd(endpoint string) machineKeeper {
	if endpoint == "" {
		return nil
	}
	return &etcdMachines{
		said: &etcdPrefix{endpoint: endpoint, prefix: machineSentPrefix},
		may:  &etcdPrefix{endpoint: endpoint, prefix: machineLimitPrefix},
	}
}

func (e *etcdMachines) sent() (map[string][]byte, error) { return e.said.held() }

func (e *etcdMachines) limits() (map[string][]byte, error) { return e.may.held() }

// "if we want to keep things longer that is an intentional act, not something the system should decide to just linger on."
// 「[Opus 5.6] A limit stays until it is taken out, on purpose: a machine that reads none holds to its image's.」
func (e *etcdMachines) limit(machine string, value []byte) error {
	err := e.may.with(func(k *etcdcgo.Keys) error {
		put, err := k.Swap(nil, map[string][]byte{machineLimitPrefix + machine: value}, nil, etcdcgo.UntilTakenOut)
		if err == nil && !put {
			return errors.New("etcd took nothing")
		}
		return err
	})
	return errors.Wrapf(err, "%s%s was not put", machineLimitPrefix, machine)
}
