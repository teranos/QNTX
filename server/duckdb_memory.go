//go:build cgo && rustduckdb && !quickdev

package server

import "github.com/teranos/QNTX/ats/storage/duckdbcgo"

func duckdbMemory() (any, error) { return duckdbcgo.Memory() }
