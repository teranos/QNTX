package server

import (
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// ErrorEnvelope is the one shape a failure takes on its way out of QNTX,
// whether it leaves over HTTP or over the websocket (ADR: tsot-roam ERROR.md).
type ErrorEnvelope struct {
	// ID is stable for the life of this failure, so the same error rendered
	// inline and in a log panel is keyed to one thing.
	ID string `json:"id"`

	// Surface names where it originated. Without it an error is unactionable:
	// the renderer has nowhere to put it and the reader has nothing to look at.
	Surface string `json:"surface,omitempty"`

	Error   string   `json:"error"`
	Details []string `json:"details,omitempty"`
	Hints   []string `json:"hints,omitempty"`

	Timestamp int64 `json:"timestamp"`

	// 「[Fable 5.2] made is the Error this envelope is the wire of: the person is answered」
	// 「[Fable 5.2] with its id, and it is what Sentry is told (sacred-error's Shown).」
	made errors.Error
}

// 「[Fable 5.2] node is this QNTX, as the layer that makes the Errors it answers with.」
var node = errors.From("qntx")

// newErrorEnvelope builds the envelope from a typed error, keeping whatever
// context the chain carries rather than flattening it to a sentence.
func newErrorEnvelope(surface string, err error) ErrorEnvelope {
	details := errors.GetAllDetails(err)
	hints := errors.GetAllHints(err)
	why := append([]string{}, details...)
	for _, hint := range hints {
		why = append(why, "hint: "+hint)
	}
	where := surface
	if where == "" {
		// 「[Fable 5.2] A failure with no surface named happened on this node, and is said so.」
		where = "qntx"
	}
	made := node.Make(errors.What{
		Severity: errors.Err,
		Context:  errors.Context{Surface: where},
		Title:    err.Error(),
		Why:      strings.Join(why, "\n"),
	})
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

// "and what get's sent to sentry or anything else , is the user experience of an error,"
// "something that makes it easy for us to see and fix, because the experience being bad is immediatly clear and why"
// 「[Opus 5.5] seen is the envelope as sacred-error's Error: what the person was answered」
// 「[Opus 5.5] with, under the same id, is what is reported. The wire becomes this value」
// 「[Opus 5.5] itself once QNTX-Web reads it.」
func (e ErrorEnvelope) seen() errors.Error {
	return e.made
}
