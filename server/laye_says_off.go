//go:build !(cgo && rustetcd)

package server

import "github.com/teranos/QNTX/server/auth"

// layeSays in a build without ats-etcd: none.
func layeSays() auth.LayeSays { return nil }

// 「[Opus 5.5] layeUserOf in a build without ats-etcd: none.」
func layeUserOf() auth.LayeUserOf { return nil }
