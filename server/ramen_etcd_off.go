//go:build !(cgo && rustetcd)

package server

import errors "github.com/teranos/sacred-error"

// 「[Fable 5.2] placeKeys in a build without ats-etcd: an item is placed in etcd, and this build」
// 「[Fable 5.2] reaches none.」
func (s *QNTXServer) placeKeys() (placeKeeper, error) {
	return nil, errors.New("this build carries no ats-etcd, and an item is placed in the cluster's etcd: build with the rustetcd tag")
}
