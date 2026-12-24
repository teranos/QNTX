//go:build cgo && rustduckdb

package commands

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/storage/duckdbcgo"
	"github.com/teranos/QNTX/ats/types"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	"github.com/teranos/QNTX/server/namespaces"
)

// "oh does it even work ?"

// It did not: every namespace's Queries read the operational db, which holds
// no attestations on a parquet node.
func TestANamespaceAnswersAxFromItsOwnFile(t *testing.T) {
	h := openedParquetNode(t)

	u, err := h.OpenNamespace("Pond", storage.NamespaceRecord{Kind: storage.RecordParquet})
	require.NoError(t, err)
	t.Cleanup(func() { h.CloseNamespace("Pond") })

	requireAxFinds(t, h.landings["Pond"], u)
}

func TestTheDefaultNamespaceAnswersAxFromItsOwnFile(t *testing.T) {
	h := openedParquetNode(t)

	held, err := h.Universes(h.system)
	require.NoError(t, err)

	requireAxFinds(t, h.landings[duckdbcgo.NamespaceDefault()], held.ServedUniverse())
}

// openedParquetNode is a parquet node over a file:// record, with default and
// system opened the way openParquetDatabase opens them.
func openedParquetNode(t *testing.T) *parquetHandles {
	t.Helper()
	dir := t.TempDir()
	h := &parquetHandles{
		location:    "file://" + filepath.Join(dir, "record"),
		dbPath:      filepath.Join(dir, "qntx-operational.db"),
		operational: qntxtest.CreateTestDB(t),
		landings:    map[string]*landed{},
		records:     map[string]*duckdbcgo.DuckdbStore{},
	}
	for _, name := range []string{duckdbcgo.NamespaceDefault(), duckdbcgo.NamespaceSystem} {
		record, err := duckdbcgo.NewDuckdbStore(h.location, name)
		require.NoError(t, err)
		landing, err := openLanding(h.dbPath, name, parquetRecord{record})
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, landing.db.Close())
			require.NoError(t, landing.Close())
			require.NoError(t, record.Close())
		})
		h.landings[name] = landing
		h.records[name] = record
	}
	watchers, err := duckdbcgo.NewWatcherStore(h.location, duckdbcgo.NamespaceDefault())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, watchers.Close()) })
	h.watchers = duckdbcgo.NewWatchers(watchers)
	h.defaultDB = h.landings[duckdbcgo.NamespaceDefault()].db
	h.system = h.landings[duckdbcgo.NamespaceSystem]
	return h
}

// requireAxFinds lands one attestation in the namespace's file and asks the
// namespace's Queries for it.
func requireAxFinds(t *testing.T, landing *landed, u *namespaces.Universe) {
	t.Helper()
	require.NoError(t, landing.CreateAttestation(&types.As{
		ID:         "AS-RIPPLE",
		Subjects:   []string{"pond"},
		Predicates: []string{"ripples"},
		Contexts:   []string{"dawn"},
		Actors:     []string{"heron"},
		Timestamp:  time.Date(2026, 10, 2, 6, 0, 0, 0, time.UTC),
		Source:     "test",
	}))

	found, err := u.Queries().ExecuteAxQuery(context.Background(), types.AxFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Predicates: []string{"ripples"}, Limit: ats.EveryRow})
	require.NoError(t, err)
	require.Len(t, found, 1, "the attestation is in %s's file and ax did not find it", u.Name())
	require.Equal(t, "AS-RIPPLE", found[0].ID)
}

// 「[Opus 5.5] asksAfter is a record that counts how often it was asked to do what follows a send.」
type asksAfter struct {
	parquetRecord
	asked int
	told  chan struct{}
}

func (r *asksAfter) afterSend(name string) error {
	r.asked++
	select {
	case r.told <- struct{}{}:
	default:
	}
	return r.parquetRecord.afterSend(name)
}

