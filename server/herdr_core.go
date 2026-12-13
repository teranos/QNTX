package server

import (
	"context"
	"os"
	"path/filepath"

	"github.com/teranos/QNTX/internal/herdr"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// holdHerdrCore fetches the herdr-core Parity pins into dir, off the boot's own
// time, as holdAgy does agy.
func holdHerdrCore(ctx context.Context, dir string, spawn func(string, func()), logger *zap.SugaredLogger) *harnessHeld {
	held := &harnessHeld{name: "herdr-core", fetched: make(chan struct{})}
	spawn("agent.herdr-core", func() {
		defer close(held.fetched)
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
			if served, held.err = (herdr.Core{HC: hc}).Serves(ctx); held.err == nil {
				held.path = hc
				logger.Infow("herdr-core serves this node", "hc", hc, "version", served.Version, "pid", served.Pid,
					"keeps_running_after_logout", served.KeepsRunningAfterLogout, "linger_user", served.LingerUser)
				if served.Version != pin.Version {
					logger.Errorw("the herdr-core that serves is not the one this node pins", "serves", served.Version, "pinned", pin.Version)
				}
				if served.KeepsRunningAfterLogout != nil && !*served.KeepsRunningAfterLogout {
					logger.Errorw("herdr-core ends with its user's last login, and the agents' sessions with it", "user", served.LingerUser,
						"hint", "loginctl enable-linger "+served.LingerUser)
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
	})
	return held
}
