//go:build cgo && rustduckdb

package duckdbcgo

/*
#cgo CFLAGS: -I${SRCDIR}/../../../crates/ats-duckdb/include

#include "duckdb_ffi.h"
*/
import "C"

import errors "github.com/teranos/sacred-error"

// "DuckDB can report both itself from inside QNTX, through its duckdb_memory()
// 「[Opus 5.5] and current_setting('memory_limit'), but QNTX exposes neither today."」
// "Seems usefull"

// 「[Opus 5.5] MemorySaid is what one open DuckDB says of its memory.」
type MemorySaid struct {
	Kind                  string `json:"kind"`
	Of                    string `json:"of"`
	MemoryLimit           string `json:"memory_limit"`
	Threads               int64  `json:"threads"`
	MemoryUsageBytes      int64  `json:"memory_usage_bytes"`
	TemporaryStorageBytes int64  `json:"temporary_storage_bytes"`
}

// 「[Opus 5.5] Memory is every DuckDB open in this process, each as it says its memory.」
func Memory() ([]MemorySaid, error) {
	result := C.duckdb_memory_said()
	defer C.duckdb_memory_result_free(result)

	if !bool(result.success) {
		return nil, failed(result.error_msg, "failed to ask the open DuckDBs for their memory")
	}
	var said []MemorySaid
	if err := readBack([]byte(C.GoString(result.said_json)), &said); err != nil {
		return nil, errors.Wrap(err, "failed to parse what the open DuckDBs say of their memory")
	}
	return said, nil
}
