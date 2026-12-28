package storage

import (
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	errors "github.com/teranos/sacred-error"
)

// An attestation written through this node lands in the operational db
// first, then in S3 (ADR-037). Every read is answered from the operational
// db. S3 is the record, not what is read.

// "i want sentence 1 to be true"
// "and i would like sentence 2 to be true as well"

// The landing file is the buffer. A write lands there and nowhere else; what
// it holds past the send mark reaches the record when it is sent out. A
// process that dies keeps every row it accepted, and the next send carries
// them. Only losing the host loses what was not yet sent.

// Mark is where the operational db remembers how far into the record its last
// take-in reached. It is a fact about the take-in and not about the rows: a
// file that started taking writes before it ever read the record holds rows
// newer than everything it lacks.
type Mark interface {
	// Read is the watermark, and false when no take-in has finished.
	Read() (time.Time, bool, error)
	Write(at time.Time) error
}

// TakenIn is what opening a namespace found in its record: from when it
// read, how many attestations the record answered, and how many of those the
// operational db lacked and took in.
type TakenIn struct {
	Since   time.Time
	Whole   bool
	Found   int
	TakenIn int
	// 「[Opus 5.6] Files is how many files the record holds, and News how many of them the operational db」
	// 「[Opus 5.6] was not known to hold whole. A record of files without news was not read.」
	Files int
	News  int
}

// 「[Opus 5.6] FiledRecord is a record kept in files, which knows the ones the operational db holds every row」
// 「[Opus 5.6] of: those it was told of, those the operational db sent it since, and its merges of only those.」
type FiledRecord interface {
	Files() ([]string, error)
	HeldFiles() ([]string, error)
	HoldFiles(files []string) error
}

// TakeIn reads the record once, from the mark on, and takes in what the
// operational db lacks. The mark's own instant is read again, inclusive,
// because a second attestation can share it. No mark, or an operational db
// holding nothing, is a first open and takes in the whole record; the mark is
// written only after every row landed, so a take-in cut short is done again.
func TakeIn(first, record RawAttestationStore, mark Mark) (TakenIn, error) {
	var done TakenIn
	theirs, ok := record.(QueryableStore)
	if !ok {
		return done, errors.New("the record does not answer filter queries, so nothing can be taken in")
	}
	// 「[Opus 5.6] Listed before the record is read: a file written while it is read is news to the next open.」
	filed, inFiles := record.(FiledRecord)
	var files []string
	if inFiles {
		var err error
		if files, done.News, err = news(filed); err != nil {
			return done, err
		}
		done.Files = len(files)
	}

	since, marked, err := mark.Read()
	if err != nil {
		return done, errors.Wrap(err, "the take-in mark could not be read")
	}
	holds, err := holdsAny(first)
	if err != nil {
		return done, errors.Wrap(err, "the operational db did not say whether it holds any attestation")
	}
	filter := ats.AttestationFilter{Limit: ats.EveryRow, TimeStart: types.Unbounded(), TimeEnd: types.Unbounded()}
	// "make sure QNTX can boot under a minute"
	//
	// 「[Opus 5.6] A start of q read the one file its own compaction had just written, 635 MB, for 34 s,」
	// 「[Opus 5.6] and took in none of the 159 attestations it answered.」
	//
	// 「[Opus 5.6] The files held say so without the mark: they are written once a take-in is whole. A record」
	// 「[Opus 5.6] that was empty then leaves no mark, and azns1 woke its database for one on its second open.」
	if inFiles && holds && len(files) > 0 && done.News == 0 {
		done.Since = since
		return done, nil
	}
	if marked && holds {
		done.Since = since
		filter.TimeStart = types.BoundAt(since)
	} else {
		done.Whole = true
	}

	answered, err := theirs.GetAttestations(filter)
	if err != nil {
		return done, errors.Wrap(err, "the record did not answer, so nothing was taken in")
	}
	done.Found = len(answered)

	// The record answers newest first; the db takes them oldest first.
	for i := len(answered) - 1; i >= 0; i-- {
		as := answered[i]
		if first.AttestationExists(as.ID) {
			continue
		}
		if err := first.CreateAttestation(as); err != nil {
			return done, errors.Wrapf(err, "attestation %s from the record did not land in the operational db", as.ID)
		}
		done.TakenIn++
	}

	// The record's newest is how far this take-in reached. A record that
	// answered nothing leaves the mark where it was, or unwritten.
	if len(answered) > 0 {
		if err := mark.Write(answered[0].Timestamp); err != nil {
			return done, errors.Wrap(err, "the take-in mark could not be written")
		}
	}
	if inFiles {
		if err := filed.HoldFiles(files); err != nil {
			return done, errors.Wrapf(err, "the record did not take that its %d files are held", len(files))
		}
	}
	return done, nil
}

