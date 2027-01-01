//go:build cgo && rustduckdb && !rustfirestore && !quickdev

package commands

import (
	"context"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] openFirestoreRecord stub: this binary was built without -tags rustfirestore,」
// 「[Opus 5.6] so ats-firestore is not linked in and a firestore namespace cannot open here.」
func openFirestoreRecord(_, namespace string, _ func(context.Context) (string, error)) (record, error) {
	return nil, errors.Newf("%s keeps its record in firestore, and this binary was built without -tags rustfirestore", namespace)
}
