package server

// "we need to actually own it better, not depend on sentry,"
// "so what if that dsn is our own node, and it forwards?"
// "no, im saying, it sits next to it, as a 2nd dsn, and we still send to sentry if we cant send to the node"
// "a massive budget for QNTX which will keep everything"
//
// 「[Opus 5.5] ix/sentry is the node as a DSN. A project's errors arrive the way sacred-error」
// 「[Opus 5.5] and every Sentry SDK send them, an envelope to <dsn path>/api/<project>/envelope/,」
// 「[Opus 5.5] and each event is counted in errors_kept as an Error of its sender. The sender is」
// 「[Opus 5.5] the DSN's key: https://laye@<node>/ix/sentry/1 sends as laye.」

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/governance"
)

const (
	ixSentryPrefix = "/ix/sentry/"
	// 「[Opus 5.5] ixSentryMost is the most one request may carry, gzip or not, as it is read.」
	ixSentryMost = 1 << 20
	// 「[Opus 5.5] senderMost is the longest name a sender is kept under.」
	senderMost = 64
)

// 「[Opus 5.5] HandleIxSentry takes one envelope, or one event sent to the older store path.」
func (s *QNTXServer) HandleIxSentry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, governance.Say("ix-sentry-takes-a-post"))
		return
	}
	if s.errorsSeen == nil {
		writeError(w, http.StatusServiceUnavailable, governance.Say("this-node-keeps-no-errors-it-has"))
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, ixSentryPrefix)
	envelope := strings.HasSuffix(rest, "/envelope/") || strings.HasSuffix(rest, "/envelope")
	store := strings.HasSuffix(rest, "/store/") || strings.HasSuffix(rest, "/store")
	if !strings.HasPrefix(rest, "api/") || (!envelope && !store) {
		writeError(w, http.StatusNotFound, governance.Say("ix-sentry-takes-api-project-envelope-and", "ix-sentry-prefix", ixSentryPrefix))
		return
	}
	body, err := sentryBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var events [][]byte
	var dsn string
	if envelope {
		events, dsn, err = envelopeEvents(body)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		events = [][]byte{body}
	}
	// "I want errors centralised"
	// 「[Opus 5.5] A sender is kept under its name in lower case: am.toml can name it in no other,」
	// 「[Opus 5.5] since the config reader lowers every key of [sentry.projects], so a plugin the node」
	// 「[Opus 5.5] hands itself as cleanAPI is routed by the cleanapi line there.」
	sender := strings.ToLower(senderOf(r, dsn))
	if !senderNamed(sender) {
		writeError(w, http.StatusUnauthorized, governance.Say("ix-sentry-keeps-an-error-under-the", "sender-most", strconv.Itoa(senderMost), "sender", strconv.Quote(sender)))
		return
	}
	from := errors.From(sender)
	// 「[Opus 5.6] Each event is read before any is counted: a sender told no sends them again.」
	read := make([]sentEvent, len(events))
	passed := make([]passedOn, len(events))
	passes := false
	for i, raw := range events {
		event := &read[i]
		if err := json.Unmarshal(raw, event); err != nil {
			writeError(w, http.StatusBadRequest, governance.Say("an-event-of-is-not-json", "sender", sender, "error", err.Error()))
			return
		}
		if said, has := event.Extra[passedOnAs]; has {
			passes = true
			if !s.takesPassedOn() {
				writeError(w, http.StatusMisdirectedRequest, governance.Say("errors-are-kept-at", "node", s.errorsGoTo()))
				return
			}
			if err := json.Unmarshal(said, &passed[i]); err != nil {
				writeError(w, http.StatusBadRequest, governance.Say("an-event-of-is-not-json", "sender", sender, "error", err.Error()))
				return
			}
		}
	}
	// 「[Opus 5.6] A node that passes errors on lets go of them when told yes, so they are written by then.」
	if passes {
		if err := s.takePassedOn(r.Context(), read, passed, from, sender); err != nil {
			writeWrappedError(w, s.logger, err, governance.Say("the-errors-passed-on-were-not-written"), http.StatusServiceUnavailable)
			return
		}
		respond(w, s.logger, http.StatusOK, map[string]any{"taken": len(read)})
		return
	}
	var id string
	for _, event := range read {
		made, where := event.made(from, sender)
		s.errorsSeen.countBy(made, where, event.sender())
		id = event.EventID
	}
	respond(w, s.logger, http.StatusOK, map[string]any{"id": id})
}

