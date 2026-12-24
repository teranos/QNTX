//go:build cgo && rustduckdb && !quickdev

package server

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/server/subsystem"
)

// "make sure QNTX can boot under a minute"
//
// 「[Opus 5.6] A node that stops leaves no log beside a subsystem's DuckDB for the next start to read」
// 「[Opus 5.6] back, and what was written is in the file.」
func TestAStoppedNodeLeavesASubsystemsDuckDBWithoutALog(t *testing.T) {
	srv, f := linkedServer(t)
	srv.dbPath = filepath.Join(t.TempDir(), "qntx.db")
	migrations := []subsystem.Migration{{Version: "kept-001", SQL: "CREATE TABLE kept (id VARCHAR PRIMARY KEY);"}}
	held, err := f.host.Held("kept", migrations)
	require.NoError(t, err)
	_, err = held.Exec("INSERT INTO kept VALUES (?)", "one")
	require.NoError(t, err)
	path, err := heldPath(srv.dbPath, "kept")
	require.NoError(t, err)
	behind, err := logOf(path)
	require.NoError(t, err)
	require.NotZero(t, behind, "what was written is in the log until it is folded in")

	require.NoError(t, srv.Stop())
	behind, err = logOf(path)
	require.NoError(t, err)
	assert.Zero(t, behind)
	_, err = held.Exec("INSERT INTO kept VALUES (?)", "two")
	assert.Error(t, err, "what comes after is refused, not lost")

	again, err := openHeld(path, migrations)
	require.NoError(t, err)
	defer again.Close()
	var rows []struct {
		ID string `json:"id"`
	}
	require.NoError(t, again.Query(&rows, "SELECT id FROM kept"))
	require.Len(t, rows, 1)
	assert.Equal(t, "one", rows[0].ID)
}
