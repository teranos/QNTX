package server

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/internal/db/rustdriver"
	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/internal/sqlclose"
	errors "github.com/teranos/sacred-error"
)

// "i want to kill the db element in the ui, tht should mean it needs to die at the backend as well,"
// "i care about how many attestations are in the DB's"
// "but it's not worth breaking your back on getting that number as real time as possible"
//
// 「[Opus 5.5] The node counts what it holds when someone asks, and not on a ticker.」
// 「[Opus 5.5] Nobody asking is nothing counted.」

// 「[Opus 5.5] WriteLockInspector exposes write lock holder diagnostics.」
// 「[Opus 5.5] Implemented by RustStore.WriteHolderInfo.」
type WriteLockInspector interface {
	WriteHolderInfo() (holder string, held time.Duration)
}

// 「[Opus 5.5] countPace is the multiple of a count's duration it is answered from before it」
// 「[Opus 5.5] is counted again: at 10, the node is counting at most a tenth of the time」
// 「[Opus 5.5] however often it is asked.」
const countPace = 10

// 「[Opus 5.5] attestationCounter is a backend that counts the attestations it holds.」
// 「[Opus 5.5] RustStore and DuckdbStore both implement it.」
type attestationCounter interface {
	CountAttestations() (int, error)
}

// 「[Opus 5.5] RecordReporter is a backend whose record is somewhere the node has to ask,」
// 「[Opus 5.5] and which can say what the asking has cost. A backend holding everything on」
// 「[Opus 5.5] the node has nothing to report and does not implement this.」
type RecordReporter interface {
	RecordSpend() ([]Spend, error)
}

// 「[Opus 5.5] LandingReporter is a backend that answers reads from a database per」
// 「[Opus 5.5] namespace rather than from one (ADR-037).」
type LandingReporter interface {
	Landings() ([]Landing, error)
}

// 「[Opus 5.5] A Landing is one namespace's database and how many attestations it answers from.」
type Landing struct {
	Namespace    string `json:"namespace"`
	Path         string `json:"path"`
	Bytes        int64  `json:"bytes"`
	WalBytes     int64  `json:"wal_bytes"`
	Attestations int    `json:"attestations"`
}

// 「[Opus 5.5] Spend is one reader and what it has cost against the record: the name make」
// 「[Opus 5.5] parity gives it, the request, and how many.」
type Spend struct {
	Of      string `json:"of"`
	Request string `json:"request"`
	Count   int64  `json:"count"`
}

// 「[Opus 5.5] spentAcross folds every reporter's tally into one row per reader and」
// 「[Opus 5.5] request, most spent first.」
//
// 「[Opus 5.5] A reporter that fails takes the whole answer down rather than being skipped:」
// 「[Opus 5.5] a total quietly missing one of its readers is worse than no total, because」
// 「[Opus 5.5] it reads as that reader spending nothing.」
func spentAcross(reporters []RecordReporter) ([]Spend, error) {
	summed := map[Spend]int64{}
	for _, reporter := range reporters {
		spent, err := reporter.RecordSpend()
		if err != nil {
			return nil, err
		}
		for _, one := range spent {
			summed[Spend{Of: one.Of, Request: one.Request}] += one.Count
		}
	}

	spend := make([]Spend, 0, len(summed))
	for what, count := range summed {
		what.Count = count
		spend = append(spend, what)
	}
	sort.Slice(spend, func(i, j int) bool { return spend[i].Count > spend[j].Count })
	return spend, nil
}

// 「[Opus 5.5] spendEvery is how often what each reader has cost is said as a metric. The」
// 「[Opus 5.5] stores keep the totals in memory, so saying them is reading counters.」
const spendEvery = 30 * time.Second

// 「[Opus 5.5] startSayingSpend says, as a delta, what each reader has cost since it was」
// 「[Opus 5.5] last said. Only a backend whose record is off the node has a reader to say.」
func (s *QNTXServer) startSayingSpend() {
	if len(s.recordReporters) == 0 {
		return
	}
	s.wg.Go("spend.said", func() {
		tick := time.NewTicker(spendEvery)
		defer tick.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-tick.C:
				spend, err := spentAcross(s.recordReporters)
				if err != nil {
					s.logger.Warnw("Record spend unavailable", "error", err)
					continue
				}
				s.saySpend(spend)
			}
		}
	})
}

