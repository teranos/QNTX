//go:build !(cgo && rustetcd)

package server

import (
	"github.com/teranos/QNTX/internal/cluster"
	appcfg "github.com/teranos/QNTX/internal/config"
)

// 「[Fable 5.2] clusterStore in a build without ats-etcd: none, and the node is in no cluster.」
func clusterStore(*appcfg.Config) cluster.Store { return nil }
