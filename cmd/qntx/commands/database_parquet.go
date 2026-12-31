//go:build cgo && rustduckdb && !quickdev

package commands

import (
	"context"
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/so/actions/prompt"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/storage/duckdbcgo"
	"github.com/teranos/QNTX/ats/storage/sqlitecgo"
	"github.com/teranos/QNTX/ats/types"
	elementstorage "github.com/teranos/QNTX/element/storage"
	"github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/db/rustdriver"
	"github.com/teranos/QNTX/internal/entra"
	"github.com/teranos/QNTX/internal/logger"
	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/internal/sacred"
	"github.com/teranos/QNTX/internal/sqlclose"
	"github.com/teranos/QNTX/pulse/schedule"
	"github.com/teranos/QNTX/server"
	"github.com/teranos/QNTX/server/namespaces"
	errors "github.com/teranos/sacred-error"
)

// operationalDBPath is where the parquet backend keeps the tables that are
// not attestations. The parquet location is a bucket or a directory of
// immutable files; neither is somewhere SQLite can hold a mutable row.
const operationalDBPath = "qntx-operational.db"

// unsentInterval is how often the count of what a landing file has not yet
// sent goes to Sentry, so the climb between sends is seen and not only its top.
const unsentInterval = time.Minute

// unwindOperational closes what was already open when a later step failed.
//
// The failure being returned is why we are here, and a close that also failed
// has no other trace: the handle is gone, the process keeps running, and the
// file stays locked with nobody able to say by what.
func unwindOperational(database *sql.DB, rustStore *sqlitecgo.RustStore) {
	if database != nil {
		sqlclose.Log(database.Close(), logger.Logger, "the operational driver")
	}
	sqlclose.Log(rustStore.Close(), logger.Logger, "the operational store")
}

// openParquetDatabase builds the parquet-backed setup (ADR-024):
//   - Attestations go to a DuckDB store that flushes buffered rows to Parquet
//     files under `<location>/attestations/`.
//   - Operational Go-side tables (watchers, jobs, canvas, etc.) still speak to
//     a *sql.DB, backed here by SQLite on disk — this is the "slowly port
//     over" interim state, not the final shape. Follow-up work moves each
//     operational subsystem onto parquet-backed stores and removes it.
//
// The scratch used to be :memory:, which made every one of those tables
// truthful only until the process ended. A watcher is a standing instruction
// to react to something; one that a restart silently forgets is not a weaker
// watcher, it is a promise the system cannot keep. Plugins were hiding it —
// they re-declare their watchers and schedules at Initialize, so the loss was
// invisible for exactly the rows nobody outside a plugin had written.
func openParquetDatabase(cfg *config.Config, dbPath string) (*sql.DB, ats.AttestationStore, string, any, error) {
	location := cfg.Storage.Parquet.Location
	if location == "" {
		return nil, nil, "", nil, errors.New("storage.parquet.location is required when storage.backend = \"parquet\"")
	}

	if dbPath == "" {
		dbPath = operationalDBPath
	}

	// Operational tables on disk. Runs migrations; attestations never land here.
	// "make sure QNTX can boot under a minute": each step says what it took.
	step := bootStep()
	rustStore, err := sqlitecgo.NewFileStore(dbPath)
	step("operational store opened")
	if err != nil {
		return nil, nil, "", nil, errors.Wrapf(err,
			"failed to open the operational store at %s for the parquet backend", dbPath)
	}
	registerDriver(rustStore)
	database, err := sql.Open("rustsqlite", dbPath)
	if err != nil {
		unwindOperational(nil, rustStore)
		return nil, nil, "", nil, errors.Wrap(err, "failed to open the rustsqlite operational driver")
	}
	database.SetMaxOpenConns(4)

	identity, err := duckdbcgo.NewIdentityStore(location)
	step("identity store opened")
	if err != nil {
		unwindOperational(database, rustStore)
		return nil, nil, "", nil, errors.Wrapf(err, "failed to open the node identity store at %s", location)
	}
	err = nameTheNode(cfg, identity)
	step("node named")
	identity.Close()
	if err != nil {
		unwindOperational(database, rustStore)
		return nil, nil, "", nil, err
	}

	// The parquet-backed attestation store is the record. A write lands in
	// the namespace's own operational file, and is sent from there (ADR-037).
	duckStore, err := duckdbcgo.NewDuckdbStore(location, duckdbcgo.NamespaceDefault())
	step("default record opened")
	if err != nil {
		unwindOperational(database, rustStore)
		return nil, nil, "", nil, errors.Wrapf(err, "failed to open parquet store at %s", location)
	}
	defaultLanding, err := openLanding(dbPath, duckdbcgo.NamespaceDefault(), parquetRecord{duckStore})
	step("default landing opened")
	if err != nil {
		unwindOperational(database, rustStore)
		return nil, nil, "", nil, err
	}
	atsStore := storage.NewAtsStore(defaultLanding, logger.Logger, duckdbcgo.NamespaceDefault())

	// A node's own records — who was admitted, refused, released. system is a
	// node itself, so these belong to its store rather than a project's.
	systemDuck, err := duckdbcgo.NewDuckdbStore(location, duckdbcgo.NamespaceSystem)
	step("system record opened")
	if err != nil {
		unwindOperational(database, rustStore)
		return nil, nil, "", nil, errors.Wrapf(err, "failed to open the system store at %s", location)
	}
	systemLanding, err := openLanding(dbPath, duckdbcgo.NamespaceSystem, parquetRecord{systemDuck})
	step("system landing opened")
	if err != nil {
		unwindOperational(database, rustStore)
		return nil, nil, "", nil, err
	}
	systemStore := storage.NewAtsStore(systemLanding, logger.Logger, duckdbcgo.NamespaceSystem)

	// Watchers live here too: a declaration is an object, a fire is a row in a
	// stream, and neither belongs in the operational SQLite above.
	watcherStore, err := duckdbcgo.NewWatcherStore(location, duckdbcgo.NamespaceDefault())
	step("watchers opened")
	if err != nil {
		unwindOperational(database, rustStore)
		return nil, nil, "", nil, errors.Wrapf(err, "failed to open watchers at %s", location)
	}

	// default and system send for the life of the process, and once more as
	// it ends (CloseAll).
	boot := make([]sending, 0, 2)
	for _, ns := range []struct {
		name    string
		landing *landed
		record  *duckdbcgo.DuckdbStore
	}{
		{duckdbcgo.NamespaceDefault(), defaultLanding, duckStore},
		{duckdbcgo.NamespaceSystem, systemLanding, systemDuck},
	} {
		ctx, stop := context.WithCancel(context.Background())
		sent := make(chan struct{})
		boot = append(boot, sending{stop: stop, sent: sent})
		sacred.Go("parquet.send."+ns.name, func() { sendEvery(ctx, ns.landing, parquetRecord{ns.record}, ns.name, sent) })
	}
	// Watcher fires have no landing file; their buffer is still in memory.
	sacred.Go("parquet.periodicFlush", func() {
		flushWatcherFires(watcherStore, 5*time.Second)
	})

	// The extra handle carries capabilities server.go asserts for. It embeds
	// rustStore so the WAL checkpoint assertion still finds
	// what they were finding, and adds the watchers on top.
	// Spans every namespace at the location.
	namespaces, err := duckdbcgo.NewNamespaceStore(location)
	step("namespaces opened")
	if err != nil {
		unwindOperational(database, rustStore)
		return nil, nil, "", nil, errors.Wrapf(err, "failed to open namespaces at %s", location)
	}

	extra := &parquetHandles{
		RustStore:   rustStore,
		watchers:    duckdbcgo.NewWatchers(watcherStore),
		system:      systemStore,
		namespaces:  namespaces,
		location:    location,
		postgresCA:  cfg.Storage.Postgres.CA,
		azure:       cfg.Usage.Azure,
		dbPath:      dbPath,
		operational: database,
		defaultDB:   defaultLanding.db,
		landings: map[string]*landed{
			duckdbcgo.NamespaceDefault(): defaultLanding,
			duckdbcgo.NamespaceSystem:    systemLanding,
		},
		records: map[string]*duckdbcgo.DuckdbStore{
			duckdbcgo.NamespaceDefault(): duckStore,
			duckdbcgo.NamespaceSystem:    systemDuck,
		},
		boot: boot,
	}
	// dbPath, not location: the caller hands this to NewQNTXServer as s.dbPath,
	// and everything reading it stats a file beside it. An s3:// URI there makes
	// every one of those stats fail quietly.
	return database, atsStore, dbPath, extra, nil
}