// 「[Opus 5.5] sentryBody is the request's body, unzipped when it says gzip, and never past ixSentryMost.」
func sentryBody(r *http.Request) ([]byte, error) {
	var in io.Reader = http.MaxBytesReader(nil, r.Body, ixSentryMost)
	switch encoding := r.Header.Get("Content-Encoding"); encoding {
	case "", "identity":
	case "gzip":
		unzipped, err := gzip.NewReader(in)
		if err != nil {
			return nil, errors.Wrap(err, "the body says gzip and is not")
		}
		in = unzipped
	default:
		return nil, errors.Newf("ix/sentry reads a body as it is or gzip, and this one is %q", encoding)
	}
	body, err := io.ReadAll(io.LimitReader(in, ixSentryMost+1))
	if err != nil {
		return nil, errors.Wrap(err, "the body was not read")
	}
	if len(body) > ixSentryMost {
		return nil, errors.Newf("the body is past %d bytes", ixSentryMost)
	}
	return body, nil
}

// 「[Opus 5.5] envelopeEvents reads an envelope: a header line, then items, each a header line」
// 「[Opus 5.5] and a payload of its length or to the end of its line. It answers the events, and」
// 「[Opus 5.5] the DSN the header names. What is not an event is not an error, and is skipped.」
func envelopeEvents(body []byte) ([][]byte, string, error) {
	reader := bufio.NewReader(bytes.NewReader(body))
	headerLine, err := readLine(reader)
	if err != nil {
		return nil, "", errors.Wrap(err, "the envelope has no header")
	}
	var header struct {
		DSN string `json:"dsn"`
	}
	if err := json.Unmarshal(headerLine, &header); err != nil {
		return nil, "", errors.Wrap(err, "the envelope's header is not JSON")
	}
	var events [][]byte
	for {
		itemLine, err := readLine(reader)
		if err == io.EOF {
			return events, header.DSN, nil
		}
		if err != nil {
			return nil, "", errors.Wrap(err, "an item header was not read")
		}
		if len(bytes.TrimSpace(itemLine)) == 0 {
			continue
		}
		var item struct {
			Type   string `json:"type"`
			Length *int   `json:"length"`
		}
		if err := json.Unmarshal(itemLine, &item); err != nil {
			return nil, "", errors.Wrap(err, "an item header is not JSON")
		}
		var payload []byte
		if item.Length != nil {
			if *item.Length < 0 || *item.Length > ixSentryMost {
				return nil, "", errors.Newf("an item says it is %d bytes long", *item.Length)
			}
			payload = make([]byte, *item.Length)
			if _, err := io.ReadFull(reader, payload); err != nil {
				return nil, "", errors.Wrapf(err, "an item of %d bytes ended early", *item.Length)
			}
			if next, err := reader.Peek(1); err == nil && next[0] == '\n' {
				_, _ = reader.ReadByte()
			}
		} else {
			payload, err = readLine(reader)
			if err != nil && err != io.EOF {
				return nil, "", errors.Wrap(err, "an item was not read")
			}
		}
		if item.Type == "event" {
			events = append(events, payload)
		}
	}
}

// 「[Opus 5.5] readLine is one line without its newline; the last line may have none.」
func readLine(reader *bufio.Reader) ([]byte, error) {
	line, err := reader.ReadBytes('\n')
	if err == io.EOF && len(line) > 0 {
		return line, nil
	}
	return bytes.TrimSuffix(line, []byte("\n")), err
}

