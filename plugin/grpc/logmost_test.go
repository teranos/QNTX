package grpc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/teranos/QNTX/internal/logger"
)

// 「[Opus 5.5] A record that says log.most holds the plugin's log and its .1 to it.」
func TestARecordsLogMostHoldsThePluginsLog(t *testing.T) {
	SetPluginRecords(heldRecords{"switchai-py": {Name: "switchai-py", Config: map[string]string{PluginLogMostKey: "399MB"}}})
	t.Cleanup(func() { SetPluginRecords(recordsNotHanded{}) })

	most, set, err := pluginLogMost("switchai-py")
	if err != nil || !set || most != 399_000_000 {
		t.Fatalf("log.most 399MB read as %d, set %t, error %v; want 399000000", most, set, err)
	}

	SetPluginRecords(heldRecords{"p": {Name: "p", Config: map[string]string{PluginLogMostKey: "1kB"}}})
	path := filepath.Join(t.TempDir(), "p.log")
	file, err, why := openPluginLog("p", path)
	if err != nil || why != nil {
		t.Fatalf("opening the log failed: %v, %v", err, why)
	}
	for range 100 {
		if _, err := file.WriteString(strings.Repeat("y", 30) + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, p := range []string{path, path + ".1"} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		total += info.Size()
	}
	if total > 1000 {
		t.Errorf("the log and its .1 hold %d bytes, want at most 1000", total)
	}
}

// "you could even say, set 399 on all plugins by default, as a standard setting"
// 「[Opus 5.5] Without the key the log is held to the standard, and a value that is not a size says why.」
func TestALogWithoutAMostIsHeldToTheStandard(t *testing.T) {
	SetPluginRecords(heldRecords{
		"plain": {Name: "plain", Config: map[string]string{}},
		"wrong": {Name: "wrong", Config: map[string]string{PluginLogMostKey: "lots"}},
	})
	t.Cleanup(func() { SetPluginRecords(recordsNotHanded{}) })

	if _, set, err := pluginLogMost("plain"); set || err != nil {
		t.Errorf("a record without log.most read as set %t, error %v", set, err)
	}
	plain, err, why := openPluginLog("plain", filepath.Join(t.TempDir(), "plain.log"))
	if err != nil || why != nil {
		t.Fatalf("opening the log failed: %v, %v", err, why)
	}
	defer plain.Close()
	if _, bounded := plain.(*logger.BoundedFile); !bounded {
		t.Errorf("a log without log.most is %T, want one held to the standard", plain)
	}
	file, err, why := openPluginLog("wrong", filepath.Join(t.TempDir(), "wrong.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if why == nil || !strings.Contains(why.Error(), `"lots"`) {
		t.Errorf("a log.most that is not a size said %v", why)
	}
}

// 「[Opus 5.5] A log.most no log can be held to, as 8EiB, is not a size: the log is held to the standard.」
func TestALogMostPastWhatALogCanHoldIsNotASize(t *testing.T) {
	for _, raw := range []string{"8EiB", "16EiB", "1B"} {
		if IsLogMost(raw) {
			t.Errorf("log.most %q taken as a size", raw)
		}
	}
	SetPluginRecords(heldRecords{"huge": {Name: "huge", Config: map[string]string{PluginLogMostKey: "8EiB"}}})
	t.Cleanup(func() { SetPluginRecords(recordsNotHanded{}) })
	file, err, why := openPluginLog("huge", filepath.Join(t.TempDir(), "huge.log"))
	if err != nil {
		t.Fatalf("a log.most of 8EiB left the plugin without a log: %v", err)
	}
	defer file.Close()
	if why == nil {
		t.Error("a log.most of 8EiB said nothing")
	}
}
