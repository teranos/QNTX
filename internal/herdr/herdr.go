// Package herdr holds herdr-core (hc), the terminal runtime agents are to live
// in, at the release Parity pins.
package herdr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/teranos/QNTX/internal/pinned"
	"github.com/teranos/QNTX/server/parity"
	errors "github.com/teranos/sacred-error"
)

type Artifact struct{ File, SHA256 string }
type Pin struct {
	Base, Version string
	Artifacts     map[string]Artifact
}

// member is the executable every herdr-core archive holds; the others are
// its licence texts.
const member = "herdr-core"

// 「[Fable 5.2] A Mac's archive also holds the executable as Herdr Core.app, which l's node」
// 「[Fable 5.2] refused as an unexpected member. The executable beside it reaches the same core.」
var beside = []string{"LICENSE", "THIRD-PARTY-NOTICES", "Herdr Core.app/"}

// PinnedVersion is the herdr-core Parity pins.
var PinnedVersion = func() string {
	version, _, err := parity.HerdrCore()
	if err != nil {
		return ""
	}
	return version
}()

func Pinned() (Pin, error) {
	version, artifacts, err := parity.HerdrCore()
	if err != nil {
		return Pin{}, err
	}
	p := Pin{Base: "https://releases.herdr.dev/core", Version: version, Artifacts: map[string]Artifact{}}
	for platform, a := range artifacts {
		p.Artifacts[platform] = Artifact(a)
	}
	return p, nil
}

// Platform names this machine as herdr's release manifest does.
func Platform() (string, error) {
	arch, known := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	osName, knownOS := map[string]string{"linux": "linux", "darwin": "macos"}[runtime.GOOS]
	if !known || !knownOS {
		return "", errors.Newf("herdr-core is not pinned for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	return osName + "-" + arch, nil
}

// Ensure verifies the archive on every call and extracts a fresh executable:
// the pin authenticates the archive, and a cached executable has no pinned hash.
func (p Pin) Ensure(ctx context.Context, dir string) (string, error) {
	platform, err := Platform()
	if err != nil {
		return "", err
	}
	a, ok := p.Artifacts[platform]
	if !ok {
		return "", errors.Newf("herdr-core %s has no archive for %s", p.Version, platform)
	}
	if filepath.Base(p.Version) != p.Version || p.Version == "." || p.Version == ".." || p.Version == "" || filepath.Base(a.File) != a.File || !strings.HasPrefix(a.File, "herdr-core-") || !strings.HasSuffix(a.File, ".tar.gz") {
		return "", errors.Newf("invalid herdr-core version %q or archive %q", p.Version, a.File)
	}
	digest, err := hex.DecodeString(a.SHA256)
	if err != nil || len(digest) != sha256.Size {
		return "", errors.Newf("herdr-core %s archive %s has invalid sha256 %q", p.Version, a.File, a.SHA256)
	}
	dest := filepath.Join(dir, p.Version)
	if err := os.MkdirAll(dest, 0700); err != nil {
		return "", errors.Wrapf(err, "could not create %s", dest)
	}
	cached := filepath.Join(dest, a.File)
	f, err := pinned.Open(ctx, "herdr-core", p.Base+"/"+p.Version+"/"+a.File, cached, a.SHA256)
	if err != nil {
		return "", err
	}
	defer f.Close()
	target := filepath.Join(dest, "herdr-core")
	if err := pinned.ExtractBeside(f, "herdr-core", member, target, beside...); err != nil {
		return "", errors.Wrapf(err, "could not install herdr-core %s from %s", p.Version, cached)
	}
	if err := point(dir, p.Version); err != nil {
		return "", err
	}
	return target, nil
}

// point makes dir/current the pinned version: q's herdr-core.service runs
// current/herdr-core, so a node that pins a new release is what moves it.
func point(dir, version string) error {
	current := filepath.Join(dir, "current")
	if held, err := os.Readlink(current); err == nil && held == version {
		return nil
	}
	staged := current + ".staged"
	_ = os.Remove(staged)
	if err := os.Symlink(version, staged); err != nil {
		return errors.Wrapf(err, "could not link %s to %s", staged, version)
	}
	return errors.Wrapf(os.Rename(staged, current), "could not point %s at %s", current, version)
}
