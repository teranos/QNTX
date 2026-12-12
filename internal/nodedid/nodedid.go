package nodedid

import (
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"

	"github.com/teranos/QNTX/internal/access"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// Identity is a node's signer identity (ADR-010's third layer).
type Identity struct {
	PrivateKey ed25519.PrivateKey
	PublicKey  ed25519.PublicKey
	DID        string
	// 「[Opus 5.5] Name is what the node was named, once (Named). Empty on a node made」
	// 「[Opus 5.5] before its name was kept, until its next start.」
	Name string
	// 「[Opus 5.5] DefaultNamespace is what the node's default namespace is called, once.」
	DefaultNamespace string
}

// IdentityStore is where a backend keeps the node's signer identity.
// Load returns nil when the node has none yet, which is how first boot is
// told apart from a read failure.
type IdentityStore interface {
	Load() (*Identity, error)
	Save(*Identity) error
}

// Handler holds the node's DID identity and serves the DID document.
type Handler struct {
	DID         string
	PublicKey   ed25519.PublicKey
	PrivateKey  ed25519.PrivateKey
	didDocument []byte
	logger      *zap.SugaredLogger
}

// 「[Opus 5.5] StoreOf is the identity store a node keeps in its SQLite database.」
func StoreOf(db *sql.DB) IdentityStore {
	return &store{db: db}
}

// New loads the node identity from SQLite, or generates one on first boot.
func New(db *sql.DB, logger *zap.SugaredLogger) (*Handler, error) {
	return NewWithStore(&store{db: db}, logger)
}

// NewWithStore is New against any backend's store.
func NewWithStore(s IdentityStore, logger *zap.SugaredLogger) (*Handler, error) {
	id, err := s.Load()
	if err != nil && !errors.Is(err, ErrNoIdentity) {
		return nil, err
	}

	if errors.Is(err, ErrNoIdentity) {
		id, err = generate()
		if err != nil {
			return nil, err
		}
		if err := s.Save(id); err != nil {
			return nil, err
		}
		logger.Debugw("Generated node DID", "did", id.DID)
	} else {
		logger.Debugw("Loaded node DID", "did", id.DID)
	}

	doc, err := buildDIDDocument(id.DID, id.PublicKey)
	if err != nil {
		return nil, errors.Wrap(err, "failed to build DID document")
	}

	// TODO(#580): Resolve peer-attested vanity name for this node DID
	return &Handler{
		DID:         id.DID,
		PublicKey:   id.PublicKey,
		PrivateKey:  id.PrivateKey,
		didDocument: doc,
		logger:      logger,
	}, nil
}

func generate() (*Identity, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, errors.Wrap(err, "failed to generate ed25519 keypair")
	}
	did := access.EncodeDIDKey(pub)
	return &Identity{
		PrivateKey: priv,
		PublicKey:  pub,
		DID:        did,
	}, nil
}

type didDocument struct {
	Context            string               `json:"@context"`
	ID                 string               `json:"id"`
	VerificationMethod []verificationMethod `json:"verificationMethod"`
	Authentication     []string             `json:"authentication"`
}

type verificationMethod struct {
	ID                 string `json:"id"`
	Type               string `json:"type"`
	Controller         string `json:"controller"`
	PublicKeyMultibase string `json:"publicKeyMultibase"`
}

// KeyIDOf is the id a did:key's one verification method goes by: the DID, and
// for its fragment the multibase-encoded public key, which is the
// method-specific-id.
func KeyIDOf(did string) string {
	return did + "#" + did[len("did:key:"):]
}

// KeyID is the id the node's DID document gives its key, which a signature
// made with the node's key names it by.
func (h *Handler) KeyID() string {
	return KeyIDOf(h.DID)
}

func buildDIDDocument(did string, pub ed25519.PublicKey) ([]byte, error) {
	fragment := did[len("did:key:"):]
	vmID := KeyIDOf(did)

	doc := didDocument{
		Context: "https://www.w3.org/ns/did/v1",
		ID:      did,
		VerificationMethod: []verificationMethod{{
			ID:                 vmID,
			Type:               "Ed25519VerificationKey2020",
			Controller:         did,
			PublicKeyMultibase: fragment,
		}},
		Authentication: []string{vmID},
	}

	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal DID document")
	}
	return data, nil
}
