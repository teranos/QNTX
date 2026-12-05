package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/teranos/QNTX/internal/exif/exiftest"
	"github.com/teranos/QNTX/pulse/schedule"
)

// "newest first because,"
// "there's going to be more than 20, think more like 10K+ eventually"
// 「[Opus 5.5] What waits to be read is the newest pictures first, each once, and no picture already read.」
func TestThePicturesReadAreTheNewestNotYetRead(t *testing.T) {
	srv := createFileTestServer(t)
	older, err := srv.KeepFileForPlugin("ipluk", "older.jpeg", screenshot, "")
	if err != nil {
		t.Fatalf("the node did not keep it: %v", err)
	}
	// The held line is named to the second: the newer one is held a second later.
	time.Sleep(1100 * time.Millisecond)
	newer, err := srv.KeepFileForPlugin("ipluk", "newer.jpeg", append(append([]byte{}, screenshot...), " and more"...), "")
	if err != nil {
		t.Fatalf("the node did not keep it: %v", err)
	}
	// The same bytes again, and something that is no picture, are not read.
	if _, err := srv.KeepFileForPlugin("ipluk", "older-again.jpeg", screenshot, ""); err != nil {
		t.Fatalf("the node did not keep it: %v", err)
	}
	if _, err := srv.KeepFileForPlugin("ipluk", "report.pdf", pdfHeader(), ""); err != nil {
		t.Fatalf("the node did not keep it: %v", err)
	}

	waiting, err := srv.stillToRead(readPerRound)
	if err != nil {
		t.Fatalf("what waits to be read did not read: %v", err)
	}
	if len(waiting) != 2 || waiting[0].asset != newer.Asset || waiting[1].asset != older.Asset {
		t.Fatalf("waiting = %+v, want %s then %s", waiting, newer.Asset, older.Asset)
	}

	// A round holds no more than it reads.
	if one, _ := srv.stillToRead(1); len(one) != 1 || one[0].asset != newer.Asset {
		t.Errorf("one round of one = %+v, want only %s", one, newer.Asset)
	}

	// Once read, a picture waits no more.
	if err := srv.attestRead(waiting[0], "gaze", "Qwen2.5 VL 3B Instruct", "A screenshot of a chat."); err != nil {
		t.Fatalf("the reading was not written: %v", err)
	}
	if left, _ := srv.stillToRead(readPerRound); len(left) != 1 || left[0].asset != older.Asset {
		t.Errorf("after reading %s, waiting = %+v", newer.Asset, left)
	}
}

// "WE KNOW WHEN SOMTHING IS SCREENSHOR, AND WE KNOW WHEN IT IS NOT"
// "THEY ARE TWO DIFFERENT THINGS"
func TestAScreenshotAndAPhotographAreAskedDifferentThings(t *testing.T) {
	srv := createFileTestServer(t)
	logo, err := os.ReadFile("../web/qntx.jpg")
	if err != nil {
		t.Fatal(err)
	}
	photograph, err := srv.KeepFileForPlugin("ipluk", "qntx.jpg", logo, "")
	if err != nil {
		t.Fatalf("the node did not keep it: %v", err)
	}
	shot, err := srv.KeepFileForPlugin("ipluk", "qntx-says-screenshot.jpg", exiftest.Describing(logo, "Screenshot"), "")
	if err != nil {
		t.Fatalf("the node did not keep it: %v", err)
	}
	waiting, err := srv.stillToRead(readPerRound)
	if err != nil || len(waiting) != 2 {
		t.Fatalf("%d pictures wait to be read (%v), want 2", len(waiting), err)
	}
	for _, picture := range waiting {
		want := map[string]string{photograph.Asset: photographAsks, shot.Asset: screenshotAsks}[picture.asset]
		if picture.asks != want {
			t.Errorf("%s is asked %q, want %q", picture.asset, picture.asks, want)
		}
	}
}

