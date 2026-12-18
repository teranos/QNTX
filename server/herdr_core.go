package server

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/teranos/QNTX/internal/herdr"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// holdHerdrCore fetches the herdr-core Parity pins into dir, off the boot's own
// time, as holdAgy does agy.
// 「[Opus 5.5] follow is told each core that serves the node once it does: root's, and the」
// 「[Opus 5.5] agents'. chosen is the version ROOT chose for new sessions, empty where ROOT chose」
// 「[Opus 5.5] none and the build's is.」
func holdHerdrCore(ctx context.Context, dir string, spawn func(string, func()), logger *zap.SugaredLogger, follow func(herdr.Core), chosen func() (string, error)) *harnessHeld {
	held := &harnessHeld{name: "herdr-core", fetched: make(chan struct{})}
	spawn("agent.herdr-core", func() {
		defer close(held.fetched)
		pin, err := herdr.Pinned()
		var (
			pins   []herdr.Pin
			failed map[string]error
		)
		if err != nil {
			held.err = errors.Wrap(err, "the herdr-core this build pins did not read")
		} else if pins, err = herdr.Pins(); err != nil {
			held.err = errors.Wrap(err, "the herdr-cores this build pins did not read")
		} else {
			// 「[Opus 5.5] Every pinned version is put beside the one new sessions start in.」
			held.path, failed, held.err = herdr.EnsureAll(ctx, dir, pins)
			for version, err := range failed {
				logger.Errorw("a pinned herdr-core was not fetched", "version", version, "dir", dir, "error", err)
			}
		}
		if held.err != nil {
			logger.Errorw("herdr-core was not fetched", "dir", dir, "error", held.err)
			return
		}
		logger.Infow("herdr-core is on this node", "version", pin.Version, "path", held.path)
		// 「[Fable 5.2] The node asks the core through hc, which wakes it where it stopped and」
		// 「[Fable 5.2] keeps it as a service of the node's user: what the core says of itself is」
		// 「[Fable 5.2] logged, and one that ends with its user's last login is said so.」
		hc := filepath.Join(dir, "current", "herdr-core")
		home, err := os.UserHomeDir()
		if err != nil {
			held.err = errors.Wrap(err, "whose herdr-core the node's agents live in did not read")
		} else if held.err = herdr.Quiet(home); held.err == nil {
			var served herdr.Served
			byItself := herdr.Core{HC: hc}
			if served, held.err = byItself.Serves(ctx); held.err == nil {
				held.path = hc
				// 「[Opus 5.5] A core that cannot tell, as root's run in a system unit, says null: logged」
				// 「[Opus 5.5] as "unknown", where the pointer was "<unknown type 23>" (q, 2026-12-13 04:44).」
				keeps := "unknown"
				if served.KeepsRunningAfterLogout != nil {
					keeps = strconv.FormatBool(*served.KeepsRunningAfterLogout)
				}
				logger.Infow("herdr-core serves this node", "hc", hc, "version", served.Version, "pid", served.Pid,
					"keeps_running_after_logout", keeps, "linger_user", served.LingerUser)
				if served.KeepsRunningAfterLogout != nil && !*served.KeepsRunningAfterLogout {
					logger.Errorw("herdr-core ends with its user's last login, and the agents' sessions with it", "user", served.LingerUser,
						"hint", "loginctl enable-linger "+served.LingerUser)
				}
				h := holdingHerdr(ctx, dir, byItself, served.Version, pins, failed, follow)
				version := pin.Version
				if kept, err := chosen(); err != nil {
					logger.Errorw("the herdr-core version ROOT chose for new sessions did not read, so the build's is tried", "version", version, "error", err)
				} else if kept != "" {
					version = kept
				}
				// "i need to not get locked out ever"
				// 「[Opus 5.5] A version whose core does not serve is not chosen: new sessions start in the core」
				// 「[Opus 5.5] hc reaches by itself.」
				if err := h.choose(ctx, version); err != nil {
					logger.Errorw("new sessions start in the core hc reaches by itself", "version", version, "serves", served.Version, "error", err)
				} else {
					logger.Infow("new sessions start in this herdr-core", "version", version, "session", h.newSessions().Session, "held", len(h.heldCores()))
				}
				held.herdr = h
			}
		}
		if held.err != nil {
			logger.Errorw("no herdr-core serves this node, so no turn apart is said", "error", held.err)
		}
		// 「[Opus 5.5] The agents' own core, as a user of no standing: phase 1 of herdr.」
		ran, started, err := herdr.KeepAgents(ctx, filepath.Join(dir, "current", "herdr-core"))
		switch {
		case err != nil:
			logger.Errorw("the agents' herdr-core does not serve", "user", herdr.CoreUser, "unit", herdr.AgentsUnit, "error", err)
		case started:
			logger.Infow("the agents' herdr-core was started", "user", herdr.CoreUser, "agents", herdr.AgentsUser, "unit", herdr.AgentsUnit, "socket", herdr.AgentsSocket())
		case ran:
			logger.Infow("the agents' herdr-core serves", "user", herdr.CoreUser, "agents", herdr.AgentsUser, "socket", herdr.AgentsSocket())
		}
		if ran && err == nil {
			follow(herdr.AgentsCore())
		}
	})
	return held
}

