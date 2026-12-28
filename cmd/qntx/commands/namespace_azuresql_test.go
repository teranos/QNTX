//go:build cgo && rustduckdb && rustazuresql && !quickdev

package commands

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats/storage/azuresqlcgo"
	"github.com/teranos/QNTX/ats/types"
)

// 「[Opus 5.6] at the SQL Server QNTX_AZURESQL names, logged in to as it says.」
func azureSQLRecordAt(t *testing.T, connection, namespace string) *azureSQLRecord {
	t.Helper()
	store, err := azuresqlcgo.NewAzureSQLStore(connection, namespace, nil)
	require.NoError(t, err)
	return &azureSQLRecord{AzureSQLStore: store, at: "test/" + namespace}
}

func said(id string) *types.As {
	at := time.UnixMilli(1_700_000_000_000)
	return &types.As{ID: id, Subjects: []string{"ALICE"}, Predicates: []string{"knows"}, Contexts: []string{"work"},
		Actors: []string{"human:bob"}, Timestamp: at, Source: "test", CreatedAt: at}
}

// 「[Opus 5.6] A write lands in one node's file and is sent as the namespace closes; a second」
// 「[Opus 5.6] node, opening the namespace on an empty file, takes it in.」
func TestAnAzureSQLNamespaceSendsAndTakesIn(t *testing.T) {
	connection, named := os.LookupEnv("QNTX_AZURESQL")
	require.True(t, named, "QNTX_AZURESQL names no SQL Server; run under scripts/with-sqlserver.sh")
	name := fmt.Sprintf("pond_%d_%d", os.Getpid(), time.Now().UnixNano())

	first := openedParquetNode(t)
	_, err := first.sendsTo(name, azureSQLRecordAt(t, connection, name))
	require.NoError(t, err)
	require.NoError(t, first.landings[name].CreateAttestation(said("AS-sent")))
	first.CloseNamespace(name)

	// 「[Opus 5.6] Its record was empty when it first opened, and it is held whole all the」
	// 「[Opus 5.6] same: its second open reaches nobody.」
	const nowhere = "Server=tcp:127.0.0.1,1;Database=none"
	_, err = first.sendsTo(name, azureSQLRecordAt(t, nowhere, name))
	require.NoError(t, err, "a namespace that began empty asked its record again")
	first.CloseNamespace(name)

	second := openedParquetNode(t)
	_, err = second.sendsTo(name, azureSQLRecordAt(t, connection, name))
	require.NoError(t, err)
	assert.True(t, second.landings[name].AttestationExists("AS-sent"), "the second node did not take in what the first sent")

	// 「[Opus 5.6] Held whole, so it opens on a record nobody can reach, and what it takes」
	// 「[Opus 5.6] then waits in the landing file for one that answers.」
	second.CloseNamespace(name)
	_, err = second.sendsTo(name, azureSQLRecordAt(t, nowhere, name))
	require.NoError(t, err, "a paused record kept its namespace from opening")
	require.NoError(t, second.landings[name].CreateAttestation(said("AS-waited")))
	second.CloseNamespace(name)

	_, err = second.sendsTo(name, azureSQLRecordAt(t, connection, name))
	require.NoError(t, err)
	t.Cleanup(func() { second.CloseNamespace(name) })
	record := azureSQLRecordAt(t, connection, name)
	t.Cleanup(func() { require.NoError(t, record.Close()) })
	assert.Eventually(t, func() bool { return record.AttestationExists("AS-waited") }, 30*time.Second, 200*time.Millisecond,
		"what waited was not sent once the namespace was open")
}
