// 「[Opus 5.5] Package answered makes the Error of an answer that says no, for the」
// 「[Opus 5.5] packages the server package imports and so cannot ask itself.」
package answered

import (
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"slices"
	"strings"

	errors "github.com/teranos/sacred-error"
)

var node = errors.From("qntx")

// 「[Opus 5.5] With is the Error of err, answered with status on surface. Its location is the」
// 「[Opus 5.5] first function up the stack that is not one of the named helpers: the place」
// 「[Opus 5.5] that said no, and not the helper it said it through.」
func With(surface string, err error, status int, helpers ...string) errors.Error {
	why := append([]string{}, errors.GetAllDetails(err)...)
	for _, hint := range errors.GetAllHints(err) {
		why = append(why, "hint: "+hint)
	}
	title := err.Error()
	if title == "" {
		title = http.StatusText(status)
	}
	severity := errors.Warn
	if status >= http.StatusInternalServerError {
		severity = errors.Err
	}
	return node.Make(errors.What{
		Severity: severity,
		Context:  errors.Context{Surface: surface},
		Title:    title,
		Why:      strings.Join(why, "\n"),
		Location: saidNo(helpers),
	})
}

func saidNo(helpers []string) string {
	pcs := make([]uintptr, 16)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)])
	for {
		frame, more := frames.Next()
		if frame.Function == "" {
			return ""
		}
		name := frame.Function[strings.LastIndexByte(frame.Function, '.')+1:]
		if !slices.Contains(helpers, name) {
			return fmt.Sprintf("%s:%d", frame.Function, frame.Line)
		}
		if !more {
			return ""
		}
	}
}

// 「[Opus 5.5] Body is the Error on the wire, and beside it error, the sentence a reader of」
// 「[Opus 5.5] the answer before it reads.」
func Body(made errors.Error, said string) ([]byte, error) {
	written, err := json.Marshal(made)
	if err != nil {
		return nil, errors.Wrap(err, "the Error of an answer did not marshal")
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(written, &wire); err != nil {
		return nil, errors.Wrap(err, "the Error of an answer is not an object")
	}
	sentence, err := json.Marshal(said)
	if err != nil {
		return nil, errors.Wrap(err, "the sentence of an answer did not marshal")
	}
	wire["error"] = sentence
	return json.Marshal(wire)
}