// parquetHandles is what a parquet node hands the server: the operational
// store it already expected, plus the parquet-backed watchers.
type parquetHandles struct {
	*sqlitecgo.RustStore
	watchers   *duckdbcgo.Watchers
	system     ats.AttestationStore
	namespaces storage.Namespaces
	location   string
	// postgresCA is the certificate a postgres record is verified against,
	// this node's own: a path on one machine is not written in a namespace.
	postgresCA string
	// 「[Opus 5.6] azure names the managed identity this node is at Azure, which Usage reads」
	// 「[Opus 5.6] the subscription as. proves is how the node says who it is, guarded by mu.」
	azure  config.UsageAzureConfig
	proves entra.Proves
	// 「[Opus 5.6] google lets the node in at Google, for a firestore record. The server」
	// 「[Opus 5.6] says how, once there is one.」
	google func(context.Context) (string, error)
	// dbPath is the operational db; each namespace's landing file sits beside it.
	dbPath string
	// operational is where the tables that are not attestations still live
	// (ADR-024). A namespace is made of its schedules, and this is where they
	// are kept until the rows move under the namespace with everything else.
	operational *sql.DB
	// defaultDB is default's landing file, where default's canvas is.
	defaultDB *sql.DB
	// closing is how each opened namespace is closed, by the name it was opened
	// under: its flusher stopped and its landing file closed. A namespace
	// switched off or deleted leaves a tick behind otherwise, on a prefix that
	// is not being served or is not there.
	mu      sync.Mutex
	closing map[string]opened
	// landings is every open landing file by namespace, the two opened at boot
	// included, so the checkpoint pulse reaches each one's WAL.
	landings map[string]*landed
	// records is every open record store by namespace, the two opened at boot
	// included. closing holds only what OpenNamespace opened, so a spend read
	// off it left default and system — the two that run for the life of the
	// process — out of the total.
	records map[string]*duckdbcgo.DuckdbStore
	// boot is the send loops of default and system, which run until CloseAll.
	boot []sending
}

// sending is a send loop: how to stop it, and what closes once its last send
// is done.
type sending struct {
	stop context.CancelFunc
	sent <-chan struct{}
}

