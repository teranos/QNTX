package server

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/teranos/QNTX/internal/logger"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// writeJSON writes a JSON response with the given status code
func writeJSON(w http.ResponseWriter, status int, data any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		return errors.Wrap(err, "failed to encode JSON")
	}
	return nil
}

// respond writes a JSON response and records a body that never reached the
// client. By then the status is on the wire and the caller is gone, so there is
// nothing left to send and only somewhere to write it down.
func respond(w http.ResponseWriter, logger *zap.SugaredLogger, status int, data any) {
	if err := writeJSON(w, status, data); err != nil {
		logger.Errorw("Response body not delivered", "status", status, "error", err)
	}
}

// deliver writes a non-JSON response body, for the same reason respond exists:
// a body that does not arrive leaves no trace anywhere else.
func deliver(w http.ResponseWriter, logger *zap.SugaredLogger, body []byte, what string) {
	if _, err := w.Write(body); err != nil {
		logger.Errorw("Response body not delivered", "what", what, "bytes", len(body), "error", err)
	}
}

// writeError writes a JSON error response. The message becomes a typed error
// first so it travels the same path as every other failure — a free-form
// string crossing a boundary is what the axiom forbids.
func writeError(w http.ResponseWriter, status int, message string) {
	writeErrorBecause(w, status, message, "")
}

// "The error should never claim more than it can know"
// 「[Sonnet 5.5] writeErrorBecause is writeError with the reason the code held when it said no, kept」
// 「[Sonnet 5.5] as the Error's why. An empty because is no reason known, and no why is written.」
func writeErrorBecause(w http.ResponseWriter, status int, message, because string) {
	said := errors.New(message)
	if because != "" {
		said = errors.WithDetail(said, because)
	}
	// A refusal the caller is told is answered, not logged as the node failing;
	// a body that never reaches them is the node's.
	envelope := newErrorEnvelopeAs("", said, severityOf(status))
	sayAnswered(logger.Logger, envelope, "", said, status)
	sendEnvelope(w, logger.Logger, envelope, status)
}

// "and what get's sent to sentry or anything else , is the user experience of an error,"
// "something that makes it easy for us to see and fix, because the experience being bad is immediatly clear and why"
// 「[Opus 5.5] sayAnswered says what a person was answered with. Failed on the node's」
// 「[Opus 5.5] side, a 5xx other than 503, it is said as a failure. Every Error is counted in」
// 「[Opus 5.5] errors_kept, and what Sentry is sent is decided there (errors_sentry.go).」
func sayAnswered(log *zap.SugaredLogger, envelope ErrorEnvelope, surface string, err error, status int) {
	if status >= http.StatusInternalServerError && status != http.StatusServiceUnavailable {
		// 「[Opus 5.5] Counted in errors_kept, and Sentry is offered it from there (errors_sentry.go).」
		log.Infow("A request failed on the node's side", "error_id", envelope.ID, "surface", surface, "status", status, "error", err)
		return
	}
	log.Infow("A request was refused", "error_id", envelope.ID, "surface", surface, "status", status, "error", err)
}

// writeRichError writes a rich error response with details.
// It logs the full error internally and returns a structured response to clients.
// Use this for API errors where you want to provide context without exposing internals.
func writeRichError(w http.ResponseWriter, logger *zap.SugaredLogger, err error, statusCode int) {
	writeErrorEnvelope(w, logger, "", err, statusCode)
}

// writeErrorEnvelope is the one render path for a failure leaving over HTTP.
// `surface` names where it originated so the client can place it at the
// interaction rather than in a console.
func writeErrorEnvelope(w http.ResponseWriter, log *zap.SugaredLogger, surface string, err error, statusCode int) {
	envelope := newErrorEnvelopeAs(surface, err, severityOf(statusCode))
	sayAnswered(log, envelope, surface, err, statusCode)
	sendEnvelope(w, log, envelope, statusCode)
}

// 「[Opus 5.5] writeRefusal answers with a sigil's refusal as the Error it is.」
func writeRefusal(w http.ResponseWriter, sigilName string, refusal *protocol.Refusal, status int) {
	envelope := refusalEnvelope(sigilName, refusal, status)
	sayAnswered(logger.Logger, envelope, sigilName, errors.New(envelope.Error), status)
	sendEnvelope(w, logger.Logger, envelope, status)
}

// sendEnvelope puts a failure on the wire. The status is sent before the body,
// so a body that will not encode is only left to say.
func sendEnvelope(w http.ResponseWriter, logger *zap.SugaredLogger, envelope ErrorEnvelope, statusCode int) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-QNTX-Error-Id", envelope.ID)
	w.WriteHeader(statusCode)
	if err := json.NewEncoder(w).Encode(envelope); err != nil {
		logger.Errorw("Failed to encode error response",
			"error_id", envelope.ID, "status", statusCode, "error", err)
	}
}

// writeWrappedError wraps an error with context, logs it, and writes an appropriate response.
// This is the preferred method for handling errors in HTTP handlers.
func writeWrappedError(w http.ResponseWriter, logger *zap.SugaredLogger, err error, context string, statusCode int) {
	wrappedErr := errors.Wrap(err, context)
	writeRichError(w, logger, wrappedErr, statusCode)
}

// handleError determines the appropriate status code based on error type and writes the response.
// It checks for sentinel errors (ErrNotFound, ErrInvalidRequest, etc.) to determine status codes.
func handleError(w http.ResponseWriter, logger *zap.SugaredLogger, err error, context string) {
	wrappedErr := errors.Wrap(err, context)

	statusCode := http.StatusInternalServerError
	switch {
	case errors.IsNotFoundError(err):
		statusCode = http.StatusNotFound
	case errors.Is(err, errors.ErrInvalidRequest):
		statusCode = http.StatusBadRequest
	case errors.Is(err, errors.ErrUnauthorized):
		statusCode = http.StatusUnauthorized
	case errors.Is(err, errors.ErrForbidden):
		statusCode = http.StatusForbidden
	}

	writeRichError(w, logger, wrappedErr, statusCode)
}

// readJSON reads and decodes a JSON request body
func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid request body: %v", err))
		return errors.Wrap(err, "failed to decode JSON request body")
	}
	return nil
}

// requireMethod checks if the request method matches the expected method
func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method != method {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return false
	}
	return true
}

// requireMethods checks if the request method matches one of the expected methods
func requireMethods(w http.ResponseWriter, r *http.Request, methods ...string) bool {
	for _, method := range methods {
		if r.Method == method {
			return true
		}
	}
	writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
	return false
}

// Note: extractPathParts() moved to util.go
// Note: shortID() removed - we show full IDs, never truncate
