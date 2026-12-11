package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	netpprof "net/http/pprof"
	"time"

	errors "github.com/teranos/sacred-error"
)

// pprofPrefix is what net/http/pprof's init() registers on
// http.DefaultServeMux whenever the package is linked in, blank import or not.

// The node serves its own mux and nothing put these on it, so they are absent
// from the public listener by construction.
const pprofPrefix = "/debug/pprof/"

// pprofMux serves the profiling endpoints by naming their handlers, rather
// than by inheriting whatever else is on the default mux.
func pprofMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc(pprofPrefix, netpprof.Index)
	mux.HandleFunc(pprofPrefix+"cmdline", netpprof.Cmdline)
	mux.HandleFunc(pprofPrefix+"profile", netpprof.Profile)
	mux.HandleFunc(pprofPrefix+"symbol", netpprof.Symbol)
	mux.HandleFunc(pprofPrefix+"trace", netpprof.Trace)
	mux.HandleFunc(duckdbMemoryPath, serveDuckdbMemory)
	return mux
}

// "right, so we know its QNTX itself that is memory hungry for some reason"
// "DuckDB can report both itself from inside QNTX, through its duckdb_memory()
// 「[Opus 5.5] and current_setting('memory_limit'), but QNTX exposes neither today."」
// "Seems usefull"

// 「[Opus 5.5] duckdbMemoryPath answers beside pprof, on the loopback listener, so it is」
// 「[Opus 5.5] read from the box even when the public side does not answer.」
const duckdbMemoryPath = "/debug/duckdb/memory"

// 「[Opus 5.5] serveDuckdbMemory answers every DuckDB open in this process, each with what」
// 「[Opus 5.5] it says of its memory_limit, threads and duckdb_memory().」
func serveDuckdbMemory(w http.ResponseWriter, _ *http.Request) {
	said, err := duckdbMemory()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(said); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// servePprof runs the profiling endpoints on their own loopback listener. A
// reverse proxy makes every public request arrive from 127.0.0.1, so a
// separate port is what tells a stranger from the machine itself.
func (s *QNTXServer) servePprof(port int) {
	// Zero means zero: no port, no listener. Passing 0 to net.Listen would let
	// the OS pick one, which is profiling on an address nobody asked for.
	if port <= 0 {
		s.logger.Infow("Profiling endpoints are off", "pprof_port", port)
		return
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           pprofMux(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.logger.Infow("Profiling endpoints listening", "addr", addr, "path", pprofPrefix)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		s.logger.Errorw("Profiling listener stopped; /debug/pprof is unreachable",
			"addr", addr, "error", err)
	}
}
