package auth

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"github.com/teranos/QNTX/internal/sqlclose"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

type credentialStore struct {
	db     *sql.DB
	logger *zap.SugaredLogger
}

func newCredentialStore(db *sql.DB, logger *zap.SugaredLogger) *credentialStore {
	return &credentialStore{db: db, logger: logger}
}

// keyOf is how a credential's bytes are named in the store: the id column,
// and the id every row about it carries.
func keyOf(credID []byte) string {
	return hex.EncodeToString(credID)
}

// save enrols a credential at the node's own door, which is the one onto
// default, under the handle every passkey made before per-User handles carries.
func (s *credentialStore) save(cred webauthn.Credential, ownerDID, admittedAs string) error {
	return s.saveAt(cred, ownerDID, admittedAs, NamespaceDefault(), legacyUserHandle)
}

// saveAt enrols a credential at one door, under the user handle it was made
// for. The door is where the key was made, and a key made at one door is
// refused by every browser at any other.
func (s *credentialStore) saveAt(cred webauthn.Credential, ownerDID, admittedAs, door, userHandle string) error {
	id := keyOf(cred.ID)
	// §7.1 step 27: the transports the authenticator reported, and whether it verified the user.
	transports, err := json.Marshal(cred.Transport)
	if err != nil {
		return errors.Wrapf(err, "failed to write down the transports of credential %s", id)
	}
	_, err = s.db.Exec(
		`INSERT INTO webauthn_credentials (id, credential_id, public_key, attestation_type, aaguid, sign_count, backup_eligible, backup_state, owner_did, admitted_as, door, user_handle, transports, uv_initialized)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, cred.ID, cred.PublicKey, cred.AttestationType, cred.Authenticator.AAGUID, cred.Authenticator.SignCount,
		cred.Flags.BackupEligible, cred.Flags.BackupState, ownerDID, admittedAs, door, userHandle,
		string(transports), cred.Flags.UserVerified,
	)
	if err != nil {
		return errors.Wrapf(err, "failed to save credential %s for %s at door %q (admitted as %q)", id, ownerDID, door, admittedAs)
	}
	// The device that enrolled it is the first device it stands on.
	return s.addOwner(cred.ID, ownerDID, admittedAs)
}

// A passkey stands on several devices. Apple copies one from a phone to a
// laptop, and each device derives its own key from it. Each device it stands
// on records the key it derived, under the provider-proven admission it first
// answered on; the device that enrolled it is the first.
//
// "Clearly I want the honest model."

// ownersOf returns the keys of every device this credential stands on. Empty
// for a key nobody enrolled, which is an answer and not a read failure.
func (s *credentialStore) ownersOf(credID []byte) (_ []string, err error) {
	id := keyOf(credID)
	rows, err := s.db.Query(`SELECT owner_did FROM webauthn_credential_owners WHERE id = ? ORDER BY created_at`, id)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read the devices credential %s stands on", id)
	}
	defer func() { err = sqlclose.With(err, rows.Close(), "rows for ownersOf") }()

	var owners []string
	for rows.Next() {
		var owner string
		if err := rows.Scan(&owner); err != nil {
			return nil, errors.Wrapf(err, "failed to scan a device credential %s stands on", id)
		}
		owners = append(owners, owner)
	}
	return owners, rows.Err()
}

// addOwner records one more device this credential stands on. The same
// device answering again is the same device, not a second row.
func (s *credentialStore) addOwner(credID []byte, ownerDID, admittedAs string) error {
	id := keyOf(credID)
	_, err := s.db.Exec(
		`INSERT OR IGNORE INTO webauthn_credential_owners (id, owner_did, admitted_as) VALUES (?, ?, ?)`,
		id, ownerDID, admittedAs,
	)
	if err != nil {
		return errors.Wrapf(err, "failed to record that credential %s stands on %s (admitted as %q)", id, ownerDID, admittedAs)
	}
	return nil
}

// doorOf returns the door a credential was made at, or empty when the node
// holds no such key. Empty is an answer, not a read failure.
func (s *credentialStore) doorOf(credID []byte) (string, error) {
	id := keyOf(credID)
	var door string
	err := s.db.QueryRow(
		`SELECT door FROM webauthn_credentials WHERE id = ?`, id,
	).Scan(&door)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", errors.Wrapf(err, "failed to read the door credential %s was made at", id)
	}
	return door, nil
}

// userHandleOf returns the user handle a credential was made under, and false
// when the node holds no such key.
func (s *credentialStore) userHandleOf(credID []byte) (string, bool, error) {
	id := keyOf(credID)
	var handle string
	err := s.db.QueryRow(`SELECT user_handle FROM webauthn_credentials WHERE id = ?`, id).Scan(&handle)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, errors.Wrapf(err, "failed to read the user handle credential %s was made under", id)
	}
	return handle, true, nil
}

// admittedAs returns the identity whose session enrolled this credential — the
// account a fingerprint stands in for. Empty means the credential was enrolled
// without one, so it can speak for no account.
func (s *credentialStore) admittedAs(credID []byte) (string, error) {
	id := keyOf(credID)
	var identity string
	err := s.db.QueryRow(
		`SELECT admitted_as FROM webauthn_credentials WHERE id = ?`, id,
	).Scan(&identity)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", errors.Wrapf(err, "failed to read the admitting identity of credential %s", id)
	}
	return identity, nil
}

// owner returns the DID this deployment's credentials belong to, or empty when
// none has been established. Registration admits one owner today, so the first
// non-empty answer is the answer.
func (s *credentialStore) owner() (string, error) {
	var owner string
	err := s.db.QueryRow(
		`SELECT owner_did FROM webauthn_credentials WHERE owner_did != '' ORDER BY created_at LIMIT 1`,
	).Scan(&owner)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", errors.Wrap(err, "failed to read the registered owner DID")
	}
	return owner, nil
}

// forget deletes a credential and every device it stood on. A device nobody
// can assert is a row that admits nobody, so the rows go rather than being
// marked.
func (s *credentialStore) forget(credID []byte) error {
	id := keyOf(credID)
	result, err := s.db.Exec(`DELETE FROM webauthn_credentials WHERE id = ?`, id)
	if err != nil {
		return errors.Wrapf(err, "failed to delete credential %s", id)
	}
	dropped, err := result.RowsAffected()
	if err != nil {
		return errors.Wrapf(err, "failed to read how many rows credential %s deleted", id)
	}
	if dropped == 0 {
		return errors.Newf("credential %s was not there to delete", id)
	}
	if _, err := s.db.Exec(`DELETE FROM webauthn_credential_owners WHERE id = ?`, id); err != nil {
		return errors.Wrapf(err, "failed to forget the devices credential %s stood on", id)
	}
	return nil
}

// credentialColumns is what a webauthn.Credential is built from. The two
// readers below differ only in what they ask for, so the shape is named once.
const credentialColumns = `credential_id, public_key, attestation_type, aaguid, sign_count, backup_eligible, backup_state, transports`

// doorCredentials returns the keys made at one door. A ceremony runs against
// one relying party, so it is offered the keys that relying party made and no
// others — the rest are keys the browser would refuse, and offering them says
// an account exists somewhere the caller was not asking about.
func (s *credentialStore) doorCredentials(door string) (_ []webauthn.Credential, err error) {
	rows, err := s.db.Query(`SELECT `+credentialColumns+` FROM webauthn_credentials WHERE door = ?`, door)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to query the credentials made at door %q", door)
	}
	defer func() { err = sqlclose.With(err, rows.Close(), "rows for doorCredentials") }()

	return scanCredentials(rows)
}

// doorCredentialsFor returns the keys enrolled at one door under any of these
// routes: every way auth.root_identities reaches one User (ADR-031). A passkey
// is the second half of an admission, so a login is offered that person's
// devices and nobody else's. Offering every key at the door let a browser
// holding several assert one enrolled by somebody else's ceremony, and be
// refused for it.
//
// "I am still a root identity. And I am the owner. It's not like there is another
// owner. I'm the only one."
func (s *credentialStore) doorCredentialsFor(door string, routes []string) (_ []webauthn.Credential, err error) {
	if len(routes) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT `+credentialColumns+` FROM webauthn_credentials WHERE door = ? AND admitted_as IN (`+placeholders(len(routes))+`)`,
		append([]any{door}, asAny(routes)...)...)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to query the credentials %v made at door %q", routes, door)
	}
	defer func() { err = sqlclose.With(err, rows.Close(), "rows for doorCredentialsFor") }()

	return scanCredentials(rows)
}

