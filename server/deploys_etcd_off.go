//go:build !(cgo && rustetcd)

package server

import errors "github.com/teranos/sacred-error"

// 「[Opus 5.5] deployKeys in a build without ats-etcd: a deploy is asked in etcd, and this」
// 「[Opus 5.5] build reaches none.」
func (s *QNTXServer) deployKeys() (deployKeeper, error) {
	return nil, errors.New("this build carries no ats-etcd, and a deploy is asked in the cluster's etcd: build with the rustetcd tag")
}