// CloseAll closes every namespace this node opened, each after its last send,
// then stops default's and system's loops after theirs. The process is
// ending; a write it accepted is in the record once this returns.
func (h *parquetHandles) CloseAll() {
	h.mu.Lock()
	names := slices.Sorted(maps.Keys(h.closing))
	boot := h.boot
	h.boot = nil
	h.mu.Unlock()
	for _, name := range names {
		started := time.Now()
		logger.Logger.Infow("Closing a namespace: its last send, then its stores", "namespace", name)
		h.CloseNamespace(name)
		logger.Logger.Infow("A namespace closed", "namespace", name, "took", time.Since(started))
	}
	for _, loop := range boot {
		started := time.Now()
		loop.stop()
		<-loop.sent
		logger.Logger.Infow("A boot store's loop stopped after its last send", "took", time.Since(started))
	}
}

// opened is what closing a namespace has to reach: the flusher, and once its
// last flush is done, every store the namespace opened.
type opened struct {
	stop    context.CancelFunc
	flushed <-chan struct{}
	// closeRecord closes what the landing file sends to, and recordIs names it.
	closeRecord func() error
	recordIs    string
	watchers    *duckdbcgo.WatcherStore
	landing     *landed
}

// landed is a namespace's landing file: the buffer its writes land in, and
// the count of what it holds that the record does not have yet.
type landed struct {
	*sqlitecgo.RustStore
	// db is the file's tables as database/sql speaks them: the canvas, and the
	// watcher execution queue.
	db     *sql.DB
	name   string
	sent   storage.FileSentMark
	files  storage.FilesMark
	unsent atomic.Int64
	// 「[Opus 5.5] filled is told once a file's worth waits unsent (storage.SendBatch).」
	//
	// 「[Opus 5.5] On k, 5000 rows the send had read minutes before read again in 13 ms; 5000 that had」
	// 「[Opus 5.5] landed two hours before read in 6.2 s, off a 5400 rpm disk at 150 reads a second. The stop」
	// 「[Opus 5.5] of 2026-12-21 22:18 had 157479 rows of three hours to send at 150 a second, and was killed」
	// 「[Opus 5.5] after two minutes. Sent when a file's worth waits, the rows are still in memory.」
	filled chan struct{}
}

// 「[Opus 5.5] counted counts n more rows unsent, and tells the sender once a file's」
// 「[Opus 5.5] worth waits.」
func (l *landed) counted(n int64) {
	if l.unsent.Add(n) < storage.SendBatch {
		return
	}
	select {
	case l.filled <- struct{}{}:
	default:
	}
}

// queries answers a namespace's ax reads from this file, which is where its
// attestations are (ADR-037). Built over the operational db, every ax read
// answered from a table holding none of them.
func (l *landed) queries() *storage.SQLQueryStore {
	queries := storage.NewSQLQueryStore(l.db)
	queries.SetRawQuerier(l.RustStore)
	return queries
}

// CreateAttestation lands the write and counts it as unsent. The record is
// not touched: the next send carries it (ADR-037).
func (l *landed) CreateAttestation(as *types.As) error {
	if err := l.RustStore.CreateAttestation(as); err != nil {
		return err
	}
	l.counted(1)
	return nil
}

// CreateAttestations lands many in one transaction (storage.ManyCreator), and
// counts each landed as unsent.
func (l *landed) CreateAttestations(attestations []*types.As) ([]error, error) {
	answers, err := l.RustStore.CreateAttestations(attestations)
	if err != nil {
		return nil, err
	}
	landed := int64(0)
	for _, err := range answers {
		if err == nil {
			landed++
		}
	}
	l.counted(landed)
	return answers, nil
}

