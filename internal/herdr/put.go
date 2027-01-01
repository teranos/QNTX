package herdr

import (
	"context"
	"os"
	"path/filepath"
	"time"

	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// 「[Opus 5.6] putLook is how often a herdr-core mycelia has yet to put is looked for.」
var putLook = 5 * time.Second

// "herdr-core is something that has been getting worked on and is something i want Mycelia to deploy on every machine as well"
//
// 「[Opus 5.6] Put is the herdr-core mycelia puts at dir (Ground-Institute/mycelia herdr.d), by the link that names」
// 「[Opus 5.6] the version that stands. Where there is none yet that is said once, and it is waited for.」
func Put(ctx context.Context, dir string, logger *zap.SugaredLogger) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", errors.Newf("agent.herdr_core %q is no absolute path", dir)
	}
	hc := filepath.Join(dir, "current", member)
	said := false
	for {
		at, err := os.Stat(hc)
		if err == nil && at.Mode().IsRegular() && at.Mode()&0o111 != 0 {
			return hc, nil
		}
		if err == nil {
			return "", errors.Newf("%s is no program", hc)
		}
		if !os.IsNotExist(err) {
			return "", errors.Wrapf(err, "%s did not read", hc)
		}
		if !said {
			logger.Errorw("mycelia has put no herdr-core yet, and the node waits for it", "at", hc)
			said = true
		}
		select {
		case <-ctx.Done():
			return "", errors.Wrapf(ctx.Err(), "mycelia put no herdr-core at %s", hc)
		case <-time.After(putLook):
		}
	}
}
