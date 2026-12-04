package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	answering "github.com/teranos/QNTX/internal/answered"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	errors "github.com/teranos/sacred-error"
)

// ErrorEnvelope is the one shape a failure takes on its way out of QNTX,
// whether it leaves over HTTP or over the websocket (ADR: tsot-roam ERROR.md).
//
// "sacred-error should be the main owner of what we see as an error, the way an end user would experience it."
// 「[Opus 5.5] On the wire it is the Error itself, as sacred-error writes it, so whoever」
// 「[Opus 5.5] is answered receives it whole. The members QNTX-Web reads today, error,」
// 「[Opus 5.5] details, hints, timestamp and surface, are written beside it until it」
// 「[Opus 5.5] receives the Error instead.」
type ErrorEnvelope struct {
	// ID is stable for the life of this failure, so the same error rendered
	// inline and in a log panel is keyed to one thing.
	ID string

	// Surface names where it originated. Without it an error is unactionable:
	// the renderer has nowhere to put it and the reader has nothing to look at.
	Surface string

	Error   string
	Details []string
	Hints   []string

	Timestamp int64

	// 「[Fable 5.2] made is the Error this envelope is the wire of: the person is answered」
	// 「[Fable 5.2] with its id, and it is what Sentry is told (sacred-error's Shown).」
	made errors.Error
}

// 「[Fable 5.2] node is this QNTX, as the layer that makes the Errors it answers with.」
var node = errors.From("qntx")

// newErrorEnvelope builds the envelope from a typed error, keeping whatever
// context the chain carries rather than flattening it to a sentence.
func newErrorEnvelope(surface string, err error) ErrorEnvelope {
	return newErrorEnvelopeAs(surface, err, errors.Err)
}

// 「[Opus 5.5] newErrorEnvelopeAs is newErrorEnvelope at the severity the answer is: a」
// 「[Opus 5.5] refusal is something a person is told, a failure is what went bad for them.」
func newErrorEnvelopeAs(surface string, err error, severity errors.Severity) ErrorEnvelope {
	details := errors.GetAllDetails(err)
	hints := errors.GetAllHints(err)
	why := append([]string{}, details...)
	for _, hint := range hints {
		why = append(why, "hint: "+hint)
	}
	made := node.Make(errors.What{
		Severity: severity,
		Context:  errors.Context{Surface: surfaceOrNode(surface)},
		Title:    err.Error(),
		Why:      strings.Join(why, "\n"),
	})
	answering.Seen(made, answering.Where(answeringHelpers...))
	return ErrorEnvelope{
		ID:        made.ID(),
		Surface:   surface,
		Error:     err.Error(),
		Details:   details,
		Hints:     hints,
		Timestamp: time.Now().Unix(),
		made:      made,
	}
}

// 「[Opus 5.5] answeringHelpers are the functions an answer is said through. The place that」
// 「[Opus 5.5] said no is the first one up the stack that is none of them.」
var answeringHelpers = []string{
	"newErrorEnvelope", "newErrorEnvelopeAs", "refusalEnvelope",
	"writeError", "writeRichError", "writeErrorEnvelope", "writeWrappedError", "writeRefusal", "handleError",
	"sendErrorToClient", "publishStatsFailure",
}

// 「[Fable 5.2] A failure with no surface named happened on this node, and is said so.」
func surfaceOrNode(surface string) string {
	if surface == "" {
		return "qntx"
	}
	return surface
}

// 「[Opus 5.5] severityOf is what a status says the answer was: a 4xx refused, a 5xx failed.」
func severityOf(status int) errors.Severity {
	if status >= http.StatusInternalServerError {
		return errors.Err
	}
	return errors.Warn
}

// 「[Opus 5.5] refusalEnvelope is a sigil's refusal as the Error it is: the kind of no is」
// 「[Opus 5.5] its code, a word of this node's; the param it names is its path; what it」
// 「[Opus 5.5] says is its title.」
func refusalEnvelope(sigilName string, refusal *protocol.Refusal, status int) ErrorEnvelope {
	what := errors.What{
		Severity: severityOf(status),
		Context:  errors.Context{Surface: surfaceOrNode(sigilName)},
		Title:    refusal.GetSays(),
	}
	if what.Title == "" {
		what.Title = sigilName + " refused: " + refusal.GetWhy()
	}
	if refusal.GetWhy() != "" {
		what.Code = errors.Code{Domain: "qntx", Reason: refusal.GetWhy()}
	}
	if refusal.GetParam() != "" {
		what.Path = errors.At("/" + refusal.GetParam())
	}
	made := node.Make(what)
	answering.Seen(made, answering.Where(answeringHelpers...))
	return ErrorEnvelope{
		ID:        made.ID(),
		Surface:   sigilName,
		Error:     made.Title(),
		Timestamp: time.Now().Unix(),
		made:      made,
	}
}

// "and what get's sent to sentry or anything else , is the user experience of an error,"
// "something that makes it easy for us to see and fix, because the experience being bad is immediatly clear and why"
// 「[Opus 5.5] seen is the envelope as sacred-error's Error: what the person was answered」
// 「[Opus 5.5] with, under the same id, is what is reported.」
func (e ErrorEnvelope) seen() errors.Error {
	return e.made
}

// 「[Opus 5.5] MarshalJSON writes the Error, and beside it what QNTX-Web reads today.」
func (e ErrorEnvelope) MarshalJSON() ([]byte, error) { return e.marshalWith(nil) }

// 「[Opus 5.5] marshalWith is the envelope with members of its own carrier, such as the」
// 「[Opus 5.5] socket's type. A member the Error already has is not written over.」
func (e ErrorEnvelope) marshalWith(carrier map[string]any) ([]byte, error) {
	made, err := json.Marshal(e.made)
	if err != nil {
		return nil, errors.Wrap(err, "the Error this envelope carries did not marshal")
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(made, &wire); err != nil {
		return nil, errors.Wrap(err, "the Error this envelope carries is not an object")
	}
	beside := map[string]any{"error": e.Error, "timestamp": e.Timestamp}
	if e.Surface != "" {
		beside["surface"] = e.Surface
	}
	if len(e.Details) > 0 {
		beside["details"] = e.Details
	}
	if len(e.Hints) > 0 {
		beside["hints"] = e.Hints
	}
	for name, value := range carrier {
		beside[name] = value
	}
	for name, value := range beside {
		if _, taken := wire[name]; taken {
			return nil, errors.Newf("%s is the Error's own member, and is not written over", name)
		}
		said, err := json.Marshal(value)
		if err != nil {
			return nil, errors.Wrapf(err, "%s did not marshal", name)
		}
		wire[name] = said
	}
	return json.Marshal(wire)
}
