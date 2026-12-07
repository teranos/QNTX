package grpc

import (
	"io"
	"os"
	"strings"

	"github.com/dustin/go-humanize"
	"github.com/teranos/QNTX/internal/logger"
	errors "github.com/teranos/sacred-error"
)

// "it seems like this isnt managed well"
// "We could say switchai-py get's at most 399MB on Q"
// "So we keep some amount, but we are ok with only having 399MB"

// 「[Opus 5.5] PluginLogMostKey is the key of a plugin's record that says how much its own」
// 「[Opus 5.5] log may hold, as "399MB". QNTX's, like yield: the plugin does not validate it.」
const PluginLogMostKey = "log.most"

// 「[Opus 5.5] pluginLogFile is a plugin's own log file.」
type pluginLogFile interface {
	io.Writer
	io.StringWriter
	Close() error
	Name() string
}

// 「[Opus 5.5] openPluginLog opens the log of the plugin called name at path. A record that」
// 「[Opus 5.5] says log.most holds it and its .1 to that; one that does not, or that could」
// 「[Opus 5.5] not be read, appends without end, and why is returned beside the file.」
func openPluginLog(name, path string) (pluginLogFile, error, error) {
	most, set, why := pluginLogMost(name)
	if set {
		bounded, err := logger.OpenBounded(path, most)
		return bounded, err, nil
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return nil, errors.Wrapf(err, "%s did not open", path), why
	}
	return file, nil, why
}

// 「[Opus 5.5] pluginLogMost is the bytes the record of the plugin called name lets its log」
// 「[Opus 5.5] hold. Not set is a record without the key, or why it is not read.」
func pluginLogMost(name string) (int64, bool, error) {
	record, found, err := pluginRecord(name)
	if err != nil {
		return 0, false, errors.Wrapf(err, "plugin %s's log is not held to a size", name)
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
		return 0, false, errors.Wrapf(err, "plugin %s's log is not held to a size: its record's %s is %q", name, PluginLogMostKey, raw)
	}
	return int64(most), true, nil
}

// 「[Opus 5.5] IsLogMost is whether raw reads as a size log.most can hold a log to.」
func IsLogMost(raw string) bool {
	most, err := humanize.ParseBytes(strings.TrimSpace(raw))
	return err == nil && most >= 2
}
