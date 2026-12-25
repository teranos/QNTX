package server

// "like Pulse isnt really plugi start/stop aware"
// "right, so it should jus tbe one loop. and Pulse as the resource aware owner right?"
//
// 「[Opus 5.5] What Pulse starts and stops a plugin with (pulse/async/plugins.go). It is started only」
// 「[Opus 5.5] when the machine has more memory available than it needs, and neither is worked out」
// 「[Opus 5.5] here: the machine's mycelia says what is available, and what the plugin needs is what」
// 「[Opus 5.5] it took the last time. One that gave way for memory needs more than was available when」
// 「[Opus 5.5] it started.」

import (
	"context"
	"fmt"
	"runtime"
	"runtime/debug"
	"sync"
	"time"

	"github.com/teranos/QNTX/internal/measure"
	plugingrpc "github.com/teranos/QNTX/plugin/grpc"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

const (
	// 「[Opus 5.5] A PLUGIN_NEEDS line's predicate is the plugin's name, and bytes what it needs.」
	pluginNeedsSubject = "PLUGIN_NEEDS"
	// 「[Opus 5.5] What a plugin took is kept in steps of this, so a line is written only when it moved.」
	pluginNeedsStep = 256 << 20
	// 「[Opus 5.5] How long a plugin's stop is given: its job's context has ended by then.」
	pluginStopWithin = 30 * time.Second
)

// 「[Opus 5.5] keepsNeeds is where what a plugin needs is read and written: the node's records.」
type keepsNeeds interface {
	PluginNeeds(name string) (int64, error)
	SetPluginNeeds(actor, name string, bytes int64, why string) error
}

// 「[Opus 5.5] pulsePlugins starts and stops plugins for Pulse.」
type pulsePlugins struct {
	s       *QNTXServer
	machine string
	says    func(machine string) (machineSaid, error)
	needs   keepsNeeds
	logger  *zap.SugaredLogger

	mu        sync.Mutex
	unread    string           // 「[Opus 5.6] why what the machine says was not read, as it was said last」
	known     map[string]int64 // 「[Opus 5.5] what each needs, in bytes; 0 where no run told」
	available map[string]int64 // 「[Opus 5.5] what was available as each was started」
}

// 「[Opus 5.5] pulseStarts is whether the plugin called name is started by Pulse, for its jobs, and」
// 「[Opus 5.5] so by nothing else: not with the node, not by a new build, not on being enabled.」
func (s *QNTXServer) pulseStarts(name string) bool {
	return name != "" && s.deps.cfg.Files.ReadWith == name && plugingrpc.Yields(name)
}

// 「[Opus 5.5] pulseRunsPlugins has Pulse start and stop what its jobs need. A node whose config names」
// 「[Opus 5.5] no etcd reads no machine: its plugin still runs only for its jobs.」
func (s *QNTXServer) pulseRunsPlugins(says func(machine string) (machineSaid, error)) {
	if s.deps.cfg.Etcd.Endpoint == "" {
		says = func(string) (machineSaid, error) { return machineSaid{}, nil }
	}
	plugins := &pulsePlugins{s: s, machine: machineName(), says: says, needs: s.nodeRecords(), logger: s.logger,
		known: map[string]int64{}, available: map[string]int64{}}
	s.daemon.RunPlugins(plugins, plugins.overloaded)
	if pm, err := s.getPluginManager(); err == nil {
		pm.StartedByPulse(s.pulseStarts)
	}
}

// 「[Opus 5.5] saysNow is what the machine says; nothing where that was not read.」
// 「[Opus 5.6] Which is said here, once, as machineHoldsJobs does: what this look could not read, the」
// 「[Opus 5.6] next one of machineHoldsJobs may read, and then nobody said it.」
func (p *pulsePlugins) saysNow() machineSaid {
	said, err := p.says(p.machine)
	unread := ""
	if err != nil {
		said, unread = machineSaid{}, err.Error()
	}
	p.mu.Lock()
	changed := unread != p.unread
	p.unread = unread
	p.mu.Unlock()
	if err != nil && changed {
		p.logger.Errorw("What the machine says was not read, so Pulse runs plugins without it", "machine", p.machine, "error", err)
	}
	return said
}

// 「[Opus 5.5] overloaded is why the machine wants less done; empty while it does not.」
func (p *pulsePlugins) overloaded() string {
	said := p.saysNow()
	if said.Says != machineOverloaded {
		return ""
	}
	return p.machine + " says " + said.holds()
}

// 「[Opus 5.5] needed is what the plugin needs, read from its line once.」
func (p *pulsePlugins) needed(name string) (int64, error) {
	p.mu.Lock()
	bytes, known := p.known[name]
	p.mu.Unlock()
	if known {
		return bytes, nil
	}
	bytes, err := p.needs.PluginNeeds(name)
	if err != nil {
		return 0, err
	}
	p.mu.Lock()
	p.known[name] = bytes
	p.mu.Unlock()
	return bytes, nil
}

// 「[Opus 5.5] holdsOn is why a plugin that needs so much is not started with so much available. What」
// 「[Opus 5.5] is not known, of either, holds nothing.」
func holdsOn(needs, available int64) string {
	if needs == 0 || available == 0 || available > needs {
		return ""
	}
	return fmt.Sprintf("it needs more than %d MB of memory, and %d MB is available", needs>>20, available>>20)
}

// 「[Opus 5.5] Holds is why the plugin is not to be started now.」
func (p *pulsePlugins) Holds(name string) string {
	record, found, err := p.s.pluginRecords().Plugin(name)
	if err != nil {
		return "its record was not read: " + err.Error()
	}
	if !found || !record.Enabled {
		return "it is switched off"
	}
	needs, err := p.needed(name)
	if err != nil {
		return "what memory it needs was not read: " + err.Error()
	}
	available := p.saysNow().MemAvailable
	why := holdsOn(needs, available)
	if why != "" && holdsOn(needs, available+heldEmpty()) == "" {
		debug.FreeOSMemory()
	}
	return why
}

// 「[Opus 5.5] heldEmpty is how much memory this process holds and does not use: what Go keeps after」
// 「[Opus 5.5] work that took more. On 2026-12-19 k's node held 2.0 GB and used 0.7, while gaze waited」
// 「[Opus 5.5] for memory. Where that is what a plugin lacks, it is given back, and the machine says so」
// 「[Opus 5.5] at its next reading.」
func heldEmpty() int64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapIdle - m.HeapReleased)
}