// openLanding opens the file a namespace's attestations land in and are read
// from (ADR-037): one per namespace, beside the operational db, named by the
// slug. The operational db is one file for the node and its attestations
// table carries no namespace, so a namespace's rows go in a file of its own.
//
// What the file holds past its send mark is sent first: a process that ended
// before its last send left it there. Then the record is read once, from the
// take-in mark on, and what the file lacks is taken in; the record already
// has those rows, so the send mark moves past them. A record that does not
// answer is a namespace that cannot open: a file behind the record would
// answer reads with a hole in them.
//
// A file that has never sent counts everything it holds as sent. Rows a
// process wrote before this send existed and lost before its flush are in the
// file and not the record, and this does not look for them.
func openLanding(dbPath, name string, record record) (*landed, error) {
	landing, err := openLandingFile(dbPath, name)
	if err != nil {
		return nil, err
	}
	path := landingPath(dbPath, name)
	store := landing.RustStore
	fail := func(err error) (*landed, error) {
		sqlclose.Log(landing.db.Close(), logger.Logger, "the driver of the landing file of "+name)
		sqlclose.Log(store.Close(), logger.Logger, "the landing file of "+name)
		return nil, err
	}

	filed, inFiles := record.(storage.FiledRecord)
	if inFiles {
		held, err := landing.files.Read()
		if err != nil {
			return fail(errors.Wrapf(err, "the landing file of %s could not say which files it holds", name))
		}
		if err := filed.HoldFiles(held); err != nil {
			return fail(errors.Wrapf(err, "the record of %s did not take which files are held", name))
		}
	}

	last, hasSent, err := landing.sent.Read()
	if err != nil {
		return fail(errors.Wrapf(err, "the landing file of %s could not read its send mark", name))
	}
	takenIn := storage.FileMark{Path: path + ".taken-in"}
	waits, err := waitsForItsRecord(landing, record)
	if err != nil {
		return fail(errors.Wrapf(err, "the landing file of %s could not say whether it holds its record", name))
	}
	switch {
	case hasSent && waits:
		if err := landing.tellsTheSender(last); err != nil {
			return fail(err)
		}
	case hasSent:
		// "make sure QNTX can boot under a minute"
		//
		// 「[Opus 5.6] It compacts nothing: whoever opens a namespace waits for this, and at a start that is」
		// 「[Opus 5.6] everybody. On q on 2026-12-24 a start read and wrote the 635 MB of system for 58 s,」
		// 「[Opus 5.6] and q answered nobody for 100. sendEvery compacts once the namespace is open.」
		if err := sendLast(landing, record); err != nil {
			return fail(errors.Wrapf(err, "the landing file of %s could not send what it held before it closed", name))
		}
		// What that send carried was landed by a process that is gone, and
		// never counted here. Nothing is unsent now.
		landing.unsent.Store(0)
	}

	started := time.Now()
	took, err := storage.TakeIn(landing.RustStore, record, takenIn)
	if err != nil {
		return fail(errors.Wrapf(err, "the landing file of %s could not take in its record", name))
	}
	if err := keepHeldFiles(landing, record); err != nil {
		return fail(err)
	}
	elapsed := time.Since(started)
	logger.Logger.Infow("Namespace taken in from the record",
		"namespace", name,
		"file", path,
		"whole", took.Whole,
		"since", took.Since.UTC().Format(time.RFC3339Nano),
		"found", took.Found,
		"taken_in", took.TakenIn,
		"files", took.Files,
		"news", took.News,
		"took", elapsed,
	)
	whole := measure.String(measure.AttrWhole, strconv.FormatBool(took.Whole))
	measure.Took(measure.StoreTakenIn, elapsed, measure.String(measure.AttrStore, name), whole)
	measure.Sized(measure.StoreTakenInRows, took.Found, measure.String(measure.AttrStore, name), whole)

	if !hasSent || took.TakenIn > 0 {
		if err := storage.MarkAllSent(landing.RustStore, landing.sent); err != nil {
			return fail(errors.Wrapf(err, "the landing file of %s could not mark its record's rows as sent", name))
		}
	}

	// A whole record taken in is a WAL the size of the record, until it is
	// checkpointed. Doing it here rather than at the next pulse.
	if took.TakenIn > 0 {
		busy, walPages, checkpointed, err := store.WALCheckpointTruncate()
		if err != nil {
			return fail(errors.Wrapf(err, "the landing file of %s did not checkpoint after its take-in", name))
		}
		logger.Logger.Infow("Landing file checkpointed after take-in",
			"namespace", name, "busy", busy, "wal_pages", walPages, "checkpointed_pages", checkpointed)
	}
	return landing, nil
}

// openLandingFile opens a namespace's landing file and nothing it sends to: a
// sqlite namespace's whole storage, and the first half of openLanding.
func openLandingFile(dbPath, name string) (*landed, error) {
	path := landingPath(dbPath, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, errors.Wrapf(err, "failed to make %s for the landing files", filepath.Dir(path))
	}
	store, err := sqlitecgo.NewFileStore(path)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to open the landing file of %s at %s", name, path)
	}
	db := sql.OpenDB(rustdriver.Connector("namespace:"+name, store.StorePtr(), store.ReadConnPtr(), store.Mu(), store.MuRead(), store))
	db.SetMaxOpenConns(4)
	return &landed{RustStore: store, db: db, name: name, sent: storage.FileSentMark{Path: path + ".sent"}, files: storage.FilesMark{Path: path + ".files"}, filled: make(chan struct{}, 1)}, nil
}

// WALCheckpoint checkpoints the operational db and every landing file, each by
// its own WAL's size. The pulse checkpoints one handle, and a parquet node
// keeps a WAL per namespace: a landing file nobody checkpoints grows without
// bound, and default.db-wal reached 680 MB on its first take-in.
func (h *parquetHandles) WALCheckpoint(truncateAt int64) (busy, walPages, checkpointedPages int, err error) {
	busy, walPages, checkpointedPages, err = h.RustStore.WALCheckpoint(truncateAt)
	if err != nil {
		return busy, walPages, checkpointedPages, err
	}
	h.mu.Lock()
	names := slices.Sorted(maps.Keys(h.landings))
	files := maps.Clone(h.landings)
	h.mu.Unlock()
	for _, name := range names {
		before := walBytesOf(landingPath(h.dbPath, name))
		b, w, c, lerr := files[name].WALCheckpoint(truncateAt)
		if lerr != nil {
			return busy, walPages, checkpointedPages, errors.Wrapf(lerr, "the landing file of %s did not checkpoint", name)
		}
		// Every landing file says what its checkpoint measured. On q the hourly
		// run reported every page copied while system.db-wal stood at 1.4 GB
		// with its main file untouched since 2026-11-04: what is not logged is
		// not known.
		logger.Logger.Debugw("Landing file checkpointed",
			"namespace", name, "busy", b, "wal_pages", w, "checkpointed_pages", c,
			"wal_bytes_before", before, "wal_bytes_after", walBytesOf(landingPath(h.dbPath, name)))
		busy += b
		walPages += w
		checkpointedPages += c
	}
	return busy, walPages, checkpointedPages, nil
}

