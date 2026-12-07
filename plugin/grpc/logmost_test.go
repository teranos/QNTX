package grpc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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

// 「[Opus 5.5] Without the key the log appends as before, and a value that is not a size says why.」
func TestALogWithoutAMostIsSaid(t *testing.T) {
	SetPluginRecords(heldRecords{
		"plain": {Name: "plain", Config: map[string]string{}},
		"wrong": {Name: "wrong", Config: map[string]string{PluginLogMostKey: "lots"}},
	})
	t.Cleanup(func() { SetPluginRecords(recordsNotHanded{}) })

	if _, set, err := pluginLogMost("plain"); set || err != nil {
		t.Errorf("a record without log.most read as set %t, error %v", set, err)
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