// 「[Opus 5.5] Start starts the plugin. One that came up part of the way is stopped again.」
func (p *pulsePlugins) Start(ctx context.Context, name string) error {
	pm, err := p.s.getPluginManager()
	if err != nil {
		return err
	}
	if _, loaded := pm.GetPlugin(name); loaded {
		return nil
	}
	available := p.saysNow().MemAvailable
	debug.FreeOSMemory()
	p.mu.Lock()
	p.available[name] = available
	p.mu.Unlock()
	if err := pm.EnablePlugin(ctx, name, pluginSearchPaths(), p.s.pluginRegistry, p.s.services); err != nil {
		if _, loaded := pm.GetPlugin(name); loaded {
			within, done := context.WithTimeout(context.Background(), pluginStopWithin)
			defer done()
			err = beside(err, pm.DisablePlugin(within, name, p.s.pluginRegistry))
		}
		p.s.pluginRegistry.MarkFailed(name, err.Error())
		return err
	}
	p.forgetMux(name)
	return nil
}

// 「[Opus 5.5] Tend puts the threads it started since at the lowest priority too.」
func (p *pulsePlugins) Tend(string) {
	pm, err := p.s.getPluginManager()
	if err != nil {
		return
	}
	for name, err := range pm.GiveWay() {
		p.s.logger.Warnw("A plugin that yields is not at the lowest priority", "plugin", name, "error", err)
	}
}

