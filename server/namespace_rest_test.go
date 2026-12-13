package server

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/so/actions/prompt"
	"github.com/teranos/QNTX/ats/storage"
	elementstorage "github.com/teranos/QNTX/element/storage"
	"github.com/teranos/QNTX/pulse/schedule"
	"github.com/teranos/QNTX/server/namespaces"
	"go.uber.org/zap"
)

// 「[Opus 5.5] restingStore and restingWatchers stand in for what a namespace holds: this」
// 「[Opus 5.5] test is about what it starts and stops.」
type restingStore struct{ ats.AttestationStore }
type restingWatchers struct{ storage.Watchers }

// 「[Opus 5.5] A namespace that rests and is named again starts again. It watches once, not」
// 「[Opus 5.5] once more for each time it started, and stopping it leaves nothing watching.」
func TestANamespaceStartedAgainWatchesOnceAndStoppedWatchesNot(t *testing.T) {
	const ns = "rests-and-wakes"
	s := &QNTXServer{logger: zap.NewNop().Sugar()}

	s.keepStanding(ns, &standingObserver{namespace: ns})
	s.keepStanding(ns, &standingObserver{namespace: ns})
	assert.Equal(t, 1, storage.Observing(ns), "a namespace started twice watches twice")

	u, err := namespaces.NewUniverse(ns, namespaces.Made{Store: restingStore{}, Watchers: restingWatchers{}, Schedules: &schedule.Store{}, Canvas: &elementstorage.CanvasStore{}, Embeddings: &storage.EmbeddingStore{}, Rich: &storage.RichStore{}, Executions: &schedule.ExecutionStore{}, Prompts: &prompt.PromptStore{}, Aliases: &storage.AliasStore{}, Queries: &storage.SQLQueryStore{}, Operational: &sql.DB{}, Sqlite: &sql.DB{}})
	require.NoError(t, err)
	s.stopNamespace(u)
	assert.Equal(t, 0, storage.Observing(ns), "a stopped namespace still watches")
}
