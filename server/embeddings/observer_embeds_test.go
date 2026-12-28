package embeddings

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	"go.uber.org/zap"
)

// 「[Fable 5.2] oneVector is an embedding provider that answers every text with one vector」
// 「[Fable 5.2] of the model m, and keeps what it was asked.」
type oneVector struct{ asked []string }

func (p *oneVector) GenerateEmbedding(text, _ string) (*EmbeddingResult, error) {
	p.asked = append(p.asked, text)
	return &EmbeddingResult{Embedding: []float32{1, 0}}, nil
}

func (p *oneVector) SerializeEmbedding(embedding []float32) ([]byte, error) {
	blob := make([]byte, 4*len(embedding))
	for i, f := range embedding {
		binary.LittleEndian.PutUint32(blob[i*4:], math.Float32bits(f))
	}
	return blob, nil
}

func (p *oneVector) DeserializeEmbedding(data []byte) ([]float32, error) {
	floats := make([]float32, len(data)/4)
	for i := range floats {
		floats[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))
	}
	return floats, nil
}

func (p *oneVector) ComputeSimilarity(_, _ []float32) (float32, error) { return 1, nil }

func (p *oneVector) GetModelInfo(string) (*ModelInfo, error) {
	return &ModelInfo{Name: "m", Dimensions: 2}, nil
}

// "a namespace remembers by meaning, in Qdrant."
//
// 「[Fable 5.2] An attestation nothing was embedded for yet is embedded when it is made, and」
// 「[Fable 5.2] one that already was is not embedded twice.」
func TestAnAttestationNotEmbeddedYetIsEmbeddedWhenItIsMade(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	store := storage.NewEmbeddingStore(db, zap.NewNop())
	provider := &oneVector{}
	observer := NewEmbeddingObserver(provider, store,
		storage.NewRichStore(db, nil, zap.NewNop().Sugar()), zap.NewNop().Sugar(), 0.5, nil, []string{"m"})
	said := &types.As{ID: "AS-said", Subjects: []string{"SESSION"}, Predicates: []string{"said"}, Contexts: []string{"work"},
		Attributes: map[string]any{"message": "a namespace remembers by meaning"}}

	observer.OnAttestationCreated(said)

	kept, err := store.GetBySource("attestation", "AS-said", "m")
	require.NoError(t, err, "the attestation was not embedded")
	assert.Equal(t, "a namespace remembers by meaning", kept.Text)
	assert.Equal(t, []string{"a namespace remembers by meaning"}, provider.asked)

	observer.OnAttestationCreated(said)
	assert.Len(t, provider.asked, 1, "an attestation already embedded was embedded again")
}
