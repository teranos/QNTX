//go:build cgo && rustduckdb

package duckdbcgo

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats/storage"
)

// 「[Opus 5.6] A namespace of a kind this build does not know is listed with why its」
// 「[Opus 5.6] ns.toml did not read, and the one beside it as it is.」
func TestANamespaceOfAKindNobodyKnowsIsListedBesideTheOthers(t *testing.T) {
	at := t.TempDir()
	store, err := NewNamespaceStore("file://" + at)
	require.NoError(t, err)
	t.Cleanup(store.Close)

	defined := storage.NamespaceDefinition{Owner: "google:104729", Enabled: true, CreatedAt: "2026-08-17T09:00:00Z",
		Record: storage.NamespaceRecord{Kind: storage.RecordParquet}}
	require.NoError(t, store.Create("pond", defined))
	require.NoError(t, os.Mkdir(filepath.Join(at, "lake"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(at, "lake", "ns.toml"),
		[]byte("owner = \"google:104729\"\nenabled = true\ncreated_at = \"2026-08-17T09:00:00Z\"\n\n[record]\nkind = \"clay\"\n"), 0o644))

	found, err := store.List()
	require.NoError(t, err)
	require.Len(t, found, 2)
	assert.Equal(t, "lake", found[0].Name)
	assert.Nil(t, found[0].Definition)
	require.ErrorContains(t, found[0].Unread, "lake/ns.toml")
	assert.Equal(t, "pond", found[1].Name)
	assert.Equal(t, &defined, found[1].Definition)
	assert.NoError(t, found[1].Unread)
}
