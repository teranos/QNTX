package async

// "like Pulse isnt really plugi start/stop aware"
// "right, so it should jus tbe one loop. and Pulse as the resource aware owner right?"
//
// 「[Opus 5.5] A handler whose work a plugin does says which, and Pulse starts that plugin when there」
// 「[Opus 5.5] is work for it, stops it once the job ended, and stops it earlier when the machine says」
// 「[Opus 5.5] it is overloaded: the job goes back on the queue, and what was not done waits. A job」
// 「[Opus 5.5] whose plugin cannot be started now is not taken, so nothing is written while it waits.」

import (
	"context"
	"sort"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] NeedsPlugin is a handler whose work a plugin does.」
type NeedsPlugin interface {
	JobHandler
	// 「[Opus 5.5] Plugin is the plugin's name; empty where the node names none.」
	Plugin() string
	// 「[Opus 5.5] Waits is whether there is anything for it to do now.」
	Waits() (bool, error)
}

// 「[Opus 5.5] Plugins is how Pulse starts and stops what a job needs.」
type Plugins interface {
	// 「[Opus 5.5] Holds is why the plugin is not to be started now; empty where it can be.」
	Holds(name string) string
	Start(ctx context.Context, name string) error
	// 「[Opus 5.5] Tend is asked while the plugin runs, every pluginTended.」
	Tend(name string)
	// 「[Opus 5.5] Stop ends it. overloaded is whether the machine asked for it.」
	Stop(name string, overloaded bool) error
}

// 「[Opus 5.5] How often a running plugin is tended, and the machine asked whether it is overloaded.」
var pluginTended = 5 * time.Second

// 「[Opus 5.5] errGivenBack is a job that did not end: it goes back on the queue as it was.」
var errGivenBack = errors.New("the job waits again")

// 「[Opus 5.5] RunPlugins has the pool start and stop the plugins its jobs need. overloaded is why the」
// 「[Opus 5.5] machine wants less done, empty where it does not. Said before Start.」
func (wp *WorkerPool) RunPlugins(plugins Plugins, overloaded func() string) {
	wp.plugins, wp.overloaded = plugins, overloaded
}

// 「[Opus 5.5] pluginNeeds is what the pool holds of the plugins its jobs need.」
type pluginNeeds struct {
	running map[string]bool   // 「[Opus 5.5] started for a job that has not ended」
	why     map[string]string // 「[Opus 5.5] why each is not to be started, as asked at asked」
	asked   time.Time
}

// 「[Opus 5.5] handlersHeld is the handlers whose jobs are not taken now: their plugin cannot be」
// 「[Opus 5.5] started, or runs for another job already. Whether one can is asked every」
// 「[Opus 5.5] pluginTended, and said in the log when it changes.」
func (wp *WorkerPool) handlersHeld() []string {
	registry, ok := wp.executor.(*RegistryExecutor)
	if !ok || wp.plugins == nil {
		return nil
	}
	wp.mu.Lock()
	ask := time.Since(wp.needs.asked) >= pluginTended
	if ask {
		wp.needs.asked = time.Now()
	}
	wp.mu.Unlock()
	var held []string
	for _, handlerName := range registry.registry.Names() {
		handler, ok := registry.registry.Get(handlerName).(NeedsPlugin)
		if !ok {
			continue
		}
		name := handler.Plugin()
		if name == "" {
			continue
		}
		wp.mu.Lock()
		why, running := wp.needs.why[name], wp.needs.running[name]
		wp.mu.Unlock()
		if ask && !running {
			before := why
			why = wp.plugins.Holds(name)
			wp.mu.Lock()
			if wp.needs.why == nil {
				wp.needs.why = map[string]string{}
			}
			wp.needs.why[name] = why
			wp.mu.Unlock()
			if (before == "") != (why == "") {
				if why != "" {
					wp.logger.Pulse("Jobs wait until their plugin can be started", "plugin", name, "handler", handlerName, "why", why)
				} else {
					wp.logger.Pulse("A plugin can be started again", "plugin", name, "handler", handlerName)
				}
			}
		}
		if why != "" || running {
			held = append(held, handlerName)
		}
	}
	sort.Strings(held)
	return held
}

// 「[Opus 5.5] claimPlugin is whether the plugin is this job's to start: no other job has it running.」
func (wp *WorkerPool) claimPlugin(name string) bool {
	wp.mu.Lock()
	defer wp.mu.Unlock()
	if wp.needs.running[name] {
		return false
	}
	if wp.needs.running == nil {
		wp.needs.running = map[string]bool{}
	}
	wp.needs.running[name] = true
	return true
}

func (wp *WorkerPool) letGoOfPlugin(name string) {
	wp.mu.Lock()
	defer wp.mu.Unlock()
	delete(wp.needs.running, name)
	// 「[Opus 5.5] What it took is known now, so whether it can be started is asked again.」
	wp.needs.asked = time.Time{}
}

// 「[Opus 5.5] execute runs a job, with the plugin its handler needs running for as long as it does.」
func (wp *WorkerPool) execute(ctx context.Context, job *Job) error {
	registry, ok := wp.executor.(*RegistryExecutor)
	if !ok || wp.plugins == nil {
		return wp.executor.Execute(ctx, job)
	}
	handler, ok := registry.registry.Get(job.HandlerName).(NeedsPlugin)
	if !ok || handler.Plugin() == "" {
		return wp.executor.Execute(ctx, job)
	}
	name := handler.Plugin()
	if !wp.claimPlugin(name) {
		return errGivenBack
	}
	defer wp.letGoOfPlugin(name)
	if waits, err := handler.Waits(); err != nil || !waits {
		return errors.Wrapf(err, "whether anything waits for %s is not known", job.HandlerName)
	}
	if err := wp.plugins.Start(ctx, name); err != nil {
		return errors.Wrapf(err, "%s did not start for %s", name, job.HandlerName)
	}
	wp.logger.Pulse("A plugin runs for a job", "plugin", name, "handler", job.HandlerName)

	running, end := context.WithCancel(ctx)
	defer end()
	asked := make(chan string, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		every := time.NewTicker(pluginTended)
		defer every.Stop()
		for {
			select {
			case <-running.Done():
				return
			case <-every.C:
				wp.plugins.Tend(name)
				if why := wp.overloaded(); why != "" {
					asked <- why
					end()
					return
				}
			}
		}
	}()
	executed := wp.executor.Execute(running, job)
	end()
	<-done
	overloaded := ""
	select {
	case overloaded = <-asked:
	default:
	}
	if err := wp.plugins.Stop(name, overloaded != "" && executed != nil); err != nil {
		// 「[Opus 5.5] The job's own end stands; that its plugin did not stop is said beside it.」
		wp.logger.SugaredLogger.Errorw("A plugin did not stop after its job", "plugin", name, "handler", job.HandlerName, "error", err)
	}
	// 「[Opus 5.5] A job that ended before its plugin did is done.」
	if overloaded != "" && executed != nil {
		wp.logger.Pulse("A plugin gave way, and its job waits again", "plugin", name, "handler", job.HandlerName, "why", overloaded)
		return errGivenBack
	}
	wp.logger.Pulse("A plugin stopped, its job done", "plugin", name, "handler", job.HandlerName)
	return executed
}
