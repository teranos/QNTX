package parity

import (
	"embed"
	"encoding/json"
	"io/fs"
	"strings"

	errors "github.com/teranos/sacred-error"
)

//go:embed herdrcore_*/manifest.json
var herdrCorePin embed.FS

// HerdrCorePin is one herdr-core (hc) release this build may run: where its
// archives are (Base is empty for herdr's own releases), and the SHA-256 of each
// archive per platform. These are archive hashes, not binary hashes.
// "fork it, we will be maintaining our own"
type HerdrCorePin struct {
	Version, Base, Commit string
	// 「[Opus 5.5] NewSessions marks the one a new session starts in.」
	NewSessions bool
	Artifacts   map[string]struct{ File, SHA256 string }
}

// HerdrCores is every herdr-core this build pins, one of them the one new
// sessions start in.
// "but make it so we can support multiple versions of it though and that we can roll back easily"
// "switch onlt for new sessions"
func HerdrCores() ([]HerdrCorePin, error) {
	return herdrCores(herdrCorePin)
}

func herdrCores(fsys fs.FS) ([]HerdrCorePin, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, errors.Wrap(err, "the herdr-core pins did not read")
	}
	var pins []HerdrCorePin
	chosen := 0
	for _, entry := range entries {
		dir := entry.Name()
		raw, err := fs.ReadFile(fsys, dir+"/manifest.json")
		if err != nil {
			return nil, errors.Wrapf(err, "%s/manifest.json did not read", dir)
		}
		var pinned struct {
			Version     string `json:"version"`
			Base        string `json:"base"`
			Commit      string `json:"commit"`
			NewSessions bool   `json:"new_sessions"`
			Artifacts   map[string]struct {
				File   string `json:"file"`
				SHA256 string `json:"sha256"`
			} `json:"artifacts"`
		}
		if err := json.Unmarshal(raw, &pinned); err != nil {
			return nil, errors.Wrapf(err, "%s/manifest.json is not a manifest", dir)
		}
		rev, named := strings.CutPrefix(dir, "herdrcore_"+pinned.Version+"_")
		if !named || rev == "" || !strings.HasPrefix(pinned.Commit, rev) {
			return nil, errors.Newf("%s does not name the pinned herdr-core version and commit", dir)
		}
		p := HerdrCorePin{Version: pinned.Version, Base: pinned.Base, Commit: pinned.Commit, NewSessions: pinned.NewSessions,
			Artifacts: make(map[string]struct{ File, SHA256 string }, len(pinned.Artifacts))}
		for platform, artifact := range pinned.Artifacts {
			p.Artifacts[platform] = struct{ File, SHA256 string }{artifact.File, artifact.SHA256}
		}
		if p.NewSessions {
			chosen++
		}
		pins = append(pins, p)
	}
	switch {
	case len(pins) == 0:
		return nil, errors.New("no herdr-core is pinned")
	case len(pins) == 1:
		// 「[Opus 5.5] A pin alone is the one new sessions start in.」
		pins[0].NewSessions = true
	case chosen != 1:
		return nil, errors.Newf("herdr-core is pinned %d times and %d of them are for new sessions; one is", len(pins), chosen)
	}
	return pins, nil
}
