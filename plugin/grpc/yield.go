package grpc

import (
	"strconv"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// "so some plugins, or maybe even all, are more like workoalds we treat somewhat equally,"
// "so its like a deprioritised plugin, they will run, but they will get out of the way more than they want to be active,"
// "so its a way to utlize unused compute if you will."
//
// 「[Opus 5.5] A plugin whose record says yield = true runs on what the machine has spare: the」
// 「[Opus 5.5] node starts it at the lowest priority for the CPU and the disk. One a job of Pulse's」
// 「[Opus 5.5] needs runs only for that job, and stops when the machine says it is overloaded」
// 「[Opus 5.5] (pulse/async/plugins.go). Its record is not written either way.」

// PluginYieldKey is the key of a plugin's record that says it yields. QNTX's,
// like namespace and the build keys: the plugin does not validate it.
const PluginYieldKey = "yield"

// Yields is whether the record of the plugin called name says it yields.
func Yields(name string) bool {
	record, found, err := pluginRecord(name)
	if err != nil || !found {
		return false
	}
	yields, err := strconv.ParseBool(strings.TrimSpace(record.Config[PluginYieldKey]))
	return err == nil && yields
}

// 「[Opus 5.5] comesUpWithin is how long a plugin is given to answer after it was launched. One that」
// 「[Opus 5.5] yields reads its libraries from the disk after everyone else: on 2026-12-19 gaze was」
// 「[Opus 5.5] given up on twice on k after 5 s, and came up there in 0.3 s once they were read.」
func comesUpWithin(yields bool) time.Duration {
	if yields {
		return time.Minute
	}
	return 5 * time.Second
}

// GiveWay puts every running plugin that yields at the lowest priority again,
// so threads it started since are at it too. It names each it could not.
func (m *PluginManager) GiveWay() map[string]error {
	m.mu.RLock()
	pids := map[string]int{}
	for name, p := range m.plugins {
		if launched, ok := p.proc.(*launchedPlugin); ok && launched.cmd.Process != nil && Yields(name) {
			pids[name] = launched.cmd.Process.Pid
		}
	}
	m.mu.RUnlock()
	failed := map[string]error{}
	for name, pid := range pids {
		if err := giveWay(pid); err != nil {
			failed[name] = err
		}
	}
	return failed
}

// 「[Opus 5.5] StartedByPulse says which plugins Pulse starts for its jobs, so the manager starts」
// 「[Opus 5.5] none of them with the node, nor for a new build.」
func (m *PluginManager) StartedByPulse(is func(name string) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.startedByPulse = is
}

// 「[Opus 5.5] PulseStarts is whether Pulse starts the plugin called name.」
func (m *PluginManager) PulseStarts(name string) bool {
	m.mu.RLock()
	is := m.startedByPulse
	m.mu.RUnlock()
	return is != nil && is(name)
}

// 「[Opus 5.5] MostMemory is the most memory the running plugin held at once, in bytes; 0 where the」
// 「[Opus 5.5] system does not say it, or the node did not launch it.」
func (m *PluginManager) MostMemory(name string) (int64, error) {
	m.mu.RLock()
	p, loaded := m.plugins[name]
	m.mu.RUnlock()
	if !loaded {
		return 0, errors.Newf("plugin %s is not loaded, so what memory it took is not known", name)
	}
	launched, ok := p.proc.(*launchedPlugin)
	if !ok || launched.cmd.Process == nil {
		return 0, nil
	}
	return mostMemory(launched.cmd.Process.Pid)
}
