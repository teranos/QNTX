package server

import (
	"context"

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
	})
	return held
}
