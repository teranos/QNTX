package server

// "the role of the ingest should just be to have the data in a way we can work with it, and have no opinion on it besides making it workable."
// "what we should do is just have the data as is"
// "it tied our logic to the data as it comes in"
// "the other part, which will be the humans plugin, will do the 'human' work, and always works with a clean ingest"
//
// 「[Fable 5.2] ix/linkedin takes in the export LinkedIn gives a person of their own data: the」
// 「[Fable 5.2] zip, as it was downloaded, POSTed to /ix/linkedin. Every record of every CSV in」
// 「[Fable 5.2] it is kept as one attestation, with the text it had in the file and the fields」
// 「[Fable 5.2] that text reads as, under the names its file gives its columns. Nothing here」
// 「[Fable 5.2] knows what a column means, who a row is of, or that two rows are one.」
//
// 「[Fable 5.2] An export is its bytes: the same zip sent again is the same attestations, kept」
// 「[Fable 5.2] once, and another zip is another export, kept whole beside it.」
//
// 「[Fable 5.2] What makes a file workable is all that is done to it: a byte order mark is」
// 「[Fable 5.2] taken off, and the header is found. Connections.csv begins with a note before」
// 「[Fable 5.2] its header, so a file's header is its first record as wide as its last, and」
// 「[Fable 5.2] what stands before it is kept on the file, not as rows.」

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

const (
	ixLinkedinPath = "/ix/linkedin"
	// 「[Fable 5.2] ixLinkedinMost is the most one export may weigh, as it is sent.」
	ixLinkedinMost = 64 << 20
	// 「[Fable 5.2] ixLinkedinFileMost is the most one file of an export may weigh, unzipped.」
	ixLinkedinFileMost = 256 << 20
	linkedinSource     = "ix/linkedin"
	// 「[Opus 5.5] linkedinTogether is how many rows go to the store in one write.」
	linkedinTogether = 250

	// 「[Fable 5.2] as linkedin is linkedin:export of linkedin:export:<export>, written last:」
	// 「[Fable 5.2] an export that has one was taken in to its end.」
	predicateLinkedinExport = "linkedin:export"
	// 「[Fable 5.2] as linkedin:export:<export> is linkedin:file of linkedin:<file>」
	predicateLinkedinFile = "linkedin:file"
	// 「[Fable 5.2] as linkedin:<file> is linkedin:row of linkedin:export:<export>」
	predicateLinkedinRow = "linkedin:row"
)

// 「[Fable 5.2] linkedinRecord is one record of a file: the text it had, and what it reads as.」
type linkedinRecord struct {
	raw    string
	line   int
	fields []string
}

// 「[Fable 5.2] linkedinFile is one file of an export, read.」
type linkedinFile struct {
	name     string
	bytes    int
	sum      string
	modified time.Time
	bom      bool
	// 「[Fable 5.2] unread is why the file's records were not read, or not to its end.」
	unread string
	// 「[Fable 5.2] rest is the text from the last record read to the file's end.」
	rest    string
	before  []linkedinRecord
	header  []string
	headed  bool
	headRaw string
	rows    []linkedinRecord
}

// 「[Fable 5.2] HandleIxLinkedin takes one export in.」
func (s *QNTXServer) HandleIxLinkedin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "ix/linkedin takes a POST of the export's zip")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, ixLinkedinMost))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "the export was not read to its end, and ix/linkedin takes at most "+strconv.Itoa(ixLinkedinMost)+" bytes: "+err.Error())
		return
	}
	export, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		writeError(w, http.StatusBadRequest, "the body is no zip, and ix/linkedin takes the export as LinkedIn gives it: "+err.Error())
		return
	}
	admitted, _ := auth.AdmissionFrom(r.Context())
	for _, predicate := range []string{predicateLinkedinExport, predicateLinkedinFile, predicateLinkedinRow} {
		if !admitted.MayWrite(predicate) {
			writeError(w, http.StatusForbidden, admitted.LevelName()+" may not write "+strconv.Quote(predicate))
			return
		}
	}
	store, err := s.storeFor(r)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	sum := sha256.Sum256(body)
	answer, err := s.keepLinkedin(admitted, store, hex.EncodeToString(sum[:]), len(body), export)
	if err != nil {
		// 「[Fable 5.2] What was kept before the store failed is kept once by its id: the same」
		// 「[Fable 5.2] zip sent again goes on where this stopped.」
		s.logger.Errorw("ix/linkedin kept part of an export and the store failed", "export", hex.EncodeToString(sum[:8]), "error", err)
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	respond(w, s.logger, http.StatusOK, answer)
}

