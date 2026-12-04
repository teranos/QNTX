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

	doc, err := buildDIDDocument(id.DID, id.PublicKey, "", "")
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
	// "The Node should state their own name right?"
	// 「[Fable 5.2] Name is `[node] name`. Origin is what a request signed for this node must name.」
	Name   string `json:"name,omitempty"`
	Origin string `json:"origin,omitempty"`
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

// 「[Fable 5.2] Says puts the node's name and the origin it accepts a signature for in its」
// 「[Fable 5.2] DID document, beside its key.」
func (h *Handler) Says(name, origin string) error {
	doc, err := buildDIDDocument(h.DID, h.PublicKey, name, origin)
	if err != nil {
		return err
	}
	h.didDocument = doc
	return nil
}

func buildDIDDocument(did string, pub ed25519.PublicKey, name, origin string) ([]byte, error) {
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
		Name:           name,
		Origin:         origin,
	}

	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal DID document")
	}
	return data, nil
}
