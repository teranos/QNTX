package server

import (
	"runtime"
	"time"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/mem"

	"github.com/teranos/QNTX/server/syscap"
)

// The node's own answers for the rotating slot (StatusLineNode).

// 「[Opus 5.5] Everything here is in memory or read when the frame is drawn. The row is polled」
// 「[Opus 5.5] by a terminal, so the one frame that reaches a store, the attestations, is」
// 「[Opus 5.5] answered from its last count while that is fresh (attestations_counted.go).」

// Goroutines and HeapBytes are what pprof would tell you, without going to
// pprof. Both are counters the runtime already keeps.

// A goroutine count that climbs and never falls is the shape of a leak, and it
// is only visible if somebody is looking at it.
func (s *QNTXServer) Goroutines() int { return runtime.NumGoroutine() }

// HeapBytes is what is allocated and reachable now. ReadMemStats stops the
// world briefly, so this is read when a frame is drawn rather than on a ticker.
func (s *QNTXServer) HeapBytes() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// Uptime is how long this process has been answering.
func (s *QNTXServer) Uptime() time.Duration {
	if s == nil || s.startedAt.IsZero() {
		return 0
	}
	return time.Since(s.startedAt)
}

// ParserVersion is the ats WASM module's own version, or empty where the parser
// is the Go one and has none to report.
func (s *QNTXServer) ParserVersion() string {
	return syscap.Get(s.dbPath).ParserVersion
}

// 「[Opus 5.5] Pressure is CPU and memory in use, read when the frame is drawn. CPU is what」
// 「[Opus 5.5] it was since the last time it was read, so asking never waits to sample.」
func (s *QNTXServer) Pressure() (float64, float64, bool) {
	busy, err := cpu.Percent(0, false)
	if err != nil || len(busy) == 0 {
		return 0, 0, false
	}
	used, err := mem.VirtualMemory()
	if err != nil {
		return 0, 0, false
	}
	return busy[0], used.UsedPercent, true
}

// 「[Opus 5.5] Attestations is how many the node holds, counted when asked. False is」
// 「[Opus 5.5] uncounted rather than none — a backend that cannot count says so.」
func (s *QNTXServer) Attestations() (int, bool) {
	if s == nil {
		return 0, false
	}
	held, err := s.heldAttestations()
	return held, err == nil
}

// Watchers is how many this node has loaded, read from the engine rather than
// counted in the store.
func (s *QNTXServer) Watchers() int {
	if s == nil {
		return 0
	}
	loaded := 0
	for _, engine := range s.allEngines() {
		loaded += len(engine.GetAllWatchers())
	}
	return loaded
}

// Schedules asks the store, which is why frames are produced only when drawn —
// at rest that is once per sweep rather than once per redraw.
func (s *QNTXServer) Schedules() int {
	if s == nil || s.scheduleStore == nil {
		return 0
	}

	jobs, err := s.scheduleStore.ListAllScheduledJobs()
	if err != nil {
		s.logger.Warnw("status line could not count schedules", "error", err)
		return 0
	}
	return len(jobs)
}

// Handlers is what the pulse registry holds: the built-in job handlers plus one
// proxy per handler a plugin declared.
func (s *QNTXServer) Handlers() int {
	if s == nil {
		return 0
	}

	registry := s.daemon.Registry()
	if registry == nil {
		return 0
	}
	return len(registry.Names())
}

// HandlerNames is the same registry by name. A plugin's handlers carry its name
// as their namespace, which is what lets a slot pick out its own.
func (s *QNTXServer) HandlerNames() []string {
	if s == nil {
		return nil
	}

	registry := s.daemon.Registry()
	if registry == nil {
		return nil
	}
	return registry.Names()
}

// Refusals is what the auth handler has turned away since this process started.
// A node running without auth refuses nobody and reports so.
func (s *QNTXServer) Refusals() (int64, int64) {
	if s == nil || s.authHandler == nil {
		return 0, 0
	}
	return s.authHandler.Refusals()
}