// walBytesOf is the size of the WAL beside path, and -1 when it cannot be read:
// a number no file has, so an unknown never reads as an empty WAL.
func walBytesOf(path string) int64 {
	info, err := os.Stat(path + "-wal")
	if err != nil {
		return -1
	}
	return info.Size()
}

// OpenNamespace opens one namespace: its attestations and its watchers, which
// is what a namespace holds. The server asks the first time a request names one.
//
// "what I want is for a Namespace to begin life dbless and enable either
// SQLite or parquet or Supabase later on"
//
// Every kind lands a write in the namespace's SQLite file first; the kind is
// what that file sends to. Its watchers stay at the location whatever the kind.
func (h *parquetHandles) OpenNamespace(name string, kept storage.NamespaceRecord) (*namespaces.Universe, error) {
	switch kept.Kind {
	case storage.RecordNone:
		return nil, namespaces.NoStorage{Asked: name}
	case storage.RecordSQLite:
		return h.stays(name)
	case storage.RecordParquet:
		duck, err := duckdbcgo.NewDuckdbStore(h.location, name)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to open the %s store at %s", name, h.location)
		}
		u, err := h.sendsTo(name, parquetRecord{duck})
		if err != nil {
			return nil, err
		}
		h.mu.Lock()
		h.records[name] = duck
		h.mu.Unlock()
		return u, nil
	case storage.RecordPostgres:
		pg, err := openPostgresRecord(kept.URL, h.postgresCA, name)
		if err != nil {
			return nil, err
		}
		return h.sendsTo(name, pg)
	case storage.RecordAzureSQL:
		azure, err := openAzureSQLRecord(kept.URL, azureNode{tenant: h.azure.Tenant, client: h.azure.Client, proves: h.identityToken}, name)
		if err != nil {
			return nil, err
		}
		return h.sendsTo(name, azure)
	case storage.RecordFirestore:
		fs, err := openFirestoreRecord(kept.Project, name, h.letInAtGoogle)
		if err != nil {
			return nil, err
		}
		return h.sendsTo(name, fs)
	}
	return nil, errors.Newf("%s names a record of kind %q, which this node does not know", name, kept.Kind)
}

// 「[Opus 5.6] SetGoogle takes how the node is let in at Google.」
func (h *parquetHandles) SetGoogle(token func(context.Context) (string, error)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.google = token
}

func (h *parquetHandles) letInAtGoogle(ctx context.Context) (string, error) {
	h.mu.Lock()
	google := h.google
	h.mu.Unlock()
	if google == nil {
		return "", errors.New("the node is still starting, and is not let in at Google yet")
	}
	return google(ctx)
}

// sendsTo opens a namespace whose landing file sends to r every sendInterval.
func (h *parquetHandles) sendsTo(name string, r record) (*namespaces.Universe, error) {
	landing, err := openLanding(h.dbPath, name, r)
	if err != nil {
		sqlclose.Log(r.Close(), logger.Logger, r.what()+" of "+name)
		return nil, err
	}
	watchers, err := duckdbcgo.NewWatcherStore(h.location, name)
	if err != nil {
		sqlclose.Log(landing.db.Close(), logger.Logger, "the driver of the landing file of "+name)
		sqlclose.Log(landing.Close(), logger.Logger, "the landing file of "+name)
		sqlclose.Log(r.Close(), logger.Logger, r.what()+" of "+name)
		return nil, errors.Wrapf(err, "failed to open the watchers of %s at %s", name, h.location)
	}

	// Registered once everything opened, so a failed open leaves nothing running.
	// Landed rows reach the record on this send, the same as the stores opened at boot.
	ctx, stop := context.WithCancel(context.Background())
	flushed := make(chan struct{})
	h.register(name, opened{stop: stop, flushed: flushed, closeRecord: r.Close, recordIs: r.what(), watchers: watchers, landing: landing})
	sacred.Go("parquet.send."+name, func() { sendEvery(ctx, landing, r, name, flushed) })
	return h.universe(name, landing, watchers)
}

// stays opens a sqlite namespace: its landing file is the whole of its
// storage, kept on this node, and sends to nothing.
func (h *parquetHandles) stays(name string) (*namespaces.Universe, error) {
	landing, err := openLandingFile(h.dbPath, name)
	if err != nil {
		return nil, err
	}
	watchers, err := duckdbcgo.NewWatcherStore(h.location, name)
	if err != nil {
		sqlclose.Log(landing.db.Close(), logger.Logger, "the driver of the landing file of "+name)
		sqlclose.Log(landing.Close(), logger.Logger, "the landing file of "+name)
		return nil, errors.Wrapf(err, "failed to open the watchers of %s at %s", name, h.location)
	}
	// Nothing sends, so the last send is already done.
	flushed := make(chan struct{})
	close(flushed)
	h.register(name, opened{
		stop:        func() {},
		flushed:     flushed,
		closeRecord: func() error { return nil },
		recordIs:    "no record",
		watchers:    watchers,
		landing:     landing,
	})
	return h.universe(name, landing, watchers)
}

// register is how a namespace that opened is closed later, and where the
// checkpoint pulse finds its landing file.
func (h *parquetHandles) register(name string, was opened) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing == nil {
		h.closing = map[string]opened{}
	}
	h.closing[name] = was
	h.landings[name] = was.landing
}

