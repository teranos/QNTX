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
	// Base is where the release's archives are.
	Base, Version string
	// 「[Opus 5.5] Commit is the commit the release was built from.」
	Commit string
	// 「[Opus 5.5] NewSessions marks the one a new session starts in.」
	NewSessions bool
	Artifacts   map[string]Artifact
}

// member is the executable every herdr-core archive holds; the others are
// its licence texts.
const member = "herdr-core"

// 「[Fable 5.2] A Mac's archive also holds the executable as Herdr Core.app, which l's node」
// 「[Fable 5.2] refused as an unexpected member. The executable beside it reaches the same core.」
var beside = []string{"LICENSE", "THIRD-PARTY-NOTICES", "Herdr Core.app/"}

// PinnedVersion is the herdr-core a new session starts in.
var PinnedVersion = func() string {
	p, err := Pinned()
	if err != nil {
		return ""
	}
	return p.Version
}()

// Pins is every herdr-core Parity pins.
// "but make it so we can support multiple versions of it though and that we can roll back easily"
func Pins() ([]Pin, error) {
	pinned, err := parity.HerdrCores()
	if err != nil {
		return nil, err
	}
	pins := make([]Pin, 0, len(pinned))
	for _, at := range pinned {
		base := at.Base
		if base == "" {
			base = "https://releases.herdr.dev/core/" + at.Version
		}
		p := Pin{Base: base, Version: at.Version, Commit: at.Commit, NewSessions: at.NewSessions, Artifacts: map[string]Artifact{}}
		for platform, a := range at.Artifacts {
			p.Artifacts[platform] = Artifact(a)
		}
		pins = append(pins, p)
	}
	return pins, nil
}

// Pinned is the herdr-core a new session starts in.
func Pinned() (Pin, error) {
	pins, err := Pins()
	if err != nil {
		return Pin{}, err
	}
	for _, p := range pins {
		if p.NewSessions {
			return p, nil
		}
	}
	return Pin{}, errors.New("no pinned herdr-core is the one new sessions start in")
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

// Ensure fetches the pin and makes it current.
func (p Pin) Ensure(ctx context.Context, dir string) (string, error) {
	target, err := p.Fetch(ctx, dir)
	if err != nil {
		return "", err
	}
	if err := point(dir, p.Version); err != nil {
		return "", err
	}
	return target, nil
}

// Fetch verifies the archive on every call and extracts a fresh executable
// into dir/<version>: the pin authenticates the archive, and a cached
// executable has no pinned hash. It leaves current where it was.
// "old ones unaffectd"
func (p Pin) Fetch(ctx context.Context, dir string) (string, error) {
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
	f, err := pinned.Open(ctx, "herdr-core", p.Base+"/"+a.File, cached, a.SHA256)
	if err != nil {
		return "", err
	}
	defer f.Close()
	target := filepath.Join(dest, "herdr-core")
	if err := pinned.ExtractBeside(f, "herdr-core", member, target, beside...); err != nil {
		return "", errors.Wrapf(err, "could not install herdr-core %s from %s", p.Version, cached)
	}
	return target, nil
}

// EnsureAll fetches every pin into dir and makes the one for new sessions
// current. A pin that does not fetch is said in failed and stops no other;
// only the one for new sessions failing is an error.
// "i need to not get locked out ever"
func EnsureAll(ctx context.Context, dir string, pins []Pin) (path string, failed map[string]error, err error) {
	failed = map[string]error{}
	var chosen *Pin
	for i := range pins {
		if pins[i].NewSessions {
			chosen = &pins[i]
			continue
		}
		if _, err := pins[i].Fetch(ctx, dir); err != nil {
			failed[pins[i].Version] = err
		}
	}
	if chosen == nil {
		return "", failed, errors.New("no pinned herdr-core is the one new sessions start in")
	}
	path, err = chosen.Ensure(ctx, dir)
	return path, failed, err
}

// ChooseCore is the core a new session starts in, the version chosen, and those
// held for the sessions started before: every other pinned version's. byItself
// is the core hc reaches by itself, serving the version serves (empty where it
// did not answer), and the core of that version; every other version is a core
// of its own, its herdr-core session named after it.
// "switch onlt for new sessions"
// "old ones unaffectd"
func ChooseCore(byItself Core, serves, chosen string, pinned []string, dir string) (Core, []Core) {
	if serves == "" {
		return byItself, nil
	}
	coreOf := func(version string) Core {
		if version == serves {
			return byItself
		}
		return Core{HC: filepath.Join(dir, version, "herdr-core"), Session: version}
	}
	var held []Core
	if chosen != serves {
		held = append(held, byItself)
	}
	for _, version := range pinned {
		if version != chosen && version != serves {
			held = append(held, coreOf(version))
		}
	}
	return coreOf(chosen), held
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
