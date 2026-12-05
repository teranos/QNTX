package server

import (
	"os"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/identity"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/exif"
	"github.com/teranos/QNTX/internal/measure"
	errors "github.com/teranos/sacred-error"
)

// "know everythign that is possible to know about it, and then based on that data, decide what else we want to do,"
// "but its simpe exif in this case, why hide the technology"

// assetEXIF is the line that holds the EXIF an asset carries.
const assetEXIF = "exif"

// "it is always attest, regardless of the asset supplying its own metadata"
//
// attestEXIF writes the EXIF of the asset kept at path, as this node read it
// from the bytes: every tag, or none where the asset carries none. The same
// bytes are read once.
func (s *QNTXServer) attestEXIF(asset, path string) error {
	store := s.held.TheNodesOwnRecords()
	if store == nil {
		return errors.Newf("this node holds no store to attest the EXIF of %s into", asset)
	}
	node := s.nodeDID.DID
	already, err := store.GetAttestations(ats.AttestationFilter{
		Subjects: []string{asset}, Predicates: []string{assetEXIF}, Contexts: []string{node},
		TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Limit: 1,
	})
	if err != nil {
		return errors.Wrapf(err, "the %s lines of %s did not read", assetEXIF, asset)
	}
	if len(already) > 0 {
		return nil
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return errors.Wrapf(err, "the bytes of %s did not read", asset)
	}
	read, err := exif.Of(content)
	if err != nil {
		return errors.Wrapf(err, "the EXIF of %s did not read", asset)
	}
	tags := make(map[string]any, len(read))
	for name, said := range read {
		tags[name] = said
	}
	id, err := identity.GenerateASUIDWithRetry("AS", asset, assetEXIF, node, store.AttestationExists)
	if err != nil {
		return errors.Wrapf(err, "failed to name the %s line of %s", assetEXIF, asset)
	}
	at := time.Now()
	if err := store.CreateAttestation(&types.As{
		ID: id, Subjects: []string{asset}, Predicates: []string{assetEXIF}, Contexts: []string{node},
		Actors: []string{node}, Timestamp: at, CreatedAt: at, Source: pluginSource,
		Attributes: map[string]any{"tags": tags},
	}); err != nil {
		return errors.Wrapf(err, "the %s line of %s was not written", assetEXIF, asset)
	}
	measure.Count(measure.AttestationsWritten, 1)
	return nil
}