// universe is everything one namespace holds, named at once.
func (h *parquetHandles) universe(name string, landing *landed, watchers *duckdbcgo.WatcherStore) (*namespaces.Universe, error) {
	// Prompts are attestations of this namespace, so they land where its
	// other attestations do and are sent with them.
	store := storage.NewAtsStore(landing, logger.Logger, name)
	return namespaces.NewUniverse(name, namespaces.Made{
		Store:       store,
		Watchers:    duckdbcgo.NewWatchers(watchers),
		Schedules:   schedule.NewStore(h.operational),
		Canvas:      elementstorage.NewCanvasStore(landing.db),
		Embeddings:  storage.NewEmbeddingStore(landing.db, logger.Logger.Desugar()),
		Rich:        storage.NewRichStore(h.operational, nil, logger.Logger),
		Executions:  schedule.NewExecutionStore(h.operational),
		Prompts:     prompt.NewPromptStore(h.operational, store),
		Aliases:     storage.NewAliasStore(landing.db),
		Queries:     landing.queries(),
		Operational: h.operational,
		Sqlite:      landing.db,
	})
}

// CloseNamespace stops the flusher of a namespace that has been switched off or
// deleted, and waits for its last flush.
//
// Closing one nobody opened is the state this asks for, so it is not an error:
// a namespace can be switched off without anybody having reached it first.
func (h *parquetHandles) CloseNamespace(name string) {
	h.mu.Lock()
	was, open := h.closing[name]
	delete(h.closing, name)
	delete(h.landings, name)
	delete(h.records, name)
	h.mu.Unlock()
	if !open {
		return
	}
	was.stop()
	// 「[Opus 5.5] The last send finishes before anything closes, so a delete that follows」
	// 「[Opus 5.5] drains what it wrote.」
	<-was.flushed
	took := []any{"namespace", name}
	closes := func(what string, close func() error) {
		started := time.Now()
		sqlclose.Log(close(), logger.Logger, what+" of "+name)
		took = append(took, what, time.Since(started))
	}
	closes("the watchers", was.watchers.Close)
	closes(was.recordIs, was.closeRecord)
	closes("the driver of the landing file", was.landing.db.Close)
	closes("the landing file", was.landing.Close)
	logger.Logger.Infow("A namespace's stores closed, each in", took...)
}

// EndNamespace removes the landing file of a namespace the store has ended,
// with its WAL, its mark and its flight records, so a namespace made later
// under the name starts empty (ADR-037).
func (h *parquetHandles) EndNamespace(name string) error {
	h.CloseNamespace(name)
	return removeLanding(h.dbPath, name)
}

// sendEvery sends a landing file's unsent rows to the record every
// 「[Opus 5.5] sendInterval, compacting after, and as soon as a file's worth waits, compacting nothing, and says how many are unsent every unsentInterval, until the」
// namespace is closed. done, when there is one, closes once the last send is
// finished.
//
// The last send is on the way out. A namespace being switched off or deleted
// is not a namespace being told to lose writes, and a deleted one takes its
// landing file with it.
//
// 「[Opus 5.5] It sends, and compacts nothing: on 2026-12-19 a stop of k sent in 8 s, read 1.9 GB to」
// 「[Opus 5.5] compact, and was killed before it was done, while k answered nobody. The next send of a」
// 「[Opus 5.5] node that runs compacts.」
func sendEvery(ctx context.Context, landing *landed, record record, name string, done chan<- struct{}) {
	if done != nil {
		defer close(done)
	}
	send := time.NewTicker(sendInterval)
	defer send.Stop()
	unsent := time.NewTicker(unsentInterval)
	defer unsent.Stop()
	// 「[Opus 5.6] A namespace that rests after an hour, and a node that starts often, never reach the」
	// 「[Opus 5.6] interval: what was sent as they closed and opened is compacted here.」
	opened := time.NewTimer(compactAfterOpen)
	defer opened.Stop()
	// Per tick, not per goroutine: a namespace whose sender died keeps taking
	// attestations and sends none of them.
	sayUnsent := func() {
		measure.Gauge(measure.StoreUnsent, float64(landing.unsent.Load()),
			measure.String(measure.AttrStore, name))
	}
	// What each reader has asked the location for is said where every store
	// 「[Opus 5.5] that reaches it can be reached: server.saySpend. Said per namespace here, it covered the record stores and」
	// none of the others.
	// 「[Opus 5.5] A send that compacts is the interval's. One that does not is a namespace」
	// 「[Opus 5.5] closing, or a file's worth waiting: compaction rewrites the namespace's」
	// 「[Opus 5.5] merged file, and every read and write of it waits meanwhile (ADR-024).」
	sendOnce := func(compacts bool) {
		defer sacred.Said("parquet.send." + name)
		sends := sendLast
		if compacts {
			sends = sendAndCompact
		}
		if err := sends(landing, record); err != nil {
			logger.Logger.Errorw("Sending to the record failed; the rows wait in the landing file for the next send",
				"store", name, "error", err)
		}
		sayUnsent()
	}
	compactOnce := func() {
		defer sacred.Said("parquet.compact." + name)
		if err := compact(landing, record); err != nil {
			logger.Logger.Errorw("The record did not compact after its namespace opened", "store", name, "error", err)
		}
	}
	for {
		select {
		case <-ctx.Done():
			sendOnce(false)
			return
		case <-send.C:
			sendOnce(true)
		case <-opened.C:
			compactOnce()
		case <-landing.filled:
			sendOnce(false)
		case <-unsent.C:
			sayUnsent()
		}
	}
}