// 「[Opus 5.5] A namespace that closes has sent what it held, and compacted nothing. A send of a」
// 「[Opus 5.5] namespace that stays open compacts.」
func TestAClosingNamespaceSendsAndDoesNotCompact(t *testing.T) {
	h := openedParquetNode(t)
	landing := h.landings[duckdbcgo.NamespaceDefault()]
	kept := &asksAfter{parquetRecord: parquetRecord{h.records[duckdbcgo.NamespaceDefault()]}}
	says := func(id string) *types.As {
		return &types.As{
			ID: id, Subjects: []string{"pond"}, Predicates: []string{"ripples"}, Contexts: []string{"dawn"},
			Actors: []string{"heron"}, Timestamp: time.Date(2026, 12, 19, 1, 2, 0, 0, time.UTC), Source: "test",
		}
	}

	require.NoError(t, landing.CreateAttestation(says("AS-CLOSES")))
	ended, end := context.WithCancel(context.Background())
	end()
	sendEvery(ended, landing, kept, "default", nil)
	require.Zero(t, landing.unsent.Load())
	count, err := kept.FileCount()
	require.NoError(t, err)
	require.Equal(t, 1, count)
	require.Zero(t, kept.asked)

	require.NoError(t, landing.CreateAttestation(says("AS-STAYS")))
	require.NoError(t, sendAndCompact(landing, kept))
	require.Equal(t, 1, kept.asked)
}

// "make sure QNTX can boot under a minute"
//
// 「[Opus 5.6] What a namespace sent and merged itself is not read back when it opens again, by a store」
// 「[Opus 5.6] that was not there; what another wrote into its record is.」
func TestANamespaceThatOpensAgainReadsOnlyWhatItHasNotSeen(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "qntx-operational.db")
	location := "file://" + filepath.Join(dir, "record")
	opens := func() (parquetRecord, *landed, func()) {
		store, err := duckdbcgo.NewDuckdbStore(location, "Pond")
		require.NoError(t, err)
		record := parquetRecord{store}
		landing, err := openLanding(dbPath, "Pond", record)
		require.NoError(t, err)
		return record, landing, func() {
			require.NoError(t, landing.db.Close())
			require.NoError(t, landing.Close())
			require.NoError(t, store.Close())
		}
	}
	says := func(id string, second int) *types.As {
		return &types.As{
			ID: id, Subjects: []string{"pond"}, Predicates: []string{"ripples"}, Contexts: []string{"dawn"},
			Actors: []string{"heron"}, Timestamp: time.Date(2026, 12, 24, 0, 23, second, 0, time.UTC), Source: "test",
		}
	}
	news := func(record parquetRecord, landing *landed) int {
		held, err := landing.files.Read()
		require.NoError(t, err)
		files, err := record.Files()
		require.NoError(t, err)
		require.NotEmpty(t, files)
		return len(files) - len(held)
	}

	record, landing, closes := opens()
	for i := range 17 {
		require.NoError(t, landing.CreateAttestation(says(fmt.Sprintf("AS-%d", i), i)))
		require.NoError(t, sendLast(landing, record))
	}
	require.Zero(t, news(record, landing), "a file the namespace sent is not kept as held")
	require.NoError(t, compact(landing, record))
	count, err := record.FileCount()
	require.NoError(t, err)
	require.Equal(t, 1, count, "seventeen files were not merged")
	require.Zero(t, news(record, landing), "the merge of what the namespace sent is not kept as held")
	closes()

	elsewhere, err := duckdbcgo.NewDuckdbStore(location, "Pond")
	require.NoError(t, err)
	_, err = elsewhere.WriteFile([]*types.As{says("AS-elsewhere", 30)})
	require.NoError(t, err)
	require.NoError(t, elsewhere.Close())

	record, landing, closes = opens()
	defer closes()
	require.True(t, landing.AttestationExists("AS-elsewhere"), "what another wrote was not taken in")
	require.Zero(t, news(record, landing))
}

