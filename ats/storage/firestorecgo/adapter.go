//go:build cgo && rustfirestore

package firestorecgo

import (
	"encoding/json"
	"time"

	"github.com/teranos/QNTX/ats/types"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] ffiAttestation is the JSON shape shared between Go and Rust at the FFI」
// 「[Opus 5.6] boundary: qntx_proto::Attestation, with int64 timestamps in milliseconds.」
// 「[Opus 5.6] Identical shape to ats/storage/duckdbcgo/adapter.go, kept per backend as」
// 「[Opus 5.6] sqlitecgo and duckdbcgo each keep theirs.」
type ffiAttestation struct {
	ID         string         `json:"id,omitempty"`
	Subjects   []string       `json:"subjects,omitempty"`
	Predicates []string       `json:"predicates,omitempty"`
	Contexts   []string       `json:"contexts,omitempty"`
	Actors     []string       `json:"actors,omitempty"`
	Timestamp  int64          `json:"timestamp,omitempty"`
	Source     string         `json:"source,omitempty"`
	Attributes map[string]any `json:"attributes,omitempty"`
	CreatedAt  int64          `json:"created_at,omitempty"`
	Signature  []byte         `json:"signature,omitempty"` // base64 in JSON
	SignerDID  string         `json:"signer_did,omitempty"`
}

func toRustJSON(as *types.As) ([]byte, error) {
	return json.Marshal(ffiAttestation{
		ID:         as.ID,
		Subjects:   as.Subjects,
		Predicates: as.Predicates,
		Contexts:   as.Contexts,
		Actors:     as.Actors,
		Timestamp:  as.Timestamp.UnixMilli(),
		Source:     as.Source,
		Attributes: as.Attributes,
		CreatedAt:  as.CreatedAt.UnixMilli(),
		Signature:  as.Signature,
		SignerDID:  as.SignerDID,
	})
}

func fromRustJSON(jsonBytes []byte) (*types.As, error) {
	var ffi ffiAttestation
	if err := json.Unmarshal(jsonBytes, &ffi); err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal FFI JSON")
	}
	return &types.As{
		ID:         ffi.ID,
		Subjects:   ffi.Subjects,
		Predicates: ffi.Predicates,
		Contexts:   ffi.Contexts,
		Actors:     ffi.Actors,
		Timestamp:  time.UnixMilli(ffi.Timestamp),
		Source:     ffi.Source,
		Attributes: ffi.Attributes,
		CreatedAt:  time.UnixMilli(ffi.CreatedAt),
		Signature:  ffi.Signature,
		SignerDID:  ffi.SignerDID,
	}, nil
}

// 「[Opus 5.6] part is a page as the crate answers it: next is nil on the last, and」
// 「[Opus 5.6] otherwise what the filter names as after to be answered the one that follows.」
type part struct {
	Attestations []json.RawMessage `json:"attestations"`
	Next         json.RawMessage   `json:"next"`
}

// 「[Opus 5.6] fromRustPart reads a page, and where the one after it starts.」
func fromRustPart(body string) ([]*types.As, json.RawMessage, error) {
	var page part
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		return nil, nil, errors.Wrap(err, "failed to parse a page of attestations")
	}
	out := make([]*types.As, 0, len(page.Attestations))
	for _, raw := range page.Attestations {
		as, err := fromRustJSON(raw)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, as)
	}
	if string(page.Next) == "null" {
		page.Next = nil
	}
	return out, page.Next, nil
}