// sendAndCompact sends what the landing file holds past its send mark, then
// lets the record do what it does after a send: Parquet compacts (ADR-024).
func sendAndCompact(landing *landed, record record) error {
	sent, err := sendWhatWaits(landing, record)
	if err != nil || sent == 0 {
		return err
	}
	return compact(landing, record)
}

// 「[Opus 5.6] compact lets the record do what it does after a send, and keeps which files are held after it.」
func compact(landing *landed, record record) error {
	if err := record.afterSend(landing.name); err != nil {
		return err
	}
	return keepHeldFiles(landing, record)
}

// 「[Opus 5.6] keepHeldFiles writes which of the record's files the landing file holds whole, for the next」
// 「[Opus 5.6] open. A node that stops before it is written reads the record then, as it did every time.」
func keepHeldFiles(landing *landed, record record) error {
	filed, inFiles := record.(storage.FiledRecord)
	if !inFiles {
		return nil
	}
	held, err := filed.HeldFiles()
	if err != nil {
		return errors.Wrapf(err, "the record of %s did not say which files are held", landing.name)
	}
	return landing.files.Write(held)
}

// 「[Opus 5.5] sendLast sends and compacts nothing: the send of a namespace that closes, and of a file's worth waiting.」
func sendLast(landing *landed, record record) error {
	_, err := sendWhatWaits(landing, record)
	return err
}

// 「[Opus 5.5] sendWhatWaits sends what the landing file holds past its send mark, and says how many.」
func sendWhatWaits(landing *landed, record record) (int, error) {
	name := landing.name
	store := measure.String(measure.AttrStore, name)

	started := time.Now()
	sent, err := storage.SendOut(landing, record, landing.sent)
	landing.unsent.Add(-int64(sent))
	if err != nil {
		return sent, errors.Wrapf(err, "sent %d attestations of %s before the send failed", sent, name)
	}
	if sent == 0 {
		return 0, nil
	}
	took := time.Since(started)
	logger.Logger.Infow("Sent to the record", "store", name, "record", record.what(), "rows", sent, "took", took)
	measure.Took(measure.StoreSent, took, store)
	measure.Sized(measure.StoreSentRows, sent, store)
	return sent, keepHeldFiles(landing, record)
}

// parquetRecord is Parquet at the node's location.
type parquetRecord struct{ *duckdbcgo.DuckdbStore }

func (parquetRecord) what() string { return "the parquet store" }

// afterSend asks for compaction (ADR-024), then says how many files the record
// holds. A send that wrote grows the file count, so it is the moment the
// threshold can have been crossed.
func (r parquetRecord) afterSend(name string) error {
	store := measure.String(measure.AttrStore, name)
	started := time.Now()
	files, bytes, err := r.Compact()
	if err != nil {
		return errors.Wrapf(err, "the record of %s did not compact", name)
	}
	if files > 0 {
		took := time.Since(started)
		logger.Logger.Infow("Compacted Parquet files", "store", name, "files", files, "bytes", bytes, "took", took)
		measure.Took(measure.StoreCompacted, took, store)
		measure.Sized(measure.StoreCompactedFiles, files, store)
		measure.Sized(measure.StoreCompactedBytes, int(bytes), store)
	}

	count, err := r.FileCount()
	if err != nil {
		return errors.Wrapf(err, "the record of %s did not say how many files it holds", name)
	}
	measure.Gauge(measure.StoreFiles, float64(count), store)
	return nil
}

// record is what a namespace's landing file sends to and takes in from: the
// kind its ns.toml's [record] names. A sqlite namespace has none.
type record interface {
	storage.FileWriter
	storage.RawAttestationStore
	storage.QueryableStore
	// afterSend is what the record does once a send wrote to it.
	afterSend(name string) error
	Close() error
	// what names the record where it is logged.
	what() string
}

// RecordSpend is what reading the record has cost, per reader, across every
// store this node has open at its location.
//
// Summed rather than sliced by namespace: what a reader costs is a fact about
// the reader, and which namespace it was in names nothing to go and fix.
//
// Every record store answers, default and system included — they run for the
// life of the process, and a total taken off the namespaces OpenNamespace
// opened left both of them out. The namespace store answers too: its listing
// spans the location and belongs to no namespace.
func (h *parquetHandles) RecordSpend() ([]server.Spend, error) {
	h.mu.Lock()
	asks := make([]asksItsLocation, 0, len(h.records)+1)
	for _, duck := range h.records {
		asks = append(asks, duck)
	}
	h.mu.Unlock()
	if store, ok := h.namespaces.(asksItsLocation); ok {
		asks = append(asks, store)
	}

	summed := map[server.Spend]int64{}
	for _, store := range asks {
		asked, err := store.Requests()
		if err != nil {
			return nil, errors.Wrap(err, "a store did not say what it asked its location for")
		}
		for _, one := range asked {
			summed[server.Spend{Of: one.Of, Request: one.Request}] += one.Count
		}
	}

	spend := make([]server.Spend, 0, len(summed))
	for what, count := range summed {
		what.Count = count
		spend = append(spend, what)
	}
	// Most spent first: the top row is where to look.
	sort.Slice(spend, func(i, j int) bool { return spend[i].Count > spend[j].Count })
	return spend, nil
}

// asksItsLocation is a store that keeps a tally of what it has asked its
// location for. Every store holding an Objects answers this; the ones reaching
// S3 through DuckDB's own client do not, and are counted where their file
// lists are known instead.
type asksItsLocation interface {
	Requests() ([]duckdbcgo.Asked, error)
}

