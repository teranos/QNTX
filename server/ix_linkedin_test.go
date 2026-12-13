package server

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/reach"
	"go.uber.org/zap"
)

// 「[Fable 5.2] The files of an export as LinkedIn writes them, of people who do not exist.」
const (
	// 「[Fable 5.2] Connections.csv begins with a note, and its header is on line 4.」
	sentConnections = "Notes:\n" +
		"\"When exporting your connection data, you may notice that some of the email addresses are missing.\"\n" +
		"\n" +
		"First Name,Last Name,URL,Email Address,Company,Position,Connected On\n" +
		"Jordan,Ellis,https://www.linkedin.com/in/jordan-ellis-000,,\"Okafor, Whitlock & Co\",Engineer,04 Sep 2025\n" +
		"Riley,Okafor,https://www.linkedin.com/in/riley-okafor-000,,,,03 Sep 2025\n"
	// 「[Fable 5.2] A message holds a quote doubled, a comma, and a line that ends \r\n inside it.」
	sentMessages = "CONVERSATION ID,CONVERSATION TITLE,FROM,SENDER PROFILE URL,TO,RECIPIENT PROFILE URLS,DATE,SUBJECT,CONTENT,FOLDER,ATTACHMENTS\n" +
		"2-first==,,Jordan Ellis,https://www.linkedin.com/in/jordan-ellis-000,Sam Whitlock,https://www.linkedin.com/in/sam-whitlock-000,2025-09-04 05:02:41 UTC,,\"She said \"\"hello\"\", twice\",INBOX,\n" +
		"2-first==,,Sam Whitlock,https://www.linkedin.com/in/sam-whitlock-000,Jordan Ellis,https://www.linkedin.com/in/jordan-ellis-000,2025-09-04 05:03:10 UTC,,\"one line\r\nand another\",INBOX,\n"
	sentSaved = "Saved Date,Job Url,Job Title,Company Name\n" +
		"\"9/1/25, 10:00 AM\",https://www.linkedin.com/jobs/view/1,Engineer,Whitlock\n"
)

