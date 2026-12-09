package server

import (
	"os"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/identity"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/internal/quicktime"
	errors "github.com/teranos/sacred-error"
)

// "listen, if there's screenshot and photograph, there is also video, and other things,"
// "why cant i be done with it, and have them all"

// 「[Fable 5.2] assetQuickTime is the line that holds the QuickTime metadata keys a video carries.」
const assetQuickTime = "quicktime"

// 「[Fable 5.2] videoBrands are the major brands an ftyp box names for a video, by the extension it is」
// 「[Fable 5.2] kept under. net/http's sniffing knows an MP4 by a brand starting with mp4, and no QuickTime.」
var videoBrands = map[string]map[string]bool{
	".mov": {"qt  ": true},
	".mp4": {"isom": true, "iso2": true, "avc1": true, "mp41": true, "mp42": true},
}

// 「[Fable 5.2] startsAsVideo is whether head starts as the video ext names: by its ftyp box and major brand.」
func startsAsVideo(ext string, head []byte) bool {
	return len(head) >= 12 && string(head[4:8]) == "ftyp" && videoBrands[ext][string(head[8:12])]
}

// 「[Fable 5.2] isVideo is whether a file kept as fileType is a video.」
func isVideo(fileType string) bool { return strings.HasPrefix(fileType, "video/") }

// "it is always attest, regardless of the asset supplying its own metadata"
//
// 「[Fable 5.2] attestQuickTime writes the QuickTime metadata keys of the video kept at path, as this」
// 「[Fable 5.2] node read them from the file: every key, or none where it carries none. Keys that do」
// 「[Fable 5.2] not read are said on the line, beside those that did. The same bytes are read once.」
func (s *QNTXServer) attestQuickTime(asset, path string) error {
	store := s.held.TheNodesOwnRecords()
	if store == nil {
		return errors.Newf("this node holds no store to attest the QuickTime keys of %s into", asset)
	}
	node := s.nodeDID.DID
	already, err := store.GetAttestations(ats.AttestationFilter{
		Subjects: []string{asset}, Predicates: []string{assetQuickTime}, Contexts: []string{node},
		TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Limit: 1,
	})
	if err != nil {
		return errors.Wrapf(err, "the %s lines of %s did not read", assetQuickTime, asset)
	}
	if len(already) > 0 {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return errors.Wrapf(err, "the file of %s did not open", asset)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return errors.Wrapf(err, "the size of %s did not read", asset)
	}
	read, unread := quicktime.Of(file, info.Size())
	keys := make(map[string]any, len(read))
	for name, said := range read {
		keys[name] = said
	}
	attributes := map[string]any{"keys": keys}
	if unread != nil {
		attributes["unread"] = unread.Error()
	}
	id, err := identity.GenerateASUIDWithRetry("AS", asset, assetQuickTime, node, store.AttestationExists)
	if err != nil {
		return errors.Wrapf(err, "failed to name the %s line of %s", assetQuickTime, asset)
	}
	at := time.Now()
	if err := store.CreateAttestation(&types.As{
		ID: id, Subjects: []string{asset}, Predicates: []string{assetQuickTime}, Contexts: []string{node},
		Actors: []string{node}, Timestamp: at, CreatedAt: at, Source: pluginSource,
		Attributes: attributes,
	}); err != nil {
		return errors.Wrapf(err, "the %s line of %s was not written", assetQuickTime, asset)
	}
	measure.Count(measure.AttestationsWritten, 1)
	return nil
}