// Landings is the database behind each namespace: where it is, how big it and
// its write-ahead log have grown, and how many attestations it answers from.
//
// One per namespace and never one for all of them (ADR-037), which is the
// shape a panel drawing a single path was hiding.
func (h *parquetHandles) Landings() ([]server.Landing, error) {
	h.mu.Lock()
	names := slices.Sorted(maps.Keys(h.landings))
	files := maps.Clone(h.landings)
	h.mu.Unlock()

	landings := make([]server.Landing, 0, len(names))
	for _, name := range names {
		path := landingPath(h.dbPath, name)

		held, err := files[name].CountAttestations()
		if err != nil {
			return nil, errors.Wrapf(err, "the landing file of %s at %s did not count", name, path)
		}

		landings = append(landings, server.Landing{
			Namespace:    name,
			Path:         path,
			Bytes:        sizeOf(path),
			WalBytes:     sizeOf(path + "-wal"),
			Attestations: held,
		})
	}
	return landings, nil
}

// sizeOf is how many bytes a file holds, and nought for one that is not there
// — a WAL that has been checkpointed away is absent rather than empty.
func sizeOf(path string) int64 {
	stat, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return stat.Size()
}

// Namespaces is the capability namespace routes assert for.
func (h *parquetHandles) Namespaces() storage.Namespaces {
	return h.namespaces
}

// Universes is what this node holds: the default, system, the list of the rest,
// and the way to open one. A parquet node keeps namespaces, so it answers with
// all of it — dflt is the store already opened at boot, handed back rather than
// opened twice.
func (h *parquetHandles) Universes(dflt ats.AttestationStore) (*namespaces.Held, error) {
	dfltLanding := h.landings[duckdbcgo.NamespaceDefault()]
	systemLanding := h.landings[duckdbcgo.NamespaceSystem]
	made := namespaces.Made{
		Store:       dflt,
		Watchers:    h.watchers,
		Schedules:   schedule.NewStore(h.operational),
		Canvas:      elementstorage.NewCanvasStore(h.defaultDB),
		Embeddings:  storage.NewEmbeddingStore(h.operational, logger.Logger.Desugar()),
		Rich:        storage.NewRichStore(h.operational, nil, logger.Logger),
		Executions:  schedule.NewExecutionStore(h.operational),
		Prompts:     prompt.NewPromptStore(h.operational, dflt),
		Aliases:     storage.NewAliasStore(dfltLanding.db),
		Queries:     dfltLanding.queries(),
		Operational: h.operational,
		Sqlite:      dfltLanding.db,
	}
	def, err := namespaces.NewUniverse(duckdbcgo.NamespaceDefault(), made)
	if err != nil {
		return nil, err
	}
	// system is the node itself, and it is made the same way anything is.
	// "system namespace should have no canvas"
	made.Store = h.system
	made.Canvas = nil
	made.Embeddings = storage.NewEmbeddingStore(systemLanding.db, logger.Logger.Desugar())
	made.Aliases = storage.NewAliasStore(systemLanding.db)
	made.Queries = systemLanding.queries()
	made.Sqlite = systemLanding.db
	sys, err := namespaces.NewUniverse(duckdbcgo.NamespaceSystem, made)
	if err != nil {
		return nil, err
	}

	held := &namespaces.Held{}
	held.SetDefault(def)
	held.SetSystem(sys)
	held.SetKnown(h.namespaces)
	held.SetOpener(h)
	return held, nil
}

// flushBackoffCap is the longest the flush waits after failing. A store that
// cannot take a write at 5s will not at 10, and each try buffers the same fires
// again.
const flushBackoffCap = 5 * time.Minute

// nextFlushWait doubles the wait after a failed flush, up to flushBackoffCap,
// and returns to the base once one succeeds.
func nextFlushWait(wait, base time.Duration, failed bool) time.Duration {
	if !failed {
		return base
	}
	return min(wait*2, flushBackoffCap)
}

func flushWatcherFires(watchers *duckdbcgo.WatcherStore, interval time.Duration) {
	wait := interval
	failures := 0
	for {
		time.Sleep(wait)
		// Per tick, not per goroutine. This is the only thing that moves
		// buffered fires into Parquet, so a recover at the goroutine boundary
		// would log the panic and then leave the node recording fires that
		// reach the bucket never. One bad tick is one bad tick; the next one
		// still runs.
		func() {
			defer sacred.Said("parquet.flush.watcher_fires")
			err := watchers.Flush()
			wait = nextFlushWait(wait, interval, err != nil)
			if err != nil {
				failures++
				logger.Logger.Errorw("periodic watcher fire flush failed", "error", err, "failures_in_a_row", failures, "retry_in", wait.String())
				return
			}
			if failures > 0 {
				logger.Logger.Infow("periodic watcher fire flush recovered", "failures_in_a_row", failures)
				failures = 0
			}
		}()
	}
}

// 「[Opus 5.5] bootStep is a step of the open that says, at info, how long it took since」
// 「[Opus 5.5] the step before it: the open said nothing for minutes on Q.」
func bootStep() func(string) {
	last := time.Now()
	return func(what string) {
		now := time.Now()
		logger.Logger.Infow("Boot step", "step", what, "took_ms", now.Sub(last).Milliseconds())
		last = now
	}
}
