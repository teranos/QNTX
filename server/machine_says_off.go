//go:build !(cgo && rustetcd)

package server

import (
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// 「[Opus 5.5] machineSaysOfNode in a build without ats-etcd: no machine is read, and none is given work.」
func machineSaysOfNode(*zap.SugaredLogger) func(machine string) (machineSaid, error) {
	return func(string) (machineSaid, error) {
		return machineSaid{}, errors.New("this build reads no etcd, where machines say themselves")
	}
}
