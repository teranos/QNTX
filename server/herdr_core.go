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
		// 「[Opus 5.5] A turn is handed to herdr-core only when a core outlives the node.」
		home, err := os.UserHomeDir()
		if err != nil {
			held.err = errors.Wrap(err, "whose herdr-core the node's agents live in did not read")
		} else {
			var started bool
			if held.err = herdr.Quiet(home); held.err == nil {
				started, held.err = herdr.Keep(ctx, filepath.Join(dir, "current", "herdr-core"), home)
			}
			if held.err == nil && started {
				logger.Infow("herdr-core was started apart from the node", "unit", herdr.Unit, "socket", herdr.Socket(home))
			}
		}
		if held.err != nil {
			logger.Errorw("no herdr-core serves this node, so turns run as before", "error", held.err)
		}
	})
	return held
}
