//go:build !cgo || !rustduckdb || quickdev

package server

import errors "github.com/teranos/sacred-error"

func duckdbMemory() (any, error) {
	return nil, errors.New("this build links no DuckDB, so none says its memory")
}
