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
//
// "herdr-core is something that has been getting worked on and is something i want Mycelia to deploy on every machine as well"
//
// 「[Opus 5.6] put is where am.toml says mycelia puts herdr-core, or empty. Where it says so none is fetched, and the」
// 「[Opus 5.6] one put is waited for. What Parity pins is not held against it: mycelia follows herdr's newest, and a」
// 「[Opus 5.6] core that serves is ended for none.」
func holdHerdrCore(ctx context.Context, dir, put string, spawn func(string, func()), logger *zap.SugaredLogger, follow func(herdr.Core)) *harnessHeld {
	held := &harnessHeld{name: "herdr-core", fetched: make(chan struct{})}
	spawn("agent.herdr-core", func() {
		defer close(held.fetched)
		var pinned string
		if put != "" {
			dir = put
			if held.path, held.err = herdr.Put(ctx, put, logger); held.err != nil {
				logger.Errorw("the herdr-core mycelia puts is not here", "put", put, "error", held.err)
				return
			}
			logger.Infow("herdr-core is on this node, where mycelia put it", "path", held.path)
		} else {
			pin, err := herdr.Pinned()
			if err != nil {
				held.err = errors.Wrap(err, "the herdr-core this build pins did not read")
			} else {
				held.path, held.err = pin.Ensure(ctx, dir)
			}
			if held.err != nil {
				logger.Errorw("herdr-core was not fetched", "dir", dir, "error", held.err)
				return
			}
			pinned = pin.Version
			logger.Infow("herdr-core is on this node", "version", pin.Version, "path", held.path)
		}
		// 「[Fable 5.2] The node asks the core through hc, which wakes it where it stopped and」
		// 「[Fable 5.2] keeps it as a service of the node's user: what the core says of itself is」
		// 「[Fable 5.2] logged, and one that ends with its user's last login is said so.」
		hc := filepath.Join(dir, "current", "herdr-core")
		home, err := os.UserHomeDir()
		if err != nil {
			held.err = errors.Wrap(err, "whose herdr-core the node's agents live in did not read")
		} else if held.err = herdr.Quiet(home); held.err == nil {
			var served herdr.Served
			if served, held.err = (herdr.Core{HC: hc}).Serves(ctx); held.err == nil {
				held.path = hc
				// 「[Opus 5.5] A core that cannot tell, as root's run in a system unit, says null: logged」
				// 「[Opus 5.5] as "unknown", where the pointer was "<unknown type 23>" (q, 2026-12-13 04:44).」
				keeps := "unknown"
				if served.KeepsRunningAfterLogout != nil {
					keeps = strconv.FormatBool(*served.KeepsRunningAfterLogout)
				}
				logger.Infow("herdr-core serves this node", "hc", hc, "version", served.Version, "pid", served.Pid,
					"keeps_running_after_logout", keeps, "linger_user", served.LingerUser)
				if pinned != "" && served.Version != pinned {
					logger.Errorw("the herdr-core that serves is not the one this node pins", "serves", served.Version, "pinned", pinned)
				}
				if served.KeepsRunningAfterLogout != nil && !*served.KeepsRunningAfterLogout {
					logger.Errorw("herdr-core ends with its user's last login, and the agents' sessions with it", "user", served.LingerUser,
						"hint", "loginctl enable-linger "+served.LingerUser)
				}
				follow(herdr.Core{HC: hc})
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