// 「[Opus 5.6] news is the record's files, and how many of them the operational db is not known to hold whole.」
func news(record FiledRecord) ([]string, int, error) {
	files, err := record.Files()
	if err != nil {
		return nil, 0, errors.Wrap(err, "the record did not say which files it holds")
	}
	held, err := record.HeldFiles()
	if err != nil {
		return nil, 0, errors.Wrap(err, "the record did not say which of its files are held")
	}
	known := make(map[string]bool, len(held))
	for _, file := range held {
		known[file] = true
	}
	unknown := 0
	for _, file := range files {
		if !known[file] {
			unknown++
		}
	}
	return files, unknown, nil
}

// holdsAny asks a store that can answer without counting, and counts the rest.
func holdsAny(store RawAttestationStore) (bool, error) {
	if h, ok := store.(HoldsAnyStore); ok {
		return h.HoldsAny()
	}
	held, err := store.CountAttestations()
	return held > 0, err
}

// Landed is a landing file read in the order its rows landed.
type Landed interface {
	RawAttestationStore
	QueryAttestationsRaw(sql string, params []any) ([]*types.As, error)
}

// FileWriter is the record taking a batch of attestations as one file.
type FileWriter interface {
	WriteFile(attestations []*types.As) (int, error)
}

// SentMark is the id of the last attestation the landing file sent to the
// record. An id and not an instant: rows land in an order their timestamps do
// not keep, and the landing order is what a send walks.
type SentMark interface {
	// Read is the last id sent, and false when nothing was ever sent.
	Read() (string, bool, error)
	Write(id string) error
}

// 「[Opus 5.5] SendBatch is how many rows one file takes, and how many a landing file」
// 「[Opus 5.5] holds unsent before it sends. Six hours of a namespace taking」
// a gigabyte a month is 1224 rows, so a send is one file until an outage
// leaves more behind.
const SendBatch = 5000

// pastTheMark is every column the landing file holds, in landing order, from
// the row after the one the mark names.
const pastTheMark = `SELECT id, subjects, predicates, contexts, actors, timestamp, source, attributes, created_at, signature, signer_did
FROM attestations
WHERE rowid > (SELECT rowid FROM attestations WHERE id = ?)
ORDER BY rowid
LIMIT ?`

// fromTheStart is pastTheMark for a file that has never sent.
const fromTheStart = `SELECT id, subjects, predicates, contexts, actors, timestamp, source, attributes, created_at, signature, signer_did
FROM attestations
ORDER BY rowid
LIMIT ?`

// lastLanded is the newest row the landing file holds.
const lastLanded = `SELECT id, subjects, predicates, contexts, actors, timestamp, source, attributes, created_at, signature, signer_did
FROM attestations
ORDER BY rowid DESC
LIMIT 1`

// SendOut writes what the landing file holds past the mark to the record, a
// batch to a file, moving the mark after each file. A send cut short leaves
// the mark at the last file that was written, so the next send starts there.
//
// A mark naming an id the landing file does not hold is an error rather than
// a send from the start: that would write the whole namespace to the record a
// second time.
func SendOut(first Landed, record FileWriter, mark SentMark) (int, error) {
	last, marked, err := mark.Read()
	if err != nil {
		return 0, errors.Wrap(err, "the send mark could not be read")
	}
	if marked && !first.AttestationExists(last) {
		return 0, errors.Newf("the send mark names %s, which the landing file does not hold", last)
	}

	sent := 0
	for {
		var batch []*types.As
		if marked {
			batch, err = first.QueryAttestationsRaw(pastTheMark, []any{last, SendBatch})
		} else {
			batch, err = first.QueryAttestationsRaw(fromTheStart, []any{SendBatch})
		}
		if err != nil {
			return sent, errors.Wrap(err, "the landing file did not say what it holds past the send mark")
		}
		if len(batch) == 0 {
			return sent, nil
		}
		wrote, err := record.WriteFile(batch)
		if err != nil {
			return sent, errors.Wrapf(err, "%d attestations from the landing file were not written to the record", len(batch))
		}
		last, marked = batch[len(batch)-1].ID, true
		if err := mark.Write(last); err != nil {
			return sent, errors.Wrapf(err, "%d attestations reached the record and the send mark did not move past them", wrote)
		}
		sent += wrote
	}
}

// MarkAllSent moves the send mark to the newest row the landing file holds,
// for rows the record already has: a take-in's, or a file that never sent
// and whose rows were written to the record another way.
func MarkAllSent(first Landed, mark SentMark) error {
	newest, err := first.QueryAttestationsRaw(lastLanded, nil)
	if err != nil {
		return errors.Wrap(err, "the landing file did not say which row it took last")
	}
	if len(newest) == 0 {
		return nil
	}
	if err := mark.Write(newest[0].ID); err != nil {
		return errors.Wrap(err, "the send mark could not be written")
	}
	return nil
}