func linkedinZip(t *testing.T, files ...string) []byte {
	t.Helper()
	var held bytes.Buffer
	z := zip.NewWriter(&held)
	for at := 0; at < len(files); at += 2 {
		file, err := z.Create(files[at])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(files[at+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return held.Bytes()
}

// 「[Fable 5.2] sendingLinkedin posts an export as the caller.」
func sendingLinkedin(s *QNTXServer, caller auth.Admission, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, ixLinkedinPath, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/zip")
	req = req.WithContext(auth.WithAdmission(req.Context(), caller))
	rec := httptest.NewRecorder()
	s.HandleIxLinkedin(rec, req)
	return rec
}

func linkedinAnswered(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var said map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &said); err != nil {
		t.Fatalf("the answer is no JSON: %v: %s", err, rec.Body.String())
	}
	return said
}

// 「[Fable 5.2] linkedinHeld is what the store holds under a predicate, exactly: the test store」
// 「[Fable 5.2] matches a predicate with LIKE.」
func linkedinHeld(t *testing.T, store ats.AttestationStore, predicate string) []*types.As {
	t.Helper()
	found, err := store.GetAttestations(ats.AttestationFilter{Predicates: []string{predicate}, TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Limit: 10000})
	if err != nil {
		t.Fatalf("GetAttestations: %v", err)
	}
	var held []*types.As
	for _, as := range found {
		if slices.Contains(as.Predicates, predicate) {
			held = append(held, as)
		}
	}
	return held
}

// 「[Fable 5.2] linkedinRowsKept is a file's rows in the order the file has them.」
func linkedinRowsKept(t *testing.T, store ats.AttestationStore, file string) []*types.As {
	t.Helper()
	var rows []*types.As
	for _, as := range linkedinHeld(t, store, predicateLinkedinRow) {
		if slices.Contains(as.Subjects, "linkedin:"+file) {
			rows = append(rows, as)
		}
	}
	slices.SortFunc(rows, func(a, b *types.As) int {
		return int(a.Attributes["row"].(float64)) - int(b.Attributes["row"].(float64))
	})
	return rows
}

func linkedinFileKept(t *testing.T, store ats.AttestationStore, file string) *types.As {
	t.Helper()
	for _, as := range linkedinHeld(t, store, predicateLinkedinFile) {
		if slices.Contains(as.Contexts, "linkedin:"+file) {
			return as
		}
	}
	t.Fatalf("no file is kept as %s", file)
	return nil
}

func linkedinStrings(t *testing.T, v any) []string {
	t.Helper()
	list, isList := v.([]any)
	if !isList {
		t.Fatalf("%v (%T) is no list", v, v)
	}
	said := make([]string, len(list))
	for i, one := range list {
		said[i] = one.(string)
	}
	return said
}

// 「[Fable 5.2] linkedinWrittenAgain is a file put together again from what is kept of it: what stood」
// 「[Fable 5.2] before its header, its header, its rows, and what was not read.」
func linkedinWrittenAgain(t *testing.T, store ats.AttestationStore, file string) string {
	t.Helper()
	of := linkedinFileKept(t, store, file)
	var again strings.Builder
	if before, has := of.Attributes["before_header"]; has {
		again.WriteString(strings.Join(linkedinStrings(t, before), ""))
	}
	if header, has := of.Attributes["header_raw"]; has {
		again.WriteString(header.(string))
	}
	for _, row := range linkedinRowsKept(t, store, file) {
		again.WriteString(row.Attributes["raw"].(string))
	}
	if rest, has := of.Attributes["rest"]; has {
		again.WriteString(rest.(string))
	}
	return again.String()
}

// "what we should do is just have the data as is"
func TestAnExportIsKeptAsItIs(t *testing.T) {
	s, _, markets := standServer(t, "pond")
	export := linkedinZip(t, "Connections.csv", sentConnections, "messages.csv", sentMessages, "Jobs/Saved Jobs.csv", sentSaved)
	said := linkedinAnswered(t, sendingLinkedin(s, pondToken("*"), export))
	if said["rows"].(float64) != 5 || said["kept"].(float64) != 5 {
		t.Fatalf("the answer counts %v rows and %v kept, want 5 and 5: %v", said["rows"], said["kept"], said)
	}
	pond := markets["pond"]

	// 「[Fable 5.2] Every file is its own text again from what is kept, to the byte.」
	for file, sent := range map[string]string{"Connections.csv": sentConnections, "messages.csv": sentMessages, "Jobs/Saved Jobs.csv": sentSaved} {
		if again := linkedinWrittenAgain(t, pond, file); again != sent {
			t.Fatalf("%s put together again is\n%q\nand was sent as\n%q", file, again, sent)
		}
	}

	// 「[Fable 5.2] The note before Connections.csv's header is no row, and the header is the file's own.」
	connections := linkedinRowsKept(t, pond, "Connections.csv")
	if len(connections) != 2 {
		t.Fatalf("Connections.csv has %d rows kept, want 2", len(connections))
	}
	wantHeader := []string{"First Name", "Last Name", "URL", "Email Address", "Company", "Position", "Connected On"}
	if header := linkedinStrings(t, connections[0].Attributes["header"]); !slices.Equal(header, wantHeader) {
		t.Fatalf("a row of Connections.csv has the header %q", header)
	}
	if fields := linkedinStrings(t, connections[0].Attributes["fields"]); !slices.Equal(fields,
		[]string{"Jordan", "Ellis", "https://www.linkedin.com/in/jordan-ellis-000", "", "Okafor, Whitlock & Co", "Engineer", "04 Sep 2025"}) {
		t.Fatalf("the first connection reads as %q", fields)
	}
	if line := connections[0].Attributes["line"].(float64); line != 5 {
		t.Fatalf("the first connection is said to be on line %v, and is on line 5", line)
	}
	if before := linkedinStrings(t, linkedinFileKept(t, pond, "Connections.csv").Attributes["before_header"]); len(before) != 2 || before[0] != "Notes:\n" {
		t.Fatalf("what stands before Connections.csv's header is kept as %q", before)
	}

	// 「[Fable 5.2] A field reads as CSV reads it, and the record's own text is beside it.」
	messages := linkedinRowsKept(t, pond, "messages.csv")
	if len(messages) != 2 {
		t.Fatalf("messages.csv has %d rows kept, want 2", len(messages))
	}
	if content := linkedinStrings(t, messages[0].Attributes["fields"])[8]; content != `She said "hello", twice` {
		t.Fatalf("a doubled quote reads as %q", content)
	}
	if raw := messages[1].Attributes["raw"].(string); !strings.Contains(raw, "one line\r\nand another") {
		t.Fatalf("the record's own text lost its line ending: %q", raw)
	}
	for _, row := range messages {
		if !slices.Equal(row.Predicates, []string{predicateLinkedinRow}) || row.Source != linkedinSource || len(row.Contexts) != 1 || row.Contexts[0] != "linkedin:export:"+said["export"].(string) {
			t.Fatalf("a row is kept as %v %v of %v by %s", row.Subjects, row.Predicates, row.Contexts, row.Source)
		}
	}

	// 「[Fable 5.2] The export is written, once, and counts what it holds.」
	exports := linkedinHeld(t, pond, predicateLinkedinExport)
	if len(exports) != 1 || exports[0].Attributes["rows"].(float64) != 5 || exports[0].Attributes["files"].(float64) != 3 {
		t.Fatalf("the export is kept as %v", exports)
	}
}

// 「[Fable 5.2] An export is its bytes: sent again it is the same attestations, kept once.」
func TestTheSameExportSentAgainIsKeptOnce(t *testing.T) {
	s, _, markets := standServer(t, "pond")
	export := linkedinZip(t, "Connections.csv", sentConnections, "messages.csv", sentMessages)
	linkedinAnswered(t, sendingLinkedin(s, pondToken("*"), export))
	rows := len(linkedinHeld(t, markets["pond"], predicateLinkedinRow))

	said := linkedinAnswered(t, sendingLinkedin(s, pondToken("*"), export))
	if said["rows"].(float64) != 4 || said["kept"].(float64) != 0 {
		t.Fatalf("sent again, the answer counts %v rows and %v kept, want 4 and 0", said["rows"], said["kept"])
	}
	if again := len(linkedinHeld(t, markets["pond"], predicateLinkedinRow)); again != rows || rows != 4 {
		t.Fatalf("pond holds %d rows after the first and %d after the second, want 4 and 4", rows, again)
	}
	if exports := linkedinHeld(t, markets["pond"], predicateLinkedinExport); len(exports) != 1 {
		t.Fatalf("pond holds %d exports of one zip sent twice", len(exports))
	}

	// 「[Fable 5.2] Another zip is another export, kept whole beside the first.」
	other := linkedinZip(t, "Connections.csv", sentConnections)
	if said := linkedinAnswered(t, sendingLinkedin(s, pondToken("*"), other)); said["kept"].(float64) != 2 {
		t.Fatalf("another export's rows are kept %v times, want 2", said["kept"])
	}
	if exports := linkedinHeld(t, markets["pond"], predicateLinkedinExport); len(exports) != 2 {
		t.Fatalf("pond holds %d exports of two zips", len(exports))
	}
}

// "linkedincsv isnt normal csv"
// 「[Fable 5.2] A record that is no CSV ends the reading of its file, and loses nothing: the」
// 「[Fable 5.2] rows before it are kept, and the text from there on is kept whole on the file.」
func TestARecordThatIsNoCSVLosesNothing(t *testing.T) {
	s, _, markets := standServer(t, "pond")
	broken := "From,To,Message\n" +
		"Jordan Ellis,Sam Whitlock,hello\n" +
		"Riley Okafor,Sam Whitlock,she said \"hi\" and left\n" +
		"Sam Whitlock,Jordan Ellis,after\n"
	said := linkedinAnswered(t, sendingLinkedin(s, pondToken("*"), linkedinZip(t, "Invitations.csv", broken, "messages.csv", sentMessages)))
	pond := markets["pond"]

	if rows := linkedinRowsKept(t, pond, "Invitations.csv"); len(rows) != 1 {
		t.Fatalf("%d rows are kept of a file whose second row is no CSV, want the one before it", len(rows))
	}
	of := linkedinFileKept(t, pond, "Invitations.csv")
	if unread, _ := of.Attributes["unread"].(string); !strings.Contains(unread, "read up to byte") {
		t.Fatalf("the file does not say it was not read to its end: %v", of.Attributes)
	}
	if again := linkedinWrittenAgain(t, pond, "Invitations.csv"); again != broken {
		t.Fatalf("the file put together again is\n%q\nand was sent as\n%q", again, broken)
	}
	// 「[Fable 5.2] The answer names the file, and the other file of the export is kept whole.」
	named := false
	for _, file := range said["files"].([]any) {
		one := file.(map[string]any)
		if one["file"] == "Invitations.csv" && one["unread"] != nil {
			named = true
		}
	}
	if !named {
		t.Fatalf("the answer does not say Invitations.csv was not read to its end: %v", said["files"])
	}
	if rows := linkedinRowsKept(t, pond, "messages.csv"); len(rows) != 2 {
		t.Fatalf("%d rows of messages.csv are kept beside a file that is no CSV, want 2", len(rows))
	}
}

// 「[Fable 5.2] A file with a header and no rows, one with a note and a header, an empty one,」
// 「[Fable 5.2] and one that is no CSV: each is a file kept, with no rows.」
func TestFilesWithNoRows(t *testing.T) {
	s, _, markets := standServer(t, "pond")
	noted := "Notes:\n\"A note.\"\n\nFirst Name,Last Name,URL\n"
	// 「[Fable 5.2] Profile Summary.csv, as LinkedIn writes one with nothing in it: its header, and an empty line.」
	ended := "Profile Summary\n\n"
	said := linkedinAnswered(t, sendingLinkedin(s, pondToken("*"), linkedinZip(t,
		"SavedJobAlerts.csv", "Saved Search,Created,Frequency\n", "Connections.csv", noted, "Profile Summary.csv", ended, "Empty.csv", "", "Rich_Media/picture.txt", "no csv")))
	if said["rows"].(float64) != 0 {
		t.Fatalf("the answer counts %v rows of files that have none", said["rows"])
	}
	pond := markets["pond"]
	if header := linkedinStrings(t, linkedinFileKept(t, pond, "SavedJobAlerts.csv").Attributes["header"]); !slices.Equal(header, []string{"Saved Search", "Created", "Frequency"}) {
		t.Fatalf("a file with only a header has the header %q", header)
	}
	if header := linkedinStrings(t, linkedinFileKept(t, pond, "Connections.csv").Attributes["header"]); !slices.Equal(header, []string{"First Name", "Last Name", "URL"}) {
		t.Fatalf("a file with a note and a header has the header %q", header)
	}
	if again := linkedinWrittenAgain(t, pond, "Connections.csv"); again != noted {
		t.Fatalf("the noted file put together again is %q", again)
	}
	if again := linkedinWrittenAgain(t, pond, "Profile Summary.csv"); again != ended {
		t.Fatalf("a file that ends with an empty line put together again is %q", again)
	}
	if _, unread := linkedinFileKept(t, pond, "Profile Summary.csv").Attributes["unread"]; unread {
		t.Fatal("a file read to its end says it was not")
	}
	if _, headed := linkedinFileKept(t, pond, "Empty.csv").Attributes["header"]; headed {
		t.Fatal("an empty file is said to have a header")
	}
	if unread, _ := linkedinFileKept(t, pond, "Rich_Media/picture.txt").Attributes["unread"].(string); !strings.Contains(unread, "no .csv") {
		t.Fatalf("a file that is no CSV does not say so: %v", linkedinFileKept(t, pond, "Rich_Media/picture.txt").Attributes)
	}
	if files := linkedinHeld(t, pond, predicateLinkedinFile); len(files) != 5 {
		t.Fatalf("%d files are kept of an export of 5", len(files))
	}
}

func TestWhatIsNoExportIsRefusedAndKeepsNothing(t *testing.T) {
	s, _, markets := standServer(t, "pond")
	if rec := sendingLinkedin(s, pondToken("*"), []byte(sentConnections)); rec.Code != http.StatusBadRequest {
		t.Fatalf("a CSV sent bare is answered %d, want 400: %s", rec.Code, rec.Body.String())
	}
	// 「[Fable 5.2] A sender whose words do not write the rows writes none of the export.」
	if rec := sendingLinkedin(s, pondToken("claude_code.tool"), linkedinZip(t, "Connections.csv", sentConnections)); rec.Code != http.StatusForbidden {
		t.Fatalf("a sender who may not write a row is answered %d, want 403: %s", rec.Code, rec.Body.String())
	}
	req := httptest.NewRequest(http.MethodGet, ixLinkedinPath, nil)
	rec := httptest.NewRecorder()
	s.HandleIxLinkedin(rec, req.WithContext(auth.WithAdmission(req.Context(), pondToken("*"))))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("a GET is answered %d, want 405", rec.Code)
	}
	if kept := everythingIn(t, markets["pond"]); len(kept) != 0 {
		t.Fatalf("pond holds %d attestations of what was refused", len(kept))
	}
}

func TestIxLinkedinIsReachedAsAWriteOfAttestations(t *testing.T) {
	reached, err := reach.Reached()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reached[ixLinkedinPath], reached["/api/attestations"]) {
		t.Fatalf("%s is reached by %v, and /api/attestations by %v", ixLinkedinPath, reached[ixLinkedinPath], reached["/api/attestations"])
	}
}

