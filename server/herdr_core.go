package server

import (
	"context"
	"os"
	"path/filepath"
	"strconv"

	"github.com/teranos/QNTX/internal/herdr"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// holdHerdrCore fetches the herdr-core Parity pins into dir, off the boot's own
// time, as holdAgy does agy.
// 「[Opus 5.5] follow is told each core that serves the node once it does: root's, and the」
// 「[Opus 5.5] agents'.」
func holdHerdrCore(ctx context.Context, dir string, spawn func(string, func()), logger *zap.SugaredLogger, follow func(herdr.Core)) *harnessHeld {
	held := &harnessHeld{name: "herdr-core", fetched: make(chan struct{})}
	spawn("agent.herdr-core", func() {
		defer close(held.fetched)
		pin, err := herdr.Pinned()
		if err != nil {
			held.err = errors.Wrap(err, "the herdr-core this build pins did not read")
		} else {
			// 「[Opus 5.5] Every pinned version is put beside the one new sessions start in.」
			pins, err := herdr.Pins()
			if err != nil {
				held.err = errors.Wrap(err, "the herdr-cores this build pins did not read")
			} else {
				var failed map[string]error
				held.path, failed, held.err = herdr.EnsureAll(ctx, dir, pins)
				for version, err := range failed {
					logger.Errorw("a pinned herdr-core was not fetched", "version", version, "dir", dir, "error", err)
				}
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
				// 「[Opus 5.5] A core serving another version keeps its sessions; new ones start in」
				// 「[Opus 5.5] the pinned version's own core.」
				held.core, held.cores = herdr.ChooseCore(byItself, served.Version, pin, dir)
				if held.core != byItself {
					// "i need to not get locked out ever"
					// 「[Opus 5.5] One that does not serve is not chosen: the core before stays the one.」
					if chosen, err := held.core.Serves(ctx); err != nil {
						logger.Errorw("herdr-core of the pinned version does not serve, so new sessions start in the core before", "version", pin.Version,
							"session", held.core.Session, "before", served.Version, "error", err)
						held.core, held.cores = byItself, nil
					} else {
						logger.Infow("new sessions start in their version's own herdr-core", "version", chosen.Version, "session", held.core.Session, "pid", chosen.Pid,
							"held", served.Version)
					}
				}
				if served.KeepsRunningAfterLogout != nil && !*served.KeepsRunningAfterLogout {
					logger.Errorw("herdr-core ends with its user's last login, and the agents' sessions with it", "user", served.LingerUser,
						"hint", "loginctl enable-linger "+served.LingerUser)
				}
				for _, core := range append([]herdr.Core{held.core}, held.cores...) {
					follow(core)
				}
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
