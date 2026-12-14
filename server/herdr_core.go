package server

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/teranos/QNTX/internal/herdr"
	"github.com/teranos/QNTX/internal/mycelia"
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
				// 「[Opus 5.5] A core that cannot tell, as root's run in a system unit, says null: logged」
				// 「[Opus 5.5] as "unknown", where the pointer was "<unknown type 23>" (q, 2026-12-13 04:44).」
				keeps := "unknown"
				if served.KeepsRunningAfterLogout != nil {
					keeps = strconv.FormatBool(*served.KeepsRunningAfterLogout)
				}
				logger.Infow("herdr-core serves this node", "hc", hc, "version", served.Version, "pid", served.Pid,
					"keeps_running_after_logout", keeps, "linger_user", served.LingerUser)
				if served.Version != pin.Version {
					logger.Errorw("the herdr-core that serves is not the one this node pins", "serves", served.Version, "pinned", pin.Version)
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
			spawn("agent.herdr-core.relieve", func() { relieveAgents(ctx, logger) })
			follow(herdr.AgentsCore())
		}
	})
	return held
}

// relievesEvery is how often the node asks whether the machine stands still on
// memory while agents sit open in the agents' core: as often as mycelia reads the
// processes (machine.d PROCESSES_EVERY).
var relievesEvery = 15 * time.Second

// "2 isn’t based on anything when we upgrade the node"
//
// relieveAgents gives back the agent in the agents' core that sat idle longest
// whenever mycelia says the machine stands still on memory, so what was let in when
// it fitted is corrected by what the machine does after. What it could not ask is
// logged once, until what it says changes.
func relieveAgents(ctx context.Context, logger *zap.SugaredLogger) {
	socket, err := mycelia.SocketOfNode()
	if err != nil {
		logger.Errorw("the agents' core is not relieved: whose mycelia to ask did not read", "error", err)
		return
	}
	m, core, lastErr := herdr.MyceliaAt(socket), herdr.AgentsCore(), ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(relievesEvery):
		}
		closed, why, err := herdr.Relieve(ctx, core, m)
		if err != nil {
			if err.Error() != lastErr {
				logger.Warnw("whether the agents' core is to be relieved was not known", "error", err)
				lastErr = err.Error()
			}
			continue
		}
		lastErr = ""
		if closed != "" {
			logger.Infow("an agent idle longest was closed: the machine stands still on memory", "agent", closed, "why", why)
		}
	}
}