// 「[Opus 5.5] A file of more rows than one write takes is kept whole, to the byte, and a row」
// 「[Opus 5.5] kept before, as a send the node stopped under, is not kept twice.」
func TestAFileOfManyRowsIsKeptWholeOverSeveralWrites(t *testing.T) {
	s, _, _ := standServer(t, "pond")
	store := storage.NewAtsStore(storage.NewSQLRawStore(qntxtest.CreateTestDB(t)), zap.NewNop().Sugar(), "pond")
	var sent strings.Builder
	sent.WriteString("From,To,Sent At,Message,Direction,inviterProfileUrl,inviteeProfileUrl\n")
	many := 2*linkedinTogether + 3
	var line2 string
	for i := 1; i <= many; i++ {
		line := fmt.Sprintf("Jordan Ellis,Riley Okafor,\"9/%d/25, 10:00 AM\",,OUTGOING,https://www.linkedin.com/in/jordan-ellis-000,https://www.linkedin.com/in/riley-okafor-%03d\n", i%28+1, i)
		if i == 2 {
			line2 = line
		}
		sent.WriteString(line)
	}
	export := linkedinZip(t, "Invitations.csv", sent.String())
	sum := sha256.Sum256(export)
	name := sha256.Sum256([]byte("Invitations.csv"))
	exportName := hex.EncodeToString(sum[:])[:16]
	before := &types.As{
		ID:         "AS-linkedin-" + exportName + "-" + hex.EncodeToString(name[:4]) + "-2",
		Subjects:   []string{"linkedin:Invitations.csv"},
		Predicates: []string{predicateLinkedinRow},
		Contexts:   []string{"linkedin:export:" + exportName},
		Timestamp:  time.Now(),
		Attributes: map[string]any{"file": "Invitations.csv", "row": 2, "raw": line2},
	}
	if err := store.CreateAttestation(before); err != nil {
		t.Fatalf("the row kept before was not kept: %v", err)
	}

	keep := func() map[string]any {
		t.Helper()
		zipped, err := zip.NewReader(bytes.NewReader(export), int64(len(export)))
		if err != nil {
			t.Fatalf("zip: %v", err)
		}
		said, err := s.keepLinkedin(pondToken("*"), store, hex.EncodeToString(sum[:]), len(export), zipped)
		if err != nil {
			t.Fatalf("keepLinkedin: %v", err)
		}
		return said
	}
	said := keep()
	if said["rows"] != many || said["kept"] != many-1 {
		t.Fatalf("the answer counts %v rows and %v kept, want %d and %d", said["rows"], said["kept"], many, many-1)
	}
	if held := linkedinRowsKept(t, store, "Invitations.csv"); len(held) != many {
		t.Fatalf("pond holds %d rows of Invitations.csv, want %d", len(held), many)
	}
	if again := linkedinWrittenAgain(t, store, "Invitations.csv"); again[strings.Index(again, "\n")+1:] != sent.String()[strings.Index(sent.String(), "\n")+1:] {
		t.Fatal("the rows kept are not the file's rows, to the byte")
	}
	if said := keep(); said["kept"] != 0 {
		t.Fatalf("sent again, %v rows are kept, want 0", said["kept"])
	}
}

