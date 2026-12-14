package nodedid

import (
	"crypto/ed25519"
	"database/sql"

	errors "github.com/teranos/sacred-error"
)

type store struct {
	db *sql.DB
}

// ErrNoIdentity is a node that has never minted a key — the first-boot
// answer, named, so it can never be confused with a store that failed.
var ErrNoIdentity = errors.New("no node identity stored")

// Load returns the stored identity, or ErrNoIdentity when the node has none yet.
func (s *store) Load() (*Identity, error) {
	var privKey, pubKey []byte
	var did string
	var name, defaultNamespace sql.NullString
	err := s.db.QueryRow("SELECT private_key, public_key, did, name, default_namespace FROM node_identity WHERE id = 'self'").
		Scan(&privKey, &pubKey, &did, &name, &defaultNamespace)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoIdentity
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to load node identity")
	}
	return &Identity{
		PrivateKey:       ed25519.PrivateKey(privKey),
		PublicKey:        ed25519.PublicKey(pubKey),
		DID:              did,
		Name:             name.String,
		DefaultNamespace: defaultNamespace.String,
	}, nil
}

// 「[Opus 5.5] Save writes the identity. A node's key is written once; what is written」
// 「[Opus 5.5] again, at the start that names it (Named), is its name and its default's.」
func (s *store) Save(id *Identity) error {
	_, err := s.db.Exec(
		`INSERT INTO node_identity (id, private_key, public_key, did, name, default_namespace) VALUES ('self', ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name = excluded.name, default_namespace = excluded.default_namespace`,
		[]byte(id.PrivateKey), []byte(id.PublicKey), id.DID, nullable(id.Name), nullable(id.DefaultNamespace),
	)
	if err != nil {
		return errors.Wrap(err, "failed to save node identity")
	}
	return nil
}

// 「[Opus 5.5] nullable is an empty name as no name, as the rows made before names were kept.」
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
