package grpc

import (
	"io"
	"math"
	"strings"

	"github.com/dustin/go-humanize"
	"github.com/teranos/QNTX/internal/logger"
	errors "github.com/teranos/sacred-error"
)

// "it seems like this isnt managed well"
// "We could say switchai-py get's at most 399MB on Q"
// "So we keep some amount, but we are ok with only having 399MB"
// "you could even say, set 399 on all plugins by default, as a standard setting"

// 「[Opus 5.5] PluginLogMostKey is the key of a plugin's record that says how much its own」
// 「[Opus 5.5] log may hold, as "399MB". QNTX's, like yield: the plugin does not validate it.」
const PluginLogMostKey = "log.most"

// 「[Opus 5.5] PluginLogMostStandard is what a plugin's log holds when its record does not say.」
const PluginLogMostStandard = 399_000_000

// 「[Opus 5.5] pluginLogFile is a plugin's own log file.」
type pluginLogFile interface {
	io.Writer
	io.StringWriter
	Close() error
	Name() string
}

// 「[Opus 5.5] openPluginLog opens the log of the plugin called name at path, held with its」
// 「[Opus 5.5] .1 to what the record's log.most says, or to the standard. A log.most that」
// 「[Opus 5.5] could not be read holds it to the standard, and why is returned beside the file.」
func openPluginLog(name, path string) (pluginLogFile, error, error) {
	most, set, why := pluginLogMost(name)
	if !set {
		most = PluginLogMostStandard
	}
	bounded, err := logger.OpenBounded(path, most)
	if err != nil {
		return nil, err, why
	}
	if unheld := bounded.HoldOne(); unheld != nil {
		if why == nil {
			return bounded, nil, unheld
		}
		return bounded, nil, errors.WithSecondaryError(why, unheld)
	}
	return bounded, nil, why
}

// 「[Opus 5.5] pluginLogMost is the bytes the record of the plugin called name lets its log」
// 「[Opus 5.5] hold. Not set is a record without the key, or why it is not read.」
func pluginLogMost(name string) (int64, bool, error) {
	record, found, err := pluginRecord(name)
	if err != nil {
		return 0, false, errors.Wrapf(err, "plugin %s's log is held to the standard: its record was not read", name)
	}
	if !found {
		return 0, false, nil
	}
	raw, named := record.Config[PluginLogMostKey]
	if !named || strings.TrimSpace(raw) == "" {
		return 0, false, nil
	}
	most, err := humanize.ParseBytes(strings.TrimSpace(raw))
	if err != nil {
		return 0, false, errors.Wrapf(err, "plugin %s's log is held to the standard: its record's %s is %q", name, PluginLogMostKey, raw)
	}
	if !holdable(most) {
		return 0, false, errors.Newf("plugin %s's log is held to the standard: its record's %s is %q, no size a log can be held to", name, PluginLogMostKey, raw)
	}
	return int64(most), true, nil
}

// 「[Opus 5.5] IsLogMost is whether raw reads as a size log.most can hold a log to.」
func IsLogMost(raw string) bool {
	most, err := humanize.ParseBytes(strings.TrimSpace(raw))
	return err == nil && holdable(most)
}

// 「[Opus 5.5] holdable is whether a log can be held to most bytes: two or more, as an int64.」
func holdable(most uint64) bool {
	return most >= 2 && most <= math.MaxInt64
}