// 「[Opus 5.5] Two entries of one export with one name are two files, each kept with its rows.」
func TestTwoEntriesOfOneNameAreKeptAsTwoFiles(t *testing.T) {
	s, _, markets := standServer(t, "pond")
	second := "First Name,Last Name,URL,Email Address,Company,Position,Connected On\n" +
		"Sam,Whitlock,https://www.linkedin.com/in/sam-whitlock-000,,,,02 Sep 2025\n"
	export := linkedinZip(t, "Connections.csv", sentConnections, "Connections.csv", second)
	said := linkedinAnswered(t, sendingLinkedin(s, pondToken("*"), export))
	if said["rows"].(float64) != 3 || said["kept"].(float64) != 3 {
		t.Fatalf("the answer counts %v rows and %v kept, want 3 and 3", said["rows"], said["kept"])
	}
	if files := linkedinHeld(t, markets["pond"], predicateLinkedinFile); len(files) != 2 {
		t.Fatalf("pond holds %d files of an export of two entries", len(files))
	}
	if held := linkedinRowsKept(t, markets["pond"], "Connections.csv"); len(held) != 3 {
		t.Fatalf("pond holds %d rows of the two Connections.csv, want 3", len(held))
	}
	if again := linkedinAnswered(t, sendingLinkedin(s, pondToken("*"), export)); again["kept"].(float64) != 0 {
		t.Fatalf("sent again, %v rows are kept, want 0", again["kept"])
	}
}

