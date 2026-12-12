//go:build cgo && rustduckdb

package duckdbcgo

import "github.com/teranos/QNTX/internal/access"

// The node these tests stand in for was made before its default was named
// after it, so its default is named as such a node's is (ADR-026).
func init() {
	if err := access.NameDefault(access.NamespaceDefaultOfOld); err != nil {
		panic(err)
	}
}
