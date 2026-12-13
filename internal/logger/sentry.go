package logger

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/getsentry/sentry-go"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// Sentry is where a node's logs go when the machine it runs on is not the one
// the operator is sitting at. It is a second sink, not a second logging API: the
// core below is teed onto the global logger exactly the way AddFileOutput tees
// a file, so every one of the call sites already writing through logger.Logger
// ships without being touched.
//
// Nothing is redacted here. A value on a log line is already in the console,
// the file and journald, so replacing it at one sink stops one reader and
// leaves the node describing itself falsely. Keep it off the line.

// SentryOptions is everything the node needs to know before it ships anything.
type SentryOptions struct {
	// DSN is the project logs are shipped to. Empty is the off switch: nothing
	// starts, and no other field here is read.
	DSN string

	// Environment separates one node's stream from another's inside the same
	// project — where it runs, not the build.
	Environment string

	// Release is the build. Set it from internal/version so an issue names the
	// commit it came out of instead of leaving that to be worked out later.
	Release string

	// ServerName is which node this is. Empty lets the SDK read the hostname.
	ServerName string

	// MinLevel is the lowest zap level that reaches Sentry. Everything below it
	// stays in the console and the log file.
	MinLevel zapcore.Level

	// Debug prints what the SDK itself is doing to stderr. It answers "did the
	// log leave" without guessing.
	Debug bool

	// FlushTimeout is how long the process waits for the batch to drain when it
	// ends. See FlushSentry.
	FlushTimeout time.Duration

	// TracesSampleRate is the share of spans that ship, 0 to 1. 0 leaves
	// tracing off entirely — the SDK drops every span before it is measured,
	// so a call site that starts one costs nothing when this is unset.
	TracesSampleRate float64

	// "QNTX can distribute error sentry projects because everything gets sent there anyways"
	// 「[Opus 5.5] Projects is the Sentry project of each source's errors (island, page, laye): source to DSN.」
	// 「[Opus 5.5] A source not in it goes to DSN.」
	Projects map[string]string

	// 「[Opus 5.5] PerDay is the most errors a Sentry project takes in a UTC day, by slug, over the node's own (issues.go).」
	PerDay map[string]int
}

var (
	sentryMu      sync.Mutex
	sentryRunning bool
	sentryFlushIn time.Duration
)

// AddSentryOutput starts the Sentry client and tees a Sentry core onto the
// global logger. Everything logged through logger.Logger from this point —
// Named children included — is shipped, so no call site changes.
//
// A DSN of "" returns nil without starting anything. That is the switch.
func AddSentryOutput(opt SentryOptions) error {
	if opt.DSN == "" {
		return nil
	}

	sentryMu.Lock()
	defer sentryMu.Unlock()
	if sentryRunning {
		return errors.New("AddSentryOutput called twice — the second client would replace the first and every entry would ship twice")
	}

	// "sacred-error should be the main owner of what we see as an error, the way an end user would experience it."
	// 「[Opus 5.5] The client is sacred-error's: it is the one that reports an error, as the」
	// 「[Opus 5.5] person met it, within this node's own budget a day. This logger ships log」
	// 「[Opus 5.5] lines on it and raises no issue of its own.」
	if err := errors.Report(errors.Reporting{
		// 「[Opus 5.5] What is sent is the node's to decide, against the month (server/errors_sentry.go);」
		// 「[Opus 5.5] a day of the month's whole budget is the most sacred-error lets through.」
		PerDay:      SentryPerMonth,
		DSN:         opt.DSN,
		Logs:        true,
		Environment: opt.Environment,
		Release:     opt.Release,
		ServerName:  opt.ServerName,
		Debug:       opt.Debug,
		// 「[Opus 5.5] A rate of 0 is tracing off.」
		TracesSampleRate: opt.TracesSampleRate,
		// 「[Opus 5.5] Every answer Sentry gives is read for a refusal of errors (sentry_refused.go).」
		HTTP:     refusalSeen{next: http.DefaultTransport, now: time.Now},
		Projects: opt.Projects,
	}); err != nil {
		return errors.Wrapf(err, "failed to start Sentry (environment=%q, release=%q, min_level=%s)",
			opt.Environment, opt.Release, opt.MinLevel)
	}

	SayPerDay(opt.PerDay)

	core := &sentryCore{
		LevelEnabler: opt.MinLevel,
		log:          sentry.NewLogger(context.Background()),
	}

	combined := zapcore.NewTee(Logger.Desugar().Core(), core)
	Logger = zap.New(combined).Sugar()

	sentryRunning = true
	sentryFlushIn = opt.FlushTimeout
	return nil
}

// FlushSentry waits for the batch to reach Sentry. The SDK buffers, so a
// process that exits without this drops whatever is still held — including the
// error that ended it, which is the one worth having.
//
// Safe to call when Sentry never started; it does nothing.
func FlushSentry() {
	sentryMu.Lock()
	defer sentryMu.Unlock()
	if !sentryRunning {
		return
	}
	errors.Flush(sentryFlushIn)
}

// SentryRunning reports whether logs are being shipped. The startup banner and
// the health endpoint use it so that "is this node observed" is answerable
// without reading config and guessing.
func SentryRunning() bool {
	sentryMu.Lock()
	defer sentryMu.Unlock()
	return sentryRunning
}