// 「[Opus 5.5] herdrHeld is what the node holds of herdr-core once a core serves it: the core hc」
// 「[Opus 5.5] reaches by itself and the version it serves, the pins and those not fetched, every」
// 「[Opus 5.5] version whose core serves, and the one new sessions start in, chosen again while」
// 「[Opus 5.5] the node runs.」
type herdrHeld struct {
	dir      string
	byItself herdr.Core
	serves   string
	pins     []herdr.Pin
	failed   map[string]error
	follow   func(herdr.Core)

	choosing sync.RWMutex
	up       []string
	chosen   string
	core     herdr.Core
	cores    []herdr.Core
}

// 「[Opus 5.5] holdingHerdr asks the core of every other pinned version fetched whether it serves:」
// 「[Opus 5.5] each that does may hold sessions started before, and is followed. New sessions start」
// 「[Opus 5.5] in byItself until a version is chosen.」
func holdingHerdr(ctx context.Context, dir string, byItself herdr.Core, serves string, pins []herdr.Pin, failed map[string]error, follow func(herdr.Core)) *herdrHeld {
	h := &herdrHeld{dir: dir, byItself: byItself, serves: serves, pins: pins, failed: failed, follow: follow,
		up: []string{serves}, chosen: serves}
	follow(byItself)
	for _, pin := range pins {
		if pin.Version == serves || failed[pin.Version] != nil {
			continue
		}
		core := h.coreOf(pin.Version)
		if _, err := core.Serves(ctx); err != nil {
			continue
		}
		h.up = append(h.up, pin.Version)
		follow(core)
	}
	h.core, h.cores = herdr.ChooseCore(byItself, serves, serves, h.up, dir)
	return h
}

// 「[Opus 5.5] coreOf is the core version runs in.」
func (h *herdrHeld) coreOf(version string) herdr.Core {
	core, _ := herdr.ChooseCore(h.byItself, h.serves, version, nil, h.dir)
	return core
}

// 「[Opus 5.5] choose has new sessions start in version's core from now on, once that core serves;」
// 「[Opus 5.5] the sessions started before go on where they are. A version refused leaves new」
// 「[Opus 5.5] sessions where they started.」
func (h *herdrHeld) choose(ctx context.Context, version string) error {
	pinned := version == h.serves
	for _, pin := range h.pins {
		pinned = pinned || pin.Version == version
	}
	if !pinned {
		return errors.Newf("%s is not a herdr-core this build pins", version)
	}
	if err := h.failed[version]; err != nil {
		return errors.Wrapf(err, "herdr-core %s was not fetched onto the node", version)
	}
	core := h.coreOf(version)
	served, err := core.Serves(ctx)
	if err != nil {
		return errors.Wrapf(err, "herdr-core %s does not serve", version)
	}
	if served.Version != version {
		return errors.Newf("herdr-core %s does not serve: its core says it is %s", version, served.Version)
	}
	h.choosing.Lock()
	defer h.choosing.Unlock()
	known := false
	for _, up := range h.up {
		known = known || up == version
	}
	if !known {
		h.up = append(h.up, version)
		h.follow(core)
	}
	h.chosen = version
	h.core, h.cores = herdr.ChooseCore(h.byItself, h.serves, version, h.up, h.dir)
	return nil
}

// 「[Opus 5.5] newSessions is the core a new session starts in.」
func (h *herdrHeld) newSessions() herdr.Core {
	h.choosing.RLock()
	defer h.choosing.RUnlock()
	return h.core
}

// 「[Opus 5.5] heldCores is every core held for the sessions started before.」
func (h *herdrHeld) heldCores() []herdr.Core {
	h.choosing.RLock()
	defer h.choosing.RUnlock()
	return append([]herdr.Core(nil), h.cores...)
}

// 「[Opus 5.5] chosenVersion is the version new sessions start in.」
func (h *herdrHeld) chosenVersion() string {
	h.choosing.RLock()
	defer h.choosing.RUnlock()
	return h.chosen
}
