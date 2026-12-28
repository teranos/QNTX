package server

import (
	"database/sql"
	"encoding/binary"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/teranos/QNTX/ats/so/actions/prompt"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	elementstorage "github.com/teranos/QNTX/element/storage"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	"github.com/teranos/QNTX/pulse/schedule"
	serverembeddings "github.com/teranos/QNTX/server/embeddings"
	"github.com/teranos/QNTX/server/namespaces"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] oneVector is an embedding provider that answers every text with one vector」
// 「[Fable 5.2] of the model m.」
type oneVector struct{}

func (oneVector) GenerateEmbedding(string, string) (*serverembeddings.EmbeddingResult, error) {
	return &serverembeddings.EmbeddingResult{Embedding: []float32{1, 0}}, nil
}

func (oneVector) GenerateBatchEmbeddings([]string, string) (*serverembeddings.BatchEmbeddingResult, error) {
	return &serverembeddings.BatchEmbeddingResult{}, nil
}

func (oneVector) GetModelInfo(string) (*serverembeddings.ModelInfo, error) {
	return &serverembeddings.ModelInfo{Name: "m", Dimensions: 2}, nil
}

func (oneVector) SerializeEmbedding(embedding []float32) ([]byte, error) {
	blob := make([]byte, 4*len(embedding))
	for i, f := range embedding {
		binary.LittleEndian.PutUint32(blob[i*4:], math.Float32bits(f))
	}
	return blob, nil
}

func (oneVector) DeserializeEmbedding(data []byte) ([]float32, error) {
	floats := make([]float32, len(data)/4)
	for i := range floats {
		floats[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))
	}
	return floats, nil
}

func (oneVector) ComputeSimilarity(_, _ []float32) (float32, error) { return 1, nil }

func (oneVector) Close() error { return nil }

// 「[Fable 5.2] namespaceOn is a namespace whose rows are all in the database given.」
func namespaceOn(t *testing.T, name string, db *sql.DB) *namespaces.Universe {
	t.Helper()
	u, err := namespaces.NewUniverse(name, namespaces.Made{
		Store:       stubStore{},
		Watchers:    storage.NewWatcherStore(db),
		Schedules:   schedule.NewStore(db),
		Canvas:      elementstorage.NewCanvasStore(db),
		Embeddings:  storage.NewEmbeddingStore(db, zap.NewNop()),
		Rich:        storage.NewRichStore(db, nil, zap.NewNop().Sugar()),
		Executions:  schedule.NewExecutionStore(db),
		Prompts:     prompt.NewPromptStore(db, stubStore{}),
		Aliases:     storage.NewAliasStore(db),
		Queries:     storage.NewSQLQueryStore(db),
		Operational: db,
		Sqlite:      db,
	})
	require.NoError(t, err)
	return u
}

// "a namespace remembers by meaning, in Qdrant."
//
// 「[Fable 5.2] What is attested in a namespace is embedded into that namespace and into no」
// 「[Fable 5.2] other, and a namespace started again embeds it once.」
func TestWhatIsAttestedInANamespaceIsEmbeddedIntoIt(t *testing.T) {
	t.Cleanup(storage.ClearObservers)
	s := &QNTXServer{
		held:             servingOne(qntxtest.CreateTestDB(t), stubStore{}),
		logger:           zap.NewNop().Sugar(),
		embeddingService: oneVector{},
	}
	served := s.held.ServedUniverse()
	pond := namespaceOn(t, "pond", qntxtest.CreateTestDB(t))
	require.NoError(t, s.rememberIn(served))
	require.NoError(t, s.rememberIn(pond))

	storage.NotifyObserversSync("pond", &types.As{ID: "AS-said", Subjects: []string{"SESSION"},
		Predicates: []string{"said"}, Contexts: []string{"work"},
		Attributes: map[string]any{"message": "said in pond"}})

	kept, err := pond.Embeddings().GetBySource("attestation", "AS-said", "m")
	require.NoError(t, err, "what was attested in pond was not embedded into pond")
	assert.Equal(t, "said in pond", kept.Text)
	_, err = served.Embeddings().GetBySource("attestation", "AS-said", "m")
	assert.True(t, errors.Is(err, storage.ErrNotFound), "what was attested in pond was embedded into %s: %v", served.Name(), err)

	require.NoError(t, s.rememberIn(pond))
	assert.Equal(t, 1, storage.Observing("pond"), "a namespace started again embeds what is attested there more than once")
}
