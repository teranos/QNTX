package server

import (
	"net/http"
	"sync"
	"time"

	"github.com/teranos/QNTX/internal/governance"
)

// ConsoleLog represents a browser console message
type ConsoleLog struct {
	Timestamp time.Time `json:"timestamp"`
	Level     string    `json:"level"` // error, warn, info, debug
	Message   string    `json:"message"`
	Stack     string    `json:"stack,omitempty"`
	URL       string    `json:"url,omitempty"`
}

// ConsoleBuffer holds recent browser console logs
type ConsoleBuffer struct {
	logs     []ConsoleLog
	maxSize  int
	mu       sync.RWMutex
	onNewLog func(ConsoleLog) // Callback for printing to terminal
}

// NewConsoleBuffer creates a new console log buffer
func NewConsoleBuffer(maxSize int) *ConsoleBuffer {
	return &ConsoleBuffer{
		logs:    make([]ConsoleLog, 0, maxSize),
		maxSize: maxSize,
	}
}

// Add adds a log entry to the buffer
func (cb *ConsoleBuffer) Add(log ConsoleLog) {
	cb.mu.Lock()

	// Add timestamp if not set
	if log.Timestamp.IsZero() {
		log.Timestamp = time.Now()
	}

	// Add to buffer (circular)
	if len(cb.logs) >= cb.maxSize {
		cb.logs = cb.logs[1:] // Remove oldest
	}
	cb.logs = append(cb.logs, log)

	// Get callback reference while holding lock
	callback := cb.onNewLog
	cb.mu.Unlock()

	// Call callback outside lock to prevent deadlocks
	if callback != nil {
		callback(log)
	}
}

// GetAll returns all logs in the buffer
func (cb *ConsoleBuffer) GetAll() []ConsoleLog {
	cb.mu.RLock()
	defer cb.mu.RUnlock()

	// Return a copy
	result := make([]ConsoleLog, len(cb.logs))
	copy(result, cb.logs)
	return result
}

// HandleCrashTest triggers a deliberate crash to verify the flight recorder.
// Dev mode only.
func (s *QNTXServer) HandleCrashTest(w http.ResponseWriter, r *http.Request) {
	if !s.isDevMode() {
		writeError(w, http.StatusForbidden, governance.Say("crash-test-only-available-in-dev-mode"))
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, governance.Say("post-only"))
		return
	}
	type crashTester interface {
		CrashTest()
	}
	if ct, ok := s.held.Served().(crashTester); ok {
		deliver(w, s.logger, []byte("triggering crash test — check /dev/shm, or beside the database where the machine has none, for the .flight files\n"), "crash test notice")
		// The notice must leave before the store goes down with the process;
		// a writer that cannot flush sends it buffered and maybe never.
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		ct.CrashTest()
	} else {
		writeError(w, http.StatusNotImplemented, governance.Say("store-does-not-support-crash-test"))
	}
}

// HandleDebug handles browser console debugging endpoint
// POST: Add console log to buffer
// GET: Retrieve all console logs from buffer
func (s *QNTXServer) HandleDebug(w http.ResponseWriter, r *http.Request) {
	// Only allow in dev mode
	if !s.isDevMode() {
		writeError(w, http.StatusForbidden, governance.Say("debug-endpoint-only-available-in-dev-mode"))
		return
	}

	switch r.Method {
	case http.MethodPost:
		// Limit request body size to 100KB to prevent DoS
		r.Body = http.MaxBytesReader(w, r.Body, 100*1024)

		var log ConsoleLog
		if err := readJSON(w, r, &log); err != nil {
			return
		}

		// Validate input
		if len(log.Message) > 10000 {
			writeError(w, http.StatusBadRequest, governance.Say("message-too-long-max-10000-characters"))
			return
		}
		if len(log.Stack) > 50000 {
			writeError(w, http.StatusBadRequest, governance.Say("stack-trace-too-long-max-50000-characters"))
			return
		}

		// Validate and sanitize level (always default to 'info' if empty or invalid)
		validLevels := map[string]bool{"error": true, "warn": true, "info": true, "debug": true}
		if log.Level == "" || !validLevels[log.Level] {
			log.Level = "info" // Sanitize to safe default
		}

		// Add to buffer
		if s.consoleBuffer != nil {
			s.consoleBuffer.Add(log)
		}

		w.WriteHeader(http.StatusNoContent)

	case http.MethodGet:
		logs := make([]ConsoleLog, 0)
		if s.consoleBuffer != nil {
			logs = s.consoleBuffer.GetAll()
		}

		respond(w, s.logger, http.StatusOK, logs)

	default:
		writeError(w, http.StatusMethodNotAllowed, governance.Say("method-not-allowed-2"))
	}
}