// "i see, we would want the real original for this"
// 「[Opus 5.5] A phone's HEIC and a camera's DNG are kept as the originals they are, by their」
// 「[Opus 5.5] bytes; one named so that is not is refused. Both wait to be read, as a JPEG made of them.」
func TestTheNodeKeepsTheOriginalAPhotoIs(t *testing.T) {
	srv := createFileTestServer(t)
	heic := append([]byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic"), " then the picture"...)
	dng := []byte("II*\x00\x08\x00\x00\x00 then the picture")
	for filename, content := range map[string][]byte{"IMG_0001.HEIC": heic, "DSC_0001.dng": dng} {
		kept, err := srv.KeepFileForPlugin("ipluk", filename, content, "")
		if err != nil {
			t.Errorf("%s was not kept: %v", filename, err)
			continue
		}
		if kept.Asset != nameOf(content) {
			t.Errorf("%s kept as %q", filename, kept.Asset)
		}
	}
	if _, err := srv.KeepFileForPlugin("ipluk", "IMG_0002.heic", []byte("not a picture at all"), ""); err == nil {
		t.Error("a .heic that is no HEIC was kept")
	}
	if waiting, _ := srv.stillToRead(readPerRound); len(waiting) != 2 {
		t.Errorf("%d originals wait to be read, want the HEIC and the DNG", len(waiting))
	}
}

// "in my mind i expect to see the actual picture."
// 「[Opus 5.5] What the node holds is listed newest first, each picture once, with what was read in it.」
func TestWhatTheNodeHoldsIsListedWithItsReadings(t *testing.T) {
	srv := createFileTestServer(t)
	older, err := srv.KeepFileForPlugin("ipluk", "older.jpeg", screenshot, "")
	if err != nil {
		t.Fatalf("the node did not keep it: %v", err)
	}
	time.Sleep(1100 * time.Millisecond)
	newer, err := srv.KeepFileForPlugin("ipluk", "newer.jpeg", append(append([]byte{}, screenshot...), " and more"...), "")
	if err != nil {
		t.Fatalf("the node did not keep it: %v", err)
	}
	if err := srv.attestRead(toRead{asset: older.Asset, fileID: older.ID}, "gaze", "Qwen2.5 VL 3B Instruct", "A screenshot of a chat."); err != nil {
		t.Fatalf("the reading was not written: %v", err)
	}

	r := httptest.NewRequest(http.MethodGet, "/api/files/", nil)
	w := httptest.NewRecorder()
	srv.HandleFiles(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/files/ answered %d: %s", w.Code, w.Body.String())
	}
	var pictures []heldPicture
	if err := json.Unmarshal(w.Body.Bytes(), &pictures); err != nil {
		t.Fatalf("the answer did not read: %v", err)
	}
	if len(pictures) != 2 || pictures[0].Asset != newer.Asset || pictures[1].Asset != older.Asset {
		t.Fatalf("pictures = %+v, want %s then %s", pictures, newer.Asset, older.Asset)
	}
	if len(pictures[0].Readings) != 0 {
		t.Errorf("the newer one has readings: %+v", pictures[0].Readings)
	}
	if got := pictures[1].Readings; len(got) != 1 || got[0].Said != "A screenshot of a chat." || got[0].By != "gaze/Qwen2.5 VL 3B Instruct" {
		t.Errorf("the older one's readings = %+v", got)
	}

	// "the image needs to stay on screen for the duration that gaze is looking and then fade back"
	// While the reader looks at a picture, the listing says since when.
	since := time.Now()
	srv.looking.begin(newer.Asset, since)
	w = httptest.NewRecorder()
	srv.HandleFiles(w, httptest.NewRequest(http.MethodGet, "/api/files/", nil))
	pictures = nil
	if err := json.Unmarshal(w.Body.Bytes(), &pictures); err != nil {
		t.Fatalf("the answer did not read: %v", err)
	}
	if pictures[0].LookedAtSince == nil || !pictures[0].LookedAtSince.Equal(since) || pictures[1].LookedAtSince != nil {
		t.Errorf("looked at: %v and %v, want %v and nothing", pictures[0].LookedAtSince, pictures[1].LookedAtSince, since)
	}
	srv.looking.end()

	// /api/files, which a peer may bring a file to, lists nothing.
	w = httptest.NewRecorder()
	srv.HandleFiles(w, httptest.NewRequest(http.MethodGet, "/api/files", nil))
	if w.Code != http.StatusBadRequest {
		t.Errorf("GET /api/files answered %d, want 400", w.Code)
	}
}

// "and the 02:00 run idea can be removed if gaze is load based"
// 「[Opus 5.5] The reading runs every readEvery: a node with no job gets one a minute out, one that」
// 「[Opus 5.5] read once a night has that job moved, and one already every readEvery is left as it is.」
func TestTheReadingRunsWheneverAPictureWaits(t *testing.T) {
	now := time.Date(2026, 11, 22, 21, 10, 0, 0, time.Local)
	made, move := readingSchedule(nil, now)
	if made == nil || move != "" || time.Duration(made.IntervalSeconds)*time.Second != readEvery || made.NextRunAt != now.Add(time.Minute).Format(time.RFC3339) {
		t.Fatalf("with no job: made %+v, move %q", made, move)
	}
	nightly := &schedule.Job{Id: "SPJ_read_1795339335", HandlerName: readingHandlerName, State: schedule.StateActive, IntervalSeconds: int32((24 * time.Hour).Seconds())}
	other := &schedule.Job{Id: "SPJ_other", HandlerName: "weekly.report", State: schedule.StateActive, IntervalSeconds: 604800}
	if made, move := readingSchedule([]*schedule.Job{other, nightly}, now); made != nil || move != nightly.Id {
		t.Errorf("with the nightly job: made %+v, move %q, want %s moved", made, move, nightly.Id)
	}
	every := &schedule.Job{Id: "SPJ_read_2", HandlerName: readingHandlerName, State: schedule.StateActive, IntervalSeconds: int32(readEvery.Seconds())}
	if made, move := readingSchedule([]*schedule.Job{every}, now); made != nil || move != "" {
		t.Errorf("with a job every %v: made %+v, move %q", readEvery, made, move)
	}
}