// existsForAny reports whether any of these routes has a device: whether the
// person they reach has stood on one anywhere.
func (s *credentialStore) existsForAny(routes []string) (bool, error) {
	if len(routes) == 0 {
		return false, nil
	}
	var count int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM webauthn_credentials WHERE admitted_as IN (`+placeholders(len(routes))+`)`, asAny(routes)...,
	).Scan(&count)
	if err != nil {
		return false, errors.Wrapf(err, "failed to count webauthn credentials for %v", routes)
	}
	return count > 0, nil
}

// placeholders is n question marks for an IN clause.
func placeholders(n int) string {
	marks := make([]byte, 0, 2*n)
	for i := 0; i < n; i++ {
		if i > 0 {
			marks = append(marks, ',')
		}
		marks = append(marks, '?')
	}
	return string(marks)
}

func asAny(routes []string) []any {
	args := make([]any, len(routes))
	for i, r := range routes {
		args[i] = r
	}
	return args
}

func scanCredentials(rows *sql.Rows) ([]webauthn.Credential, error) {
	var creds []webauthn.Credential
	for rows.Next() {
		var (
			credID          []byte
			publicKey       []byte
			attestationType string
			aaguid          []byte
			signCount       uint32
			backupEligible  bool
			backupState     bool
			transportsKept  string
			transports      []protocol.AuthenticatorTransport
		)
		if err := rows.Scan(&credID, &publicKey, &attestationType, &aaguid, &signCount, &backupEligible, &backupState, &transportsKept); err != nil {
			return nil, errors.Wrap(err, "failed to scan webauthn credential row")
		}
		if err := json.Unmarshal([]byte(transportsKept), &transports); err != nil {
			return nil, errors.Wrapf(err, "the transports kept for credential %x do not read", credID)
		}
		creds = append(creds, webauthn.Credential{
			ID:              credID,
			PublicKey:       publicKey,
			AttestationType: attestationType,
			// §5.8.3: the transports kept for it. Firefox 156 below macOS 26.4
			// sends a sign-in whose allow list names neither internal nor hybrid
			// to its security-key stack, so a platform passkey reports both.
			Transport: transports,
			Flags: webauthn.CredentialFlags{
				BackupEligible: backupEligible,
				BackupState:    backupState,
			},
			Authenticator: webauthn.Authenticator{
				AAGUID:    aaguid,
				SignCount: signCount,
			},
		})
	}
	return creds, rows.Err()
}

// answered records what a sign-in said of the credential (§7.2 step 24): its
// counter, whether it is backed up now, and that it verified the user once it has.
func (s *credentialStore) answered(cred webauthn.Credential) error {
	id := keyOf(cred.ID)
	_, err := s.db.Exec(
		`UPDATE webauthn_credentials SET sign_count = ?, backup_state = ?, uv_initialized = (uv_initialized OR ?) WHERE id = ?`,
		cred.Authenticator.SignCount, cred.Flags.BackupState, cred.Flags.UserVerified, id,
	)
	if err != nil {
		return errors.Wrapf(err, "failed to record what credential %s answered with", id)
	}
	return nil
}

func (s *credentialStore) exists() (bool, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM webauthn_credentials`).Scan(&count)
	if err != nil {
		return false, errors.Wrap(err, "failed to count webauthn credentials")
	}
	return count > 0, nil
}
