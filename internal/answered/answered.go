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
	"sync/atomic"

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
	where := saidNo(helpers)
	made := node.Make(errors.What{
		Severity: severity,
		Context:  errors.Context{Surface: surface},
		Title:    title,
		Why:      strings.Join(why, "\n"),
		Location: where,
	})
	Seen(made, where)
	return made
}

// "we own errors, not sentry"
// 「[Opus 5.5] keeper is what every Error an answer is made of is handed to: the node's」
// 「[Opus 5.5] own record of its errors. Nil keeps nothing.」
var keeper atomic.Pointer[func(made errors.Error, where string)]

// 「[Opus 5.5] KeepWith hands every Error from here on to keep; nil stops.」
func KeepWith(keep func(made errors.Error, where string)) {
	if keep == nil {
		keeper.Store(nil)
		return
	}
	keeper.Store(&keep)
}

// 「[Opus 5.5] Seen hands made to the keeper. where is the line of code that said no, when」
// 「[Opus 5.5] the Error's own location is a helper's.」
func Seen(made errors.Error, where string) {
	if keep := keeper.Load(); keep != nil {
		(*keep)(made, where)
	}
}

// 「[Opus 5.5] Where is the first function up the stack that is not in this package and not」
// 「[Opus 5.5] one of the named helpers.」
func Where(helpers ...string) string { return saidNo(helpers) }

func saidNo(helpers []string) string {
	pcs := make([]uintptr, 24)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(1, pcs)])
	for {
		frame, more := frames.Next()
		if frame.Function == "" {
			return ""
		}
		name := frame.Function[strings.LastIndexByte(frame.Function, '.')+1:]
		if !(strings.HasPrefix(frame.Function, here) && slices.Contains(own, name)) && !slices.Contains(helpers, name) {
			return fmt.Sprintf("%s:%d", frame.Function, frame.Line)
		}
		if !more {
			return ""
		}
	}
}

// 「[Opus 5.5] here is this package, and own are its functions an answer is made through:」
// 「[Opus 5.5] never where something said no.」
const here = "github.com/teranos/QNTX/internal/answered."

var own = []string{"saidNo", "Where", "With", "Seen"}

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