// 「[Opus 5.5] senderOf is the DSN's key: in X-Sentry-Auth, in the query, or in the DSN the」
// 「[Opus 5.5] envelope's header names, the first that has one.」
func senderOf(r *http.Request, dsn string) string {
	for _, part := range strings.Split(strings.TrimPrefix(r.Header.Get("X-Sentry-Auth"), "Sentry "), ",") {
		if name, value, has := strings.Cut(strings.TrimSpace(part), "="); has && name == "sentry_key" && value != "" {
			return value
		}
	}
	if key := r.URL.Query().Get("sentry_key"); key != "" {
		return key
	}
	if parsed, err := url.Parse(dsn); err == nil && parsed.User != nil {
		return parsed.User.Username()
	}
	return ""
}

func senderNamed(sender string) bool {
	if sender == "" || len(sender) > senderMost {
		return false
	}
	for _, c := range sender {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// 「[Opus 5.5] sentEvent is what of a Sentry event is read: what sacred-error's Shown puts」
// 「[Opus 5.5] there, and what any other SDK says of the same failure.」
type sentEvent struct {
	EventID     string                     `json:"event_id"`
	Level       string                     `json:"level"`
	Platform    string                     `json:"platform"`
	Transaction string                     `json:"transaction"`
	Message     json.RawMessage            `json:"message"`
	Logentry    *sentMessage               `json:"logentry"`
	Exception   json.RawMessage            `json:"exception"`
	Tags        json.RawMessage            `json:"tags"`
	Contexts    map[string]json.RawMessage `json:"contexts"`
	Extra       map[string]json.RawMessage `json:"extra"`
	// 「[Claude] What the sender says of itself on everything it sends: kept, and told to Sentry in」
	// 「[Claude] place of the node's own. Before, laye's errors reached Sentry as the node's production.」
	Environment string `json:"environment"`
	Release     string `json:"release"`
	ServerName  string `json:"server_name"`
}

// 「[Claude] sender is what the event's sender says of itself.」
func (e sentEvent) sender() errors.Sender {
	return errors.Sender{Environment: e.Environment, Release: e.Release, ServerName: e.ServerName}
}

// 「[Opus 5.5] sentWhole is where sacred-error's TypeScript and Rust put the Error itself: in」
// 「[Opus 5.5] contexts and in extra under this name.」
const sentWhole = "sacred_error"

// 「[Opus 5.5] namedNoLine is the location of an Error whose sender named none.」
const namedNoLine = "the sender named no line of code"

type sentMessage struct {
	Message   string `json:"message"`
	Formatted string `json:"formatted"`
}

type sentException struct {
	Type       string `json:"type"`
	Value      string `json:"value"`
	Stacktrace *struct {
		Frames []sentFrame `json:"frames"`
	} `json:"stacktrace"`
}

type sentFrame struct {
	Function string `json:"function"`
	Module   string `json:"module"`
	Filename string `json:"filename"`
	AbsPath  string `json:"abs_path"`
	Lineno   int    `json:"lineno"`
	InApp    *bool  `json:"in_app"`
}

// 「[Opus 5.5] sentShown is the context sacred-error's Shown sends: the Error as a person saw it.」
type sentShown struct {
	Title   string   `json:"title"`
	Why     string   `json:"why"`
	Trace   []string `json:"trace"`
	Surface string   `json:"surface"`
	Region  string   `json:"region"`
	Raw     string   `json:"raw"`
}

// 「[Opus 5.5] made is the event as an Error of its sender, and the line of code that made it.」
func (e sentEvent) made(from *errors.Origin, sender string) (errors.Error, string) {
	// 「[Opus 5.5] An Error sent whole is kept as its maker made it: the node never makes it again.」
	for _, whole := range []json.RawMessage{e.Contexts[sentWhole], e.Extra[sentWhole]} {
		var sent errors.Error
		if len(whole) > 0 && json.Unmarshal(whole, &sent) == nil && sent.ID() != "" {
			// 「[Opus 5.6] One kept with no line has none here either, so an error sent here and one passed on」
			// 「[Opus 5.6] by the node it was sent to are one row.」
			if sent.Location() == namedNoLine {
				return sent, ""
			}
			return sent, sent.Location()
		}
	}
	var shown sentShown
	if raw, has := e.Contexts["shown"]; has {
		_ = json.Unmarshal(raw, &shown)
	}
	tags := e.tags()
	exceptions := e.exceptions()
	var last *sentException
	if len(exceptions) > 0 {
		last = &exceptions[len(exceptions)-1]
	}

	title := shown.Title
	if title == "" {
		title = e.message()
	}
	if title == "" && last != nil {
		title = strings.TrimSpace(strings.TrimSuffix(last.Type+": "+last.Value, ": "))
	}
	if title == "" {
		title = "an event that says nothing of itself"
	}
	why := shown.Why
	if why == "" && last != nil && last.Value != title {
		why = last.Value
	}
	surface := firstOf(shown.Surface, tags["surface"], e.Transaction, e.Platform, sender)
	where := tags["caller"]
	if where == "" && last != nil {
		where = last.where()
	}
	// 「[Opus 5.5] An event that names no line keeps none: Make would otherwise write this file's own line.」
	location := firstOf(where, namedNoLine)
	return from.Make(errors.What{
		Severity: severityOfLevel(e.Level),
		Context:  errors.Context{Surface: surface, Region: firstOf(shown.Region, tags["region"])},
		Title:    title,
		Why:      why,
		Raw:      shown.Raw,
		Location: location,
	}), where
}

func (e sentEvent) message() string {
	var said string
	if json.Unmarshal(e.Message, &said) == nil && said != "" {
		return said
	}
	var structured sentMessage
	if json.Unmarshal(e.Message, &structured) == nil {
		if said = firstOf(structured.Formatted, structured.Message); said != "" {
			return said
		}
	}
	if e.Logentry != nil {
		return firstOf(e.Logentry.Formatted, e.Logentry.Message)
	}
	return ""
}

// 「[Opus 5.5] exceptions reads both shapes the protocol has had: {"values": [...]} and a bare list.」
func (e sentEvent) exceptions() []sentException {
	var wrapped struct {
		Values []sentException `json:"values"`
	}
	if json.Unmarshal(e.Exception, &wrapped) == nil && len(wrapped.Values) > 0 {
		return wrapped.Values
	}
	var bare []sentException
	_ = json.Unmarshal(e.Exception, &bare)
	return bare
}

// 「[Opus 5.5] tags reads both shapes the protocol has: an object, and a list of pairs.」
func (e sentEvent) tags() map[string]string {
	tags := map[string]string{}
	if json.Unmarshal(e.Tags, &tags) == nil {
		return tags
	}
	var pairs [][2]string
	if json.Unmarshal(e.Tags, &pairs) == nil {
		for _, pair := range pairs {
			tags[pair[0]] = pair[1]
		}
	}
	return tags
}

// 「[Opus 5.5] where is the innermost frame of the sender's own code, as file:line function.」
func (x sentException) where() string {
	if x.Stacktrace == nil {
		return ""
	}
	frames := x.Stacktrace.Frames
	for i := len(frames) - 1; i >= 0; i-- {
		if frames[i].InApp == nil || *frames[i].InApp {
			return frames[i].said()
		}
	}
	if len(frames) > 0 {
		return frames[len(frames)-1].said()
	}
	return ""
}

func (f sentFrame) said() string {
	file := firstOf(f.Filename, f.AbsPath, f.Module)
	if f.Lineno > 0 {
		file += ":" + strconv.Itoa(f.Lineno)
	}
	return strings.TrimSpace(file + " " + f.Function)
}

// 「[Opus 5.5] severityOfLevel is sacred-error's sentryLevel read back: fatal is panic, warning」
// 「[Opus 5.5] is warn, info and debug are info, and error or no level is error.」
func severityOfLevel(level string) errors.Severity {
	switch level {
	case "fatal":
		return errors.Panic
	case "warning":
		return errors.Warn
	case "info", "debug", "log":
		return errors.Info
	}
	return errors.Err
}

func firstOf(said ...string) string {
	for _, one := range said {
		if one != "" {
			return one
		}
	}
	return ""
}
