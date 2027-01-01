//go:build cgo && rustduckdb && rustfirestore && !quickdev

package commands

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
)

// 「[Opus 5.6] firestoreNamed is the record a test gives a namespace and how it is let in:」
// 「[Opus 5.6] the emulator scripts/with-firestore.sh starts and names, or Google's own.」
func firestoreNamed(t *testing.T) (storage.NamespaceRecord, func(context.Context) (string, error)) {
	t.Helper()
	project, token := os.Getenv("QNTX_FIRESTORE_PROJECT"), os.Getenv("QNTX_FIRESTORE_TOKEN")
	if host := os.Getenv("FIRESTORE_EMULATOR_HOST"); host != "" {
		was := firestoreAt
		firestoreAt = "http://" + host
		t.Cleanup(func() { firestoreAt = was })
		project, token = "demo-qntx", "owner"
	}
	require.NotEmpty(t, project, "no Firestore is named; run under scripts/with-firestore.sh")
	require.NotEmpty(t, token, "QNTX_FIRESTORE_PROJECT is named and QNTX_FIRESTORE_TOKEN is not")
	return storage.NamespaceRecord{Kind: storage.RecordFirestore, Project: project},
		func(context.Context) (string, error) { return token, nil }
}

// 「[Opus 5.6] A write lands in one node's file for the namespace and is sent to Firestore」
// 「[Opus 5.6] as the namespace closes; a second node, opening the namespace on an empty」
// 「[Opus 5.6] file, takes it in.」
func TestAFirestoreNamespaceSendsAndTakesIn(t *testing.T) {
	kept, token := firestoreNamed(t)
	name := fmt.Sprintf("Pond %d", time.Now().UnixNano())

	first := openedParquetNode(t)
	first.SetGoogle(token)
	_, err := first.OpenNamespace(name, kept)
	require.NoError(t, err)
	at := time.UnixMilli(1_700_000_000_000)
	require.NoError(t, first.landings[name].CreateAttestation(&types.As{ID: "AS-sent", Subjects: []string{"ALICE"},
		Predicates: []string{"knows"}, Contexts: []string{"work"}, Actors: []string{"human:bob"},
		Timestamp: at, Source: "test", CreatedAt: at}))
	first.CloseNamespace(name)

	second := openedParquetNode(t)
	second.SetGoogle(token)
	_, err = second.OpenNamespace(name, kept)
	require.NoError(t, err)
	t.Cleanup(func() { second.CloseNamespace(name) })
	assert.True(t, second.landings[name].AttestationExists("AS-sent"), "the second node did not take in what the first sent")
}

func TestAFirestoreNamespaceWaitsForTheNodeToBeLetIn(t *testing.T) {
	_, err := openedParquetNode(t).OpenNamespace("pond", storage.NamespaceRecord{Kind: storage.RecordFirestore, Project: "demo-qntx"})
	require.ErrorContains(t, err, "not let in at Google yet")
}
