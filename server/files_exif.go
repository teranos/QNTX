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

// 「[Fable 5.2] assetEXIF is the line that holds the EXIF an asset carries.」
const assetEXIF = "exif"

// "it is always attest, regardless of the asset supplying its own metadata"
//
// 「[Fable 5.2] attestEXIF writes the EXIF of the asset kept at path, as this node read it」
// 「[Fable 5.2] from the bytes: every tag, or none where the asset carries none. The same」
// 「[Fable 5.2] bytes are read once.」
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
	// EXIF that does not read is said on the line, with the tags that did.
	read, unread := exif.Of(content)
	tags := make(map[string]any, len(read))
	for name, said := range read {
		tags[name] = said
	}
	attributes := map[string]any{"tags": tags}
	if unread != nil {
		attributes["unread"] = unread.Error()
	}
	id, err := identity.GenerateASUIDWithRetry("AS", asset, assetEXIF, node, store.AttestationExists)
	if err != nil {
		return errors.Wrapf(err, "failed to name the %s line of %s", assetEXIF, asset)
	}
	at := time.Now()
	if err := store.CreateAttestation(&types.As{
		ID: id, Subjects: []string{asset}, Predicates: []string{assetEXIF}, Contexts: []string{node},
		Actors: []string{node}, Timestamp: at, CreatedAt: at, Source: pluginSource,
		Attributes: attributes,
	}); err != nil {
		return errors.Wrapf(err, "the %s line of %s was not written", assetEXIF, asset)
	}
	measure.Count(measure.AttestationsWritten, 1)
	return nil
}

// exifDescription is the EXIF tag an iPhone says "Screenshot" in, of a
// screenshot it made.
const exifDescription = "IFD/ImageDescription"

// "WE KNOW WHEN SOMETHING IS A SCREENSHOT, WE DONT NEED IT AS AN OPTION IN THE FC"
//
// saysScreenshot is whether the EXIF tags of an asset say it is a screenshot.
func saysScreenshot(tags map[string]any) bool {
	said, _ := tags[exifDescription].(string)
	return said == "Screenshot"
}

// 「[Fable 5.2] exifPause is the pause between one asset and the next, when the EXIF of」
// 「[Fable 5.2] what was kept before is read.」
const exifPause = time.Second

// "QNTX to own its media assets"
// "and slowly" "it needs to kind of get out of the way of other things happening"
//
// 「[Fable 5.2] exifWhatIsHeld attests the EXIF of every asset this node holds that has no」
// 「[Fable 5.2] exif line yet: what was kept before the node read EXIF, and what it kept」
// 「[Fable 5.2] while a line was not written. One at a time, a pause between, until the」
// 「[Fable 5.2] node stops. Called when the node has started.」
func (s *QNTXServer) exifWhatIsHeld() {
	s.wg.Go("files.exif", func() {
		stops := s.stopping()
		waiting, err := s.stillWithoutEXIF()
		if err != nil {
			s.logger.Errorw("What this node holds without an exif line was not read", "error", err)
			return
		}
		if len(waiting) == 0 {
			return
		}
		s.logger.Infow("Reading the EXIF of what this node already holds", "assets", len(waiting))
		attested := 0
		for _, asset := range waiting {
			select {
			case <-stops.Done():
				return
			case <-time.After(exifPause):
			}
			// 「[Fable 5.2] The file it is still kept as here: one it let go of has none.」
			fileID, here, err := s.fileIDOf(asset)
			if err != nil || !here {
				s.logger.Warnw("An asset this node says it holds has no file here; its EXIF is not read", "asset", asset, "error", err)
				continue
			}
			path, here, err := s.storedFile(fileID)
			if err != nil || !here {
				s.logger.Warnw("An asset this node says it holds has no file here; its EXIF is not read", "asset", asset, "file_id", fileID, "error", err)
				continue
			}
			if err := s.attestEXIF(asset, path); err != nil {
				s.logger.Errorw("The EXIF of an asset this node holds was not attested", "asset", asset, "file_id", fileID, "error", err)
				continue
			}
			attested++
		}
		s.logger.Infow("Read the EXIF of what this node already holds", "attested", attested, "of", len(waiting))
	})
}

// 「[Fable 5.2] stillWithoutEXIF is every asset this node holds that no exif line of its」
// 「[Fable 5.2] own is about, each once, by its name.」
func (s *QNTXServer) stillWithoutEXIF() ([]string, error) {
	if s.nodeDID == nil || s.nodeDID.DID == "" {
		return nil, nil
	}
	store := s.held.ReadTheNodesOwnRecords()
	if store == nil {
		return nil, nil
	}
	ofThisNode := ats.AttestationFilter{
		Contexts:  []string{s.nodeDID.DID},
		TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Limit: ats.EveryRow,
	}
	heldHere := ofThisNode
	heldHere.Predicates = []string{assetHeld}
	held, err := store.GetAttestations(heldHere)
	if err != nil {
		return nil, errors.Wrap(err, "the held lines of this node did not read")
	}
	carries := ofThisNode
	carries.Predicates = []string{assetEXIF}
	read, err := store.GetAttestations(carries)
	if err != nil {
		return nil, errors.Wrap(err, "the exif lines of this node did not read")
	}
	done := map[string]bool{}
	for _, line := range read {
		for _, asset := range line.Subjects {
			done[asset] = true
		}
	}
	var waiting []string
	for _, line := range held {
		if len(line.Subjects) != 1 || done[line.Subjects[0]] {
			continue
		}
		done[line.Subjects[0]] = true
		waiting = append(waiting, line.Subjects[0])
	}
	return waiting, nil
}