// 「[Fable 5.2] keepLinkedin keeps an export: each file's rows, then the file, and the export last.」
func (s *QNTXServer) keepLinkedin(admitted auth.Admission, store ats.AttestationStore, sum string, size int, export *zip.Reader) (map[string]any, error) {
	name := sum[:16]
	of := "linkedin:export:" + name
	actors := s.otlpActors(admitted)
	now := time.Now()
	keep := func(as *types.As) (bool, error) {
		if store.AttestationExists(as.ID) {
			return false, nil
		}
		as.Actors, as.Timestamp, as.CreatedAt, as.Source = actors, now, now, linkedinSource
		switch err := store.CreateAttestation(as); {
		case err == nil:
			return true, nil
		case ats.AlreadyExists(err):
			return false, nil
		default:
			return false, errors.Wrapf(err, "%s was not kept", as.ID)
		}
	}

	// "if k took the list in memory and wrote it in one transaction, the drain would go far faster"
	// 「[Opus 5.5] A file's rows go to the store linkedinTogether at a time, each lot one write: on」
	// 「[Opus 5.5] L a put for each row held the write lock until the node stopped itself.」
	keepRows := func(lines []*types.As) (int, error) {
		creator, together := store.(storage.ManyCreator)
		if !together {
			made := 0
			for _, as := range lines {
				one, err := keep(as)
				if err != nil {
					return made, err
				}
				if one {
					made++
				}
			}
			return made, nil
		}
		var fresh []*types.As
		for _, as := range lines {
			if store.AttestationExists(as.ID) {
				continue
			}
			as.Actors, as.Timestamp, as.CreatedAt, as.Source = actors, now, now, linkedinSource
			fresh = append(fresh, as)
		}
		made := 0
		for from := 0; from < len(fresh); from += linkedinTogether {
			lot := fresh[from:min(from+linkedinTogether, len(fresh))]
			answers, err := creator.CreateAttestations(lot)
			if err != nil {
				return made, errors.Wrapf(err, "%s to %s were not kept", lot[0].ID, lot[len(lot)-1].ID)
			}
			for i, said := range answers {
				switch {
				case said == nil:
					made++
				case ats.AlreadyExists(said):
				default:
					return made, errors.Wrapf(said, "%s was not kept", lot[i].ID)
				}
			}
		}
		return made, nil
	}

	var files []map[string]any
	rows, kept := 0, 0
	for _, entry := range export.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		file, err := linkedinFileOf(entry)
		if err != nil {
			return nil, err
		}
		// 「[Fable 5.2] A file is named in an id by its name's sum: a name holds spaces and slashes.」
		fileSum := sha256.Sum256([]byte(file.name))
		id := "AS-linkedin-" + name + "-" + hex.EncodeToString(fileSum[:4])
		subject := "linkedin:" + file.name
		lines := make([]*types.As, len(file.rows))
		for at, row := range file.rows {
			lines[at] = &types.As{
				ID:         id + "-" + strconv.Itoa(at+1),
				Subjects:   []string{subject},
				Predicates: []string{predicateLinkedinRow},
				Contexts:   []string{of},
				Attributes: map[string]any{"file": file.name, "row": at + 1, "line": row.line, "header": file.header, "fields": row.fields, "raw": row.raw},
			}
		}
		keptOfFile, err := keepRows(lines)
		if err != nil {
			return nil, err
		}
		said := map[string]any{"file": file.name, "bytes": file.bytes, "sha256": file.sum, "rows": len(file.rows)}
		if !file.modified.IsZero() {
			said["modified"] = file.modified.UTC().Format(time.RFC3339)
		}
		if file.bom {
			said["byte_order_mark"] = true
		}
		if file.headed {
			said["header"], said["header_raw"] = file.header, file.headRaw
		}
		if len(file.before) > 0 {
			before := make([]string, len(file.before))
			for i, record := range file.before {
				before[i] = record.raw
			}
			said["before_header"] = before
		}
		if file.unread != "" {
			said["unread"] = file.unread
		}
		if file.rest != "" {
			said["rest"] = file.rest
		}
		if _, err := keep(&types.As{ID: id, Subjects: []string{of}, Predicates: []string{predicateLinkedinFile}, Contexts: []string{subject}, Attributes: said}); err != nil {
			return nil, err
		}
		one := map[string]any{"file": file.name, "rows": len(file.rows), "kept": keptOfFile}
		if file.unread != "" {
			one["unread"] = file.unread
		}
		files = append(files, one)
		rows += len(file.rows)
		kept += keptOfFile
	}
	if _, err := keep(&types.As{
		ID: "AS-linkedin-" + name, Subjects: []string{"linkedin"}, Predicates: []string{predicateLinkedinExport}, Contexts: []string{of},
		Attributes: map[string]any{"sha256": sum, "bytes": size, "files": len(files), "rows": rows},
	}); err != nil {
		return nil, err
	}
	return map[string]any{"export": name, "sha256": sum, "files": files, "rows": rows, "kept": kept}, nil
}

