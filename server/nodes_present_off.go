//go:build !(cgo && rustetcd)

package server

import appcfg "github.com/teranos/QNTX/internal/config"

// presenceOfNode in a build without ats-etcd: none, and every peer is asked.
func presenceOfNode(*appcfg.Config) presenceKeeper { return nil }