// "make sure QNTX can boot under a minute"
//
// 「[Opus 5.6] A namespace that opens has sent what it held, and whoever opened it did not wait for a」
// 「[Opus 5.6] compaction: that comes once it has been open for a while.」
func TestAnOpeningNamespaceSendsAndCompactsLater(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "qntx-operational.db")
	store, err := duckdbcgo.NewDuckdbStore("file://"+filepath.Join(dir, "record"), "Pond")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	kept := &asksAfter{parquetRecord: parquetRecord{store}, told: make(chan struct{}, 1)}
	says := func(id string) *types.As {
		return &types.As{
			ID: id, Subjects: []string{"pond"}, Predicates: []string{"ripples"}, Contexts: []string{"dawn"},
			Actors: []string{"heron"}, Timestamp: time.Date(2026, 12, 24, 0, 23, 0, 0, time.UTC), Source: "test",
		}
	}

	first, err := openLanding(dbPath, "Pond", kept)
	require.NoError(t, err)
	require.NoError(t, first.CreateAttestation(says("AS-SENT")))
	require.NoError(t, sendLast(first, kept))
	require.NoError(t, first.CreateAttestation(says("AS-LEFT")))
	require.NoError(t, first.db.Close())
	require.NoError(t, first.Close())

	again, err := openLanding(dbPath, "Pond", kept)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, again.db.Close())
		require.NoError(t, again.Close())
	})
	count, err := kept.FileCount()
	require.NoError(t, err)
	require.Equal(t, 2, count, "what was left as it closed was not sent as it opened")
	require.Zero(t, kept.asked, "whoever opened the namespace waited for a compaction")

	was := compactAfterOpen
	compactAfterOpen = time.Millisecond
	t.Cleanup(func() { compactAfterOpen = was })
	running, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go sendEvery(running, again, kept, "Pond", done)
	select {
	case <-kept.told:
	case <-time.After(30 * time.Second):
		t.Fatal("a namespace that stays open was never compacted")
	}
	stop()
	<-done
	require.Equal(t, 1, kept.asked)
}

// 「[Opus 5.5] A landing file sends once a file's worth waits, and not before: it does not wait for the interval, and compacts nothing.」
func TestALandingFileSendsOnceAFilesWorthWaits(t *testing.T) {
	h := openedParquetNode(t)
	landing := h.landings[duckdbcgo.NamespaceDefault()]
	record := parquetRecord{h.records[duckdbcgo.NamespaceDefault()]}
	rows := func(from, n int) []*types.As {
		many := make([]*types.As, 0, n)
		for i := from; i < from+n; i++ {
			many = append(many, &types.As{
				ID: fmt.Sprintf("AS-%05d", i), Subjects: []string{"pond"}, Predicates: []string{"ripples"}, Contexts: []string{"dawn"},
				Actors: []string{"heron"}, Timestamp: time.Date(2026, 12, 21, 22, 18, 0, 0, time.UTC), Source: "test",
			})
		}
		return many
	}

	_, err := landing.CreateAttestations(rows(0, storage.SendBatch-1))
	require.NoError(t, err)
	require.Empty(t, landing.filled, "one row short of a file, the sender was told to send")
	require.NoError(t, landing.CreateAttestation(rows(storage.SendBatch-1, 1)[0]))
	require.Len(t, landing.filled, 1, "a file's worth waits and the sender was not told")

	running, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	kept := &asksAfter{parquetRecord: record}
	go sendEvery(running, landing, kept, "default", done)
	require.Eventually(t, func() bool { return landing.unsent.Load() == 0 }, 60*time.Second, 100*time.Millisecond,
		"a file's worth waited and was not sent before the interval")
	stop()
	<-done
	count, err := record.FileCount()
	require.NoError(t, err)
	require.Equal(t, 1, count)
	require.Zero(t, kept.asked, "a file's worth sent, and the namespace was compacted")
}