// 「[Fable 5.2] linkedinFileOf reads one file of the zip. An error is the zip failing; a file」
// 「[Fable 5.2] that is no CSV, or not one to its end, is a file read, and says so (unread).」
func linkedinFileOf(entry *zip.File) (*linkedinFile, error) {
	opened, err := entry.Open()
	if err != nil {
		return nil, errors.Wrapf(err, "%s of the export did not open", entry.Name)
	}
	defer opened.Close()
	raw, err := io.ReadAll(io.LimitReader(opened, ixLinkedinFileMost+1))
	if err != nil {
		return nil, errors.Wrapf(err, "%s of the export was not read", entry.Name)
	}
	if len(raw) > ixLinkedinFileMost {
		return nil, errors.Newf("%s of the export is past %d bytes", entry.Name, ixLinkedinFileMost)
	}
	sum := sha256.Sum256(raw)
	file := &linkedinFile{name: entry.Name, bytes: len(raw), sum: hex.EncodeToString(sum[:]), modified: entry.Modified}
	switch {
	case !strings.EqualFold(path.Ext(entry.Name), ".csv"):
		file.unread = "no .csv: its records are not read, and what it holds is not kept"
		return file, nil
	case !utf8.Valid(raw):
		file.unread = "not UTF-8: its records are not read, and what it holds is not kept"
		return file, nil
	}
	text := raw
	if bytes.HasPrefix(text, []byte{0xEF, 0xBB, 0xBF}) {
		file.bom, text = true, text[3:]
	}

	reader := csv.NewReader(bytes.NewReader(text))
	reader.FieldsPerRecord = -1
	var records []linkedinRecord
	from := int64(0)
	for {
		fields, err := reader.Read()
		if err == io.EOF {
			// 「[Fable 5.2] What stands after the last record, as the empty line Profile Summary.csv」
			// 「[Fable 5.2] ends with, is no record and is kept.」
			file.rest = string(text[from:])
			break
		}
		if err != nil {
			// 「[Fable 5.2] A record that is no CSV ends the reading. What was read is kept as」
			// 「[Fable 5.2] rows, and the text from there on is kept whole: how it is to be read」
			// 「[Fable 5.2] is not decided here.」
			file.unread = "read up to byte " + strconv.FormatInt(from, 10) + ": " + err.Error()
			file.rest = string(text[from:])
			break
		}
		line, _ := reader.FieldPos(0)
		to := reader.InputOffset()
		records = append(records, linkedinRecord{raw: string(text[from:to]), line: line, fields: fields})
		from = to
	}
	if len(records) == 0 {
		return file, nil
	}
	// 「[Fable 5.2] The header is the first record as wide as the last.」
	wide := len(records[len(records)-1].fields)
	head := 0
	for len(records[head].fields) != wide {
		head++
	}
	file.before, file.header, file.headRaw, file.headed, file.rows = records[:head], records[head].fields, records[head].raw, true, records[head+1:]
	return file, nil
}