// sentryCore is a zapcore.Core that emits to Sentry. It holds no buffer of its
// own — the SDK batches — so Sync has nothing to do and FlushSentry is what
// drains it.
type sentryCore struct {
	zapcore.LevelEnabler
	log    sentry.Logger
	fields []zapcore.Field
}

func (c *sentryCore) With(fields []zapcore.Field) zapcore.Core {
	joined := make([]zapcore.Field, 0, len(c.fields)+len(fields))
	joined = append(joined, c.fields...)
	joined = append(joined, fields...)

	clone := *c
	clone.fields = joined
	return &clone
}

func (c *sentryCore) Check(ent zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(ent.Level) {
		return ce.AddCore(ent, c)
	}
	return ce
}

func (c *sentryCore) Write(ent zapcore.Entry, fields []zapcore.Field) error {
	attrs := c.attributes(ent, fields)

	entry := c.entryFor(ent.Level)
	// Keys in a sorted order, so two occurrences of the same log read the same
	// way in the UI rather than differing by map iteration.
	for _, key := range sortedKeys(attrs) {
		entry = attach(entry, key, attrs[key])
	}
	entry.Emit(ent.Message)

	return nil
}

// Sync is where zap asks a core to flush. Sentry's batch is drained on a timer
// and at exit by FlushSentry, and blocking every logger.Sync on a network
// round trip would make the console wait on the network.
func (c *sentryCore) Sync() error { return nil }

// attributes flattens the zap fields the same way the JSON encoder does, then
// ships them. The logger name and the caller are added because they are
// the two things a log line loses when it leaves the machine it was written on.
func (c *sentryCore) attributes(ent zapcore.Entry, fields []zapcore.Field) map[string]any {
	enc := zapcore.NewMapObjectEncoder()
	for _, field := range c.fields {
		field.AddTo(enc)
	}
	for _, field := range fields {
		field.AddTo(enc)
	}

	attrs := make(map[string]any, len(enc.Fields)+2)
	for key, value := range enc.Fields {
		attrs[key] = value
	}

	if ent.LoggerName != "" {
		attrs["logger"] = ent.LoggerName
	}
	if ent.Caller.Defined {
		attrs["caller"] = ent.Caller.TrimmedPath()
	}
	return attrs
}

// entryFor maps a zap level onto a Sentry one.
//
// Fatal is deliberately LFatal: sentry.Logger.Fatal ends the process on Emit,
// and a logging sink that exits would take the node down on a line zap was
// going to handle itself.
func (c *sentryCore) entryFor(level zapcore.Level) sentry.LogEntry {
	switch {
	case level <= zapcore.DebugLevel:
		return c.log.Debug()
	case level == zapcore.InfoLevel:
		return c.log.Info()
	case level == zapcore.WarnLevel:
		return c.log.Warn()
	case level == zapcore.ErrorLevel:
		return c.log.Error()
	default:
		return c.log.LFatal()
	}
}

// firstError finds the error a zap.Error field carries. The flattened map holds
// only its text; the error itself is what has a stack on it.
func firstError(sets ...[]zapcore.Field) error {
	for _, set := range sets {
		for _, field := range set {
			if field.Type != zapcore.ErrorType {
				continue
			}
			if err, ok := field.Interface.(error); ok {
				return err
			}
		}
	}
	return nil
}

func sentryLevel(level zapcore.Level) sentry.Level {
	switch {
	case level <= zapcore.DebugLevel:
		return sentry.LevelDebug
	case level == zapcore.InfoLevel:
		return sentry.LevelInfo
	case level == zapcore.WarnLevel:
		return sentry.LevelWarning
	case level == zapcore.ErrorLevel:
		return sentry.LevelError
	default:
		return sentry.LevelFatal
	}
}

func sortedKeys(attrs map[string]any) []string {
	keys := make([]string, 0, len(attrs))
	for key := range attrs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// attach puts one flattened field onto the entry as its own type, so a count
// stays a number and a duration stays comparable in the Sentry UI. Anything
// with no typed home is printed rather than dropped.
func attach(entry sentry.LogEntry, key string, value any) sentry.LogEntry {
	switch v := value.(type) {
	case string:
		return entry.String(key, v)
	case bool:
		return entry.Bool(key, v)
	case int:
		return entry.Int(key, v)
	case int8:
		return entry.Int64(key, int64(v))
	case int16:
		return entry.Int64(key, int64(v))
	case int32:
		return entry.Int64(key, int64(v))
	case int64:
		return entry.Int64(key, v)
	case uint:
		return entry.Int64(key, int64(v))
	case uint8:
		return entry.Int64(key, int64(v))
	case uint16:
		return entry.Int64(key, int64(v))
	case uint32:
		return entry.Int64(key, int64(v))
	case uint64:
		return entry.Int64(key, int64(v))
	case float32:
		return entry.Float64(key, float64(v))
	case float64:
		return entry.Float64(key, v)
	case []string:
		return entry.StringSlice(key, v)
	case time.Duration:
		// Milliseconds, named as such, because a bare int64 of nanoseconds is
		// unreadable next to every other duration in the UI.
		return entry.Int64(key+"_ms", v.Milliseconds())
	case time.Time:
		return entry.String(key, v.Format(time.RFC3339Nano))
	case error:
		return entry.String(key, v.Error())
	default:
		return entry.String(key, fmt.Sprint(v))
	}
}
