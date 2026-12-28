package server

import (
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/governance"
)

// "in my mind i expect to see the actual picture."
//
// 「[Opus 5.5] What this node holds, newest first, each picture once, with what was read in it:」
// 「[Opus 5.5] read off the node's own held and read lines, for whoever is to show the pictures.」

// heldPicture is one asset this node holds, as GET /api/files/ answers it.
type heldPicture struct {
	Asset    string    `json:"asset"`
	FileID   string    `json:"file_id"`
	Filename string    `json:"filename"`
	FileType string    `json:"file_type"`
	Size     int64     `json:"size"`
	HeldAt   time.Time `json:"held_at"`
	// "observable, obvious, immediate"
	// 「[Fable 5.2] EXIF is every EXIF tag the asset carries, as this node read it: none」
	// 「[Fable 5.2] where it carries none, and null where its EXIF was not read yet.」
	EXIF map[string]any `json:"exif"`
	// 「[Fable 5.2] QuickTime is every QuickTime metadata key a video carries, as this node read it.」
	QuickTime map[string]any   `json:"quicktime,omitempty"`
	Readings  []pictureReading `json:"readings"`
	// LookedAtSince is when the reader began looking at it, while it looks.
	LookedAtSince *time.Time `json:"looked_at_since,omitempty"`
}

// pictureReading is what one reader said of a picture.
type pictureReading struct {
	By     string    `json:"by"` // provider/model, e.g. gaze/Qwen2.5 VL 3B Instruct
	Said   string    `json:"said"`
	ReadAt time.Time `json:"read_at"`
	// LookedFor is how long the reader looked, in seconds; 0 for a reading
	// written before it was kept.
	LookedFor float64 `json:"looked_for_seconds,omitempty"`
}

// filesHeldMost is the most pictures one answer lists.
const filesHeldMost = 200

// handleFilesHeld answers GET /api/files/?limit=N: the pictures this node
// holds, newest first, with their readings.
func (s *QNTXServer) handleFilesHeld(w http.ResponseWriter, r *http.Request) {
	most := 50
	if asked, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && asked > 0 {
		most = min(asked, filesHeldMost)
	}
	pictures, err := s.picturesHeld(most)
	if err != nil {
		writeWrappedError(w, s.logger, err, governance.Say("what-this-node-holds-did-not-read"), http.StatusInternalServerError)
		return
	}
	respond(w, s.logger, http.StatusOK, pictures)
}

// fileIDOf is where this node keeps the asset named, read off its held lines:
// the first time it was held whose file is still here.
func (s *QNTXServer) fileIDOf(asset string) (string, bool, error) {
	if s.nodeDID == nil || s.nodeDID.DID == "" {
		return "", false, nil
	}
	store := s.held.ReadTheNodesOwnRecords()
	if store == nil {
		return "", false, nil
	}
	lines, err := store.GetAttestations(ats.AttestationFilter{
		Subjects: []string{asset}, Predicates: []string{assetHeld}, Contexts: []string{s.nodeDID.DID},
		TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Limit: ats.EveryRow,
	})
	if err != nil {
		return "", false, err
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].Timestamp.Before(lines[j].Timestamp) })
	for _, line := range lines {
		fileID, _ := line.Attributes["file_id"].(string)
		if fileID == "" {
			continue
		}
		if _, here, err := s.storedFile(fileID); err == nil && here {
			return fileID, true, nil
		}
	}
	return "", false, nil
}

// picturesHeld is up to most of what this node holds, newest first by when it
// was first held, with every reading of each.
func (s *QNTXServer) picturesHeld(most int) ([]heldPicture, error) {
	if s.nodeDID == nil || s.nodeDID.DID == "" {
		return []heldPicture{}, nil
	}
	store := s.held.ReadTheNodesOwnRecords()
	if store == nil {
		return []heldPicture{}, nil
	}
	everything := ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Limit: ats.EveryRow}
	heldHere := everything
	heldHere.Predicates, heldHere.Contexts = []string{assetHeld}, []string{s.nodeDID.DID}
	held, err := store.GetAttestations(heldHere)
	if err != nil {
		return nil, err
	}
	wasRead := everything
	wasRead.Predicates = []string{assetRead}
	readings, err := store.GetAttestations(wasRead)
	if err != nil {
		return nil, err
	}
	readOf := map[string][]pictureReading{}
	for _, line := range readings {
		if len(line.Subjects) != 1 || len(line.Contexts) != 1 {
			continue
		}
		said, _ := line.Attributes["said"].(string)
		lookedFor, _ := line.Attributes["looked_for_seconds"].(float64)
		readOf[line.Subjects[0]] = append(readOf[line.Subjects[0]], pictureReading{By: line.Contexts[0], Said: said, ReadAt: line.Timestamp, LookedFor: lookedFor})
	}
	carries := everything
	carries.Predicates, carries.Contexts = []string{assetEXIF}, []string{s.nodeDID.DID}
	exifLines, err := store.GetAttestations(carries)
	if err != nil {
		return nil, err
	}
	exifOf := map[string]map[string]any{}
	for _, line := range exifLines {
		if len(line.Subjects) != 1 {
			continue
		}
		tags, _ := line.Attributes["tags"].(map[string]any)
		if tags == nil {
			tags = map[string]any{}
		}
		exifOf[line.Subjects[0]] = tags
	}
	says := everything
	says.Predicates, says.Contexts = []string{assetQuickTime}, []string{s.nodeDID.DID}
	quickTimeLines, err := store.GetAttestations(says)
	if err != nil {
		return nil, err
	}
	quickTimeOf := map[string]map[string]any{}
	for _, line := range quickTimeLines {
		if len(line.Subjects) != 1 {
			continue
		}
		keys, _ := line.Attributes["keys"].(map[string]any)
		quickTimeOf[line.Subjects[0]] = keys
	}
	first := map[string]heldPicture{}
	for _, line := range held {
		if len(line.Subjects) != 1 {
			continue
		}
		asset := line.Subjects[0]
		if earlier, seen := first[asset]; seen && !line.Timestamp.Before(earlier.HeldAt) {
			continue
		}
		picture := heldPicture{Asset: asset, HeldAt: line.Timestamp, Readings: readOf[asset], EXIF: exifOf[asset], QuickTime: quickTimeOf[asset]}
		picture.FileID, _ = line.Attributes["file_id"].(string)
		picture.Filename, _ = line.Attributes["filename"].(string)
		picture.FileType, _ = line.Attributes["file_type"].(string)
		switch size := line.Attributes["size"].(type) {
		case float64:
			picture.Size = int64(size)
		case int64:
			picture.Size = size
		case int:
			picture.Size = int64(size)
		}
		if picture.Readings == nil {
			picture.Readings = []pictureReading{}
		}
		if looked, since, now := s.looking.now(); now && looked == asset {
			picture.LookedAtSince = &since
		}
		first[asset] = picture
	}
	pictures := make([]heldPicture, 0, len(first))
	for _, picture := range first {
		pictures = append(pictures, picture)
	}
	sort.SliceStable(pictures, func(i, j int) bool { return pictures[i].HeldAt.After(pictures[j].HeldAt) })
	if len(pictures) > most {
		pictures = pictures[:most]
	}
	return pictures, nil
}
