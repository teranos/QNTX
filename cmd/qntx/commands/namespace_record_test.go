//go:build cgo && rustduckdb && !quickdev

package commands

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/storage/duckdbcgo"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/server/namespaces"
	errors "github.com/teranos/sacred-error"
)

// "what I want is for a Namespace to begin life dbless and enable either
// SQLite or parquet or Supabase later on"
func TestANamespaceWithNoStorageIsNotOpened(t *testing.T) {
	h := openedParquetNode(t)

	_, err := h.OpenNamespace("pond", storage.NamespaceRecord{Kind: storage.RecordNone})

	var storeless namespaces.NoStorage
	require.True(t, errors.As(err, &storeless), "opening a namespace with no storage answered %v", err)
	_, landed := h.landings["pond"]
	assert.False(t, landed, "a namespace with no storage was given a landing file")
}

// A sqlite namespace is its landing file and sends to nothing: a write is
// kept there, on this node.
func TestASqliteNamespaceKeepsItsWritesInItsFile(t *testing.T) {
	h := openedParquetNode(t)

	_, err := h.OpenNamespace("pond", storage.NamespaceRecord{Kind: storage.RecordSQLite})
	require.NoError(t, err)
	at := time.UnixMilli(1_700_000_000_000)
	require.NoError(t, h.landings["pond"].CreateAttestation(&types.As{ID: "AS-kept", Subjects: []string{"ALICE"},
		Predicates: []string{"knows"}, Contexts: []string{"work"}, Actors: []string{"human:bob"},
		Timestamp: at, Source: "test", CreatedAt: at}))
	h.CloseNamespace("pond")

	_, err = h.OpenNamespace("pond", storage.NamespaceRecord{Kind: storage.RecordSQLite})
	require.NoError(t, err)
	t.Cleanup(func() { h.CloseNamespace("pond") })
	assert.True(t, h.landings["pond"].AttestationExists("AS-kept"))
	_, sent := h.records["pond"]
	assert.False(t, sent, "a sqlite namespace was given a record to send to")
}

// afterSends is a record that counts what follows its sends.
type afterSends struct {
	record
	after *atomic.Int32
}

func (r afterSends) afterSend(name string) error {
	r.after.Add(1)
	return r.record.afterSend(name)
}

// 「[Fable 5.2] k, 2026-12-18: asked to end, the node had stopped serving and compacted」
// 「[Fable 5.2] Ground's record for 23 minutes before it would exit. The last send carries」
// 「[Fable 5.2] what landed, and nothing follows it.」
func TestTheLastSendOnTheWayOutIsNotFollowedByCompaction(t *testing.T) {
	h := openedParquetNode(t)
	duck, err := duckdbcgo.NewDuckdbStore(h.location, "pond")
	require.NoError(t, err)
	var after atomic.Int32
	_, err = h.sendsTo("pond", afterSends{parquetRecord{duck}, &after})
	require.NoError(t, err)
	landing := h.landings["pond"]
	at := time.UnixMilli(1_700_000_000_000)
	lands := func(id string) {
		require.NoError(t, landing.CreateAttestation(&types.As{ID: id, Subjects: []string{"ALICE"},
			Predicates: []string{"knows"}, Contexts: []string{"work"}, Actors: []string{"human:bob"},
			Timestamp: at, Source: "test", CreatedAt: at}))
	}

	lands("AS-while-it-runs")
	require.NoError(t, sendAndCompact(landing, afterSends{parquetRecord{duck}, &after}))
	require.EqualValues(t, 1, after.Load(), "a send while the node runs is followed by what the record does after one")

	lands("AS-on-the-way-out")
	require.EqualValues(t, 1, landing.unsent.Load())
	h.CloseNamespace("pond")

	assert.Zero(t, landing.unsent.Load(), "the last send left a row in the landing file")
	assert.EqualValues(t, 1, after.Load(), "the last send was followed by compaction")
}

func TestARecordOfAKindNobodyNamedIsRefused(t *testing.T) {
	h := openedParquetNode(t)

	_, err := h.OpenNamespace("pond", storage.NamespaceRecord{Kind: "mysql"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "mysql")
}