// 「[Opus 5.5] A header that stands past linkedinBeforeMost records is not looked for: the file」
// 「[Opus 5.5] is kept whole, and says why its records were not read.」
func TestAHeaderTooFarDownLeavesTheFileWhole(t *testing.T) {
	s, _, markets := standServer(t, "pond")
	far := strings.Repeat("x\n", linkedinBeforeMost+1) + "First Name,Last Name\nJordan,Ellis\n"
	near := strings.Repeat("x\n", linkedinBeforeMost) + "First Name,Last Name\nJordan,Ellis\n"
	export := linkedinZip(t, "Far.csv", far, "Near.csv", near)
	said := linkedinAnswered(t, sendingLinkedin(s, pondToken("*"), export))
	if said["rows"].(float64) != 1 {
		t.Fatalf("the answer counts %v rows, want 1, of Near.csv", said["rows"])
	}
	of := linkedinFileKept(t, markets["pond"], "Far.csv")
	if of.Attributes["unread"] == nil || of.Attributes["rest"] != far || of.Attributes["header"] != nil {
		t.Fatalf("Far.csv is kept as %v", of.Attributes)
	}
	if again := linkedinWrittenAgain(t, markets["pond"], "Near.csv"); again != near {
		t.Fatalf("Near.csv is written again as %q", again)
	}
}
