//go:build cgo && rustduckdb && rustfirestore && !quickdev

package commands

import (
	"context"

	"github.com/teranos/QNTX/ats/storage/firestorecgo"
	errors "github.com/teranos/sacred-error"
)

// firestoreAt is where Firestore answers. A test names the emulator.
var firestoreAt = firestorecgo.Google

// "so we want a Firestore Namespace, store and retrieved as attestations"
//
// firestoreRecord is a namespace's record in Firestore: its own documents in
// the project its ns.toml names.
type firestoreRecord struct{ *firestorecgo.FirestoreStore }

func (firestoreRecord) what() string { return "the firestore store" }

// afterSend has nothing to do: a send is documents, and Firestore keeps no
// files to compact.
func (firestoreRecord) afterSend(string) error { return nil }

// openFirestoreRecord opens a namespace's documents in project, let in as the
// node is.
func openFirestoreRecord(project, namespace string, token func(context.Context) (string, error)) (record, error) {
	store, err := firestorecgo.NewFirestoreStore(firestoreAt, project, namespace, token)
	if err != nil {
		return nil, errors.Wrapf(err, "the firestore record of %s did not open", namespace)
	}
	return firestoreRecord{store}, nil
}