// 「[Opus 5.5] Stop stops it, and keeps what memory it took. That it gave way is counted, no error」
// 「[Opus 5.5] (measure.PluginGaveWay).」
func (p *pulsePlugins) Stop(name string, overloaded bool) error {
	pm, err := p.s.getPluginManager()
	if err != nil {
		return err
	}
	if _, loaded := pm.GetPlugin(name); !loaded {
		return nil
	}
	took, unmeasured := pm.MostMemory(name)
	left := p.saysNow().MemAvailable
	within, done := context.WithTimeout(context.Background(), pluginStopWithin)
	defer done()
	stopped := pm.DisablePlugin(within, name, p.s.pluginRegistry)
	p.forgetMux(name)
	if overloaded {
		outcome := "stopped"
		if stopped != nil {
			outcome = "not stopped"
		}
		measure.Count(measure.PluginGaveWay, 1, measure.String(measure.AttrPlugin, name), measure.String(measure.AttrOutcome, outcome))
	}
	if unmeasured != nil {
		return beside(stopped, unmeasured)
	}
	return beside(stopped, p.keep(name, took, left, overloaded))
}

// 「[Opus 5.5] needsAfter is what a plugin needs, known from a run: what it took, or, where the machine」
// 「[Opus 5.5] was overloaded by it, at least what was available when it started; in steps of」
// 「[Opus 5.5] pluginNeedsStep. What is available counts the files others read as if nobody needed them:」
// 「[Opus 5.5] on k gaze took 3.3 GB of 4.7, 3.4 was said to be left, and everything else read itself」
// 「[Opus 5.5] back from the disk for a minute, in which k answered nobody (2026-12-19 07:18:23).」
func needsAfter(took, available int64, gaveWay bool) int64 {
	if gaveWay && available > took {
		took = available
	}
	return (took + pluginNeedsStep - 1) / pluginNeedsStep * pluginNeedsStep
}

// 「[Opus 5.5] keep writes what the plugin needs, where that moved.」
func (p *pulsePlugins) keep(name string, took, left int64, gaveWay bool) error {
	before, err := p.needed(name)
	if err != nil {
		return err
	}
	p.mu.Lock()
	available := p.available[name]
	p.mu.Unlock()
	needs := needsAfter(took, available, gaveWay)
	if needs == 0 || needs == before {
		return nil
	}
	p.mu.Lock()
	p.known[name] = needs
	p.mu.Unlock()
	why := "what it took"
	if gaveWay {
		why = "it gave way"
	}
	p.s.logger.Infow("What memory a plugin needs is known from its run", "plugin", name, "needs_mb", needs>>20, "took_mb", took>>20, "left_mb", left>>20, "why", why)
	return p.needs.SetPluginNeeds(p.s.nodeDID.DID, name, needs, why)
}

func (p *pulsePlugins) forgetMux(name string) {
	p.s.pluginMuxes.Delete(name)
	p.s.pluginMuxInit.Delete(name)
}

// 「[Opus 5.5] beside is err with also said beside it, or whichever of the two there is.」
func beside(err, also error) error {
	if err == nil {
		return also
	}
	return errors.WithSecondaryError(err, also)
}

// 「[Opus 5.5] PluginNeeds is the memory the plugin needs, in bytes; 0 while no run told.」
func (r NodeRecords) PluginNeeds(name string) (int64, error) {
	newest, err := r.newest(pluginNeedsSubject)
	if err != nil {
		return 0, err
	}
	line, told := newest[name]
	if !told {
		return 0, nil
	}
	switch bytes := line.Attributes["bytes"].(type) {
	case float64:
		return int64(bytes), nil
	case int64:
		return bytes, nil
	}
	return 0, errors.Newf("what %s needs is not a number: %v", name, line.Attributes["bytes"])
}

// 「[Opus 5.5] SetPluginNeeds writes what memory the plugin needs.」
func (r NodeRecords) SetPluginNeeds(actor, name string, bytes int64, why string) error {
	return r.nodeRecord(actor, pluginNeedsSubject, name, "_", map[string]any{"bytes": bytes, "why": why})
}
