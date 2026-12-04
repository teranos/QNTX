package nodedid

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	qntxtest "github.com/teranos/QNTX/internal/testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func testLogger() *zap.SugaredLogger {
	return zap.NewNop().Sugar()
}

func TestGenerateAndPersist(t *testing.T) {
	db := qntxtest.CreateTestDB(t)

	// First call generates a new identity
	h1, err := New(db, testLogger())
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(h1.DID, "did:key:z"))
	assert.Len(t, h1.PublicKey, ed25519.PublicKeySize)
	assert.Len(t, h1.PrivateKey, ed25519.PrivateKeySize)

	// Second call loads the same identity
	h2, err := New(db, testLogger())
	require.NoError(t, err)
	assert.Equal(t, h1.DID, h2.DID)
	assert.Equal(t, h1.PublicKey, h2.PublicKey)
	assert.Equal(t, h1.PrivateKey, h2.PrivateKey)
}

// memIdentityStore is an in-memory IdentityStore, standing in for a backend
// that is not SQLite. ADR-024 puts node identity under a parquet prefix.
type memIdentityStore struct {
	saved *Identity
}

func (m *memIdentityStore) Load() (*Identity, error) {
	if m.saved == nil {
		return nil, ErrNoIdentity
	}
	return m.saved, nil
}

func (m *memIdentityStore) Save(id *Identity) error {
	m.saved = id
	return nil
}

// Whatever implements IdentityStore has to hold the same line SQLite does:
// generate once, then return that same key on every later load.
func TestIdentityStoreContract(t *testing.T) {
	store := &memIdentityStore{}

	h1, err := NewWithStore(store, testLogger())
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(h1.DID, "did:key:z"))
	assert.Len(t, h1.PrivateKey, ed25519.PrivateKeySize)

	h2, err := NewWithStore(store, testLogger())
	require.NoError(t, err)
	assert.Equal(t, h1.DID, h2.DID)
	assert.Equal(t, h1.PublicKey, h2.PublicKey)
	assert.Equal(t, h1.PrivateKey, h2.PrivateKey)
}

func TestDIDDocument(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	h, err := New(db, testLogger())
	require.NoError(t, err)

	var doc didDocument
	err = json.Unmarshal(h.didDocument, &doc)
	require.NoError(t, err)

	assert.Equal(t, "https://www.w3.org/ns/did/v1", doc.Context)
	assert.Equal(t, h.DID, doc.ID)
	require.Len(t, doc.VerificationMethod, 1)
	assert.Equal(t, "Ed25519VerificationKey2020", doc.VerificationMethod[0].Type)
	assert.Equal(t, h.DID, doc.VerificationMethod[0].Controller)
	require.Len(t, doc.Authentication, 1)
	assert.Equal(t, doc.VerificationMethod[0].ID, doc.Authentication[0])
}

func TestHandleDIDDocument(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	h, err := New(db, testLogger())
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/.well-known/did.json", nil)
	rec := httptest.NewRecorder()

	h.HandleDIDDocument(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "application/did+json", rec.Header().Get("Content-Type"))

	var doc didDocument
	err = json.Unmarshal(rec.Body.Bytes(), &doc)
	require.NoError(t, err)
	assert.Equal(t, h.DID, doc.ID)
}

// "The Node should state their own name right?"
func TestDIDDocumentSaysTheNodesNameAndOrigin(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	h, err := New(db, testLogger())
	require.NoError(t, err)

	require.NoError(t, h.Says("l", "http://l.localhost:8780"))

	rec := httptest.NewRecorder()
	h.HandleDIDDocument(rec, httptest.NewRequest(http.MethodGet, "/.well-known/did.json", nil))

	var doc didDocument
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &doc))
	assert.Equal(t, h.DID, doc.ID)
	assert.Equal(t, "l", doc.Name)
	assert.Equal(t, "http://l.localhost:8780", doc.Origin)
	require.Len(t, doc.VerificationMethod, 1, "the key is still said")
}

func TestSignAndVerify(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	h, err := New(db, testLogger())
	require.NoError(t, err)

	msg := []byte("hello from this node")
	sig := ed25519.Sign(h.PrivateKey, msg)
	assert.True(t, ed25519.Verify(h.PublicKey, msg, sig))
}