// 「[Opus 5.5] saySpend emits what each reader has cost since the last say.」
//
// 「[Opus 5.5] The stores count from when they opened and the metric takes a delta, so what」
// 「[Opus 5.5] was said last time is subtracted here rather than drained from the stores.」
// 「[Opus 5.5] A restart is a gap and not a spike, because saidSpend starts empty beside」
// 「[Opus 5.5] stores that start at zero. Only startSayingSpend's goroutine calls this.」
func (s *QNTXServer) saySpend(spend []Spend) {
	if s.saidSpend == nil {
		s.saidSpend = map[Spend]int64{}
	}
	for _, one := range spend {
		seen := Spend{Of: one.Of, Request: one.Request}
		since := one.Count - s.saidSpend[seen]
		s.saidSpend[seen] = one.Count
		if since <= 0 {
			continue
		}
		measure.Count(measure.StoreRequests, since,
			measure.String(measure.AttrOf, one.Of),
			measure.String(measure.AttrRequest, one.Request))
	}
}

// 「[Opus 5.5] rawUnwrapper is AtsStore's escape hatch to the concrete backend.」
type rawUnwrapper interface {
	Raw() storage.RawAttestationStore
}

// 「[Opus 5.5] ErrNoAttestationCounter is a store that cannot be asked for a count. A count」
// 「[Opus 5.5] that was asked for and failed is a different error.」
var ErrNoAttestationCounter = errors.New("backend cannot count attestations")

// 「[Opus 5.5] countAttestations asks the store that owns the attestations (ADR-024).」
func countAttestations(store any) (int, error) {
	counter, ok := store.(attestationCounter)
	if !ok {
		unwrapped, isWrapper := store.(rawUnwrapper)
		if !isWrapper {
			return 0, errors.WithDetail(ErrNoAttestationCounter,
				fmt.Sprintf("store %T is neither a counter nor a wrapper around one", store))
		}
		if counter, ok = unwrapped.Raw().(attestationCounter); !ok {
			return 0, errors.WithDetail(ErrNoAttestationCounter,
				fmt.Sprintf("store %T wraps %T, which cannot count", store, unwrapped.Raw()))
		}
	}
	n, err := counter.CountAttestations()
	if err != nil {
		return 0, errors.WithDetail(err, fmt.Sprintf("counted by %T", counter))
	}
	return n, nil
}

// 「[Opus 5.5] counted is the last count of what the node holds, and when and how long it took.」
type counted struct {
	mu       sync.Mutex
	held     int
	err      error
	at       time.Time
	took     time.Duration
	counting chan struct{} // open while a count runs; those who ask meanwhile wait on it
}

// 「[Opus 5.5] fresh is whether the last count still answers: younger than countPace times」
// 「[Opus 5.5] what it took.」
func (c *counted) fresh(now time.Time) bool {
	return !c.at.IsZero() && now.Sub(c.at) < c.took*countPace
}

// 「[Opus 5.5] heldAttestations is how many attestations the node holds: counted now, or the」
// 「[Opus 5.5] last count while that is fresh. One count runs at a time; whoever asks while it」
// 「[Opus 5.5] runs is answered by it.」
func (s *QNTXServer) heldAttestations() (int, error) {
	c := &s.counted
	c.mu.Lock()
	if c.fresh(time.Now()) {
		held, err := c.held, c.err
		c.mu.Unlock()
		return held, err
	}
	if running := c.counting; running != nil {
		c.mu.Unlock()
		<-running
		c.mu.Lock()
		held, err := c.held, c.err
		c.mu.Unlock()
		return held, err
	}
	done := make(chan struct{})
	c.counting = done
	c.mu.Unlock()

	started := time.Now()
	held, err := s.countHeld()
	took := time.Since(started)

	c.mu.Lock()
	c.held, c.err, c.at, c.took, c.counting = held, err, time.Now(), took, nil
	c.mu.Unlock()
	close(done)
	return held, err
}

// 「[Opus 5.5] countHeld counts every database the node answers from: one per namespace where」
// 「[Opus 5.5] the backend keeps one per namespace (ADR-037), and otherwise the store that」
// 「[Opus 5.5] owns the attestations.」
func (s *QNTXServer) countHeld() (int, error) {
	if s.landingReporter != nil {
		landings, err := s.landingReporter.Landings()
		if err != nil {
			return 0, errors.Wrap(err, "the namespaces' databases did not count")
		}
		held := 0
		for _, one := range landings {
			held += one.Attestations
		}
		return held, nil
	}

	held, err := countAttestations(s.held.Served())
	if !errors.Is(err, ErrNoAttestationCounter) {
		return held, err
	}

	db, openErr := openSQLite(s.dbPath)
	if openErr != nil {
		return 0, errors.Wrapf(openErr, "the attestations at %s could not be opened to count", s.dbPath)
	}
	defer func() { sqlclose.Log(db.Close(), s.logger, "the count's connection") }()
	rustdriver.SetCaller("attestations-counted")
	if err := db.QueryRow("SELECT COUNT(*) FROM attestations").Scan(&held); err != nil {
		return 0, errors.Wrapf(err, "the attestations at %s did not count", s.dbPath)
	}
	return held, nil
}
