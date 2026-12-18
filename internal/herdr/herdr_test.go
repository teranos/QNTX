package herdr

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func archive(t *testing.T, members map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"herdr-core", "Herdr Core.app/", "Herdr Core.app/Contents/MacOS/herdr-core", "LICENSE", "THIRD-PARTY-NOTICES", "extra"} {
		body, ok := members[name]
		if !ok {
			continue
		}
		header := &tar.Header{Name: name, Mode: 0755, Size: int64(len(body)), Typeflag: tar.TypeReg}
		if strings.HasSuffix(name, "/") {
			header.Typeflag = tar.TypeDir
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func pinFor(t *testing.T, body []byte) Pin {
	t.Helper()
	platform, err := Platform()
	if err != nil {
		t.Skip(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(body) }))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(body)
	return Pin{Base: srv.URL, Version: "9.9.9", Artifacts: map[string]Artifact{
		platform: {File: "herdr-core-" + platform + ".tar.gz", SHA256: hex.EncodeToString(sum[:])},
	}}
}

func TestThePinReads(t *testing.T) {
	p, err := Pinned()
	if err != nil {
		t.Fatal(err)
	}
	if p.Version == "" || PinnedVersion != p.Version || !p.NewSessions {
		t.Fatalf("pinned %+v, %q", p, PinnedVersion)
	}
	for _, platform := range []string{"linux-x86_64", "linux-aarch64", "macos-x86_64", "macos-aarch64"} {
		if a := p.Artifacts[platform]; len(a.SHA256) != 64 || a.File != "herdr-core-"+platform+".tar.gz" {
			t.Fatalf("%s: %+v", platform, a)
		}
	}
}

// "but make it so we can support multiple versions of it though and that we can roll back easily"
// 「[Opus 5.5] herdr's own releases keep a version's archives under the version.」
func TestEveryPinReadsWithWhereItsArchivesAre(t *testing.T) {
	pins, err := Pins()
	if err != nil {
		t.Fatal(err)
	}
	chosen := 0
	for _, p := range pins {
		if p.NewSessions {
			chosen++
		}
		if p.Version == "0.1.23" && p.Base != "https://releases.herdr.dev/core/0.1.23" {
			t.Fatalf("0.1.23 is fetched from %q", p.Base)
		}
	}
	if chosen != 1 {
		t.Fatalf("%d pins are for new sessions", chosen)
	}
	// 「[Opus 5.5] Ours is the one new sessions start in; 0.1.23 stays pinned beside it.」
	byVersion := map[string]Pin{}
	for _, p := range pins {
		byVersion[p.Version] = p
	}
	if p := byVersion["0.1.23"]; p.NewSessions {
		t.Errorf("0.1.23 is still for new sessions")
	}
	ours := byVersion["0.1.23-teranos.1"]
	if !ours.NewSessions || ours.Base != "https://github.com/teranos/herdr-core/releases/download/v0.1.23-teranos.1" {
		t.Errorf("0.1.23-teranos.1: %+v", ours)
	}
}

func TestEnsureExtractsTheExecutableAndPassesTheLicences(t *testing.T) {
	p := pinFor(t, archive(t, map[string]string{"herdr-core": "#!/bin/sh\n", "LICENSE": "apache", "THIRD-PARTY-NOTICES": "notices"}))
	dir := t.TempDir()
	path, err := p.Ensure(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, "9.9.9", "herdr-core") {
		t.Fatalf("path %s", path)
	}
	if got, _ := os.ReadFile(path); string(got) != "#!/bin/sh\n" {
		t.Fatalf("extracted %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "9.9.9", "LICENSE")); !os.IsNotExist(err) {
		t.Fatalf("LICENSE was written: %v", err)
	}
	if held, err := os.Readlink(filepath.Join(dir, "current")); err != nil || held != "9.9.9" {
		t.Fatalf("current is %q, %v", held, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "current", "herdr-core")); string(got) != "#!/bin/sh\n" {
		t.Fatalf("current/herdr-core is %q", got)
	}
}

// 「[Opus 5.5, Fable 5.2] A Mac's archive holds the executable twice: alone, and as Herdr Core.app.」
func TestEnsurePassesTheAppAMacsArchiveHolds(t *testing.T) {
	p := pinFor(t, archive(t, map[string]string{"herdr-core": "alone", "Herdr Core.app/": "", "Herdr Core.app/Contents/MacOS/herdr-core": "in the app", "LICENSE": "apache"}))
	dir := t.TempDir()
	path, err := p.Ensure(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "alone" {
		t.Fatalf("extracted %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "9.9.9", "Herdr Core.app")); !os.IsNotExist(err) {
		t.Fatalf("Herdr Core.app was written: %v", err)
	}
}

func TestANewPinMovesCurrent(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "0.0.1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("0.0.1", filepath.Join(dir, "current")); err != nil {
		t.Fatal(err)
	}
	p := pinFor(t, archive(t, map[string]string{"herdr-core": "new"}))
	if _, err := p.Ensure(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	if held, _ := os.Readlink(filepath.Join(dir, "current")); held != "9.9.9" {
		t.Fatalf("current stayed %q", held)
	}
}

func TestEnsureRefusesAnArchiveWithAnythingElse(t *testing.T) {
	p := pinFor(t, archive(t, map[string]string{"herdr-core": "x", "extra": "y"}))
	if _, err := p.Ensure(context.Background(), t.TempDir()); err == nil {
		t.Fatal("an archive holding an unnamed member was installed")
	}
}

func TestEnsureRefusesAWrongDigest(t *testing.T) {
	p := pinFor(t, archive(t, map[string]string{"herdr-core": "x"}))
	for k, a := range p.Artifacts {
		a.SHA256 = hex.EncodeToString(make([]byte, 32))
		p.Artifacts[k] = a
	}
	if _, err := p.Ensure(context.Background(), t.TempDir()); err == nil {
		t.Fatal("an archive that is not the pinned one was installed")
	}
}

// "fork it, we will be maintaining our own"
// A release of the fork keeps its archives under its tag: the pin's base is where they are.
func TestEnsureFetchesTheArchiveFromThePinsBase(t *testing.T) {
	body := archive(t, map[string]string{"herdr-core": "#!/bin/sh\n", "LICENSE": "apache", "THIRD-PARTY-NOTICES": "notices"})
	p := pinFor(t, body)
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked = r.URL.Path; w.Write(body) }))
	t.Cleanup(srv.Close)
	p.Base = srv.URL + "/releases/download/v9.9.9"
	if _, err := p.Ensure(context.Background(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	platform, _ := Platform()
	if want := "/releases/download/v9.9.9/herdr-core-" + platform + ".tar.gz"; asked != want {
		t.Fatalf("asked %q, want %q", asked, want)
	}
}

// "old ones unaffectd"
// 「[Opus 5.5] A version fetched beside the one new sessions start in moves nothing.」
func TestFetchLeavesCurrentWhereItWas(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "0.0.1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("0.0.1", filepath.Join(dir, "current")); err != nil {
		t.Fatal(err)
	}
	p := pinFor(t, archive(t, map[string]string{"herdr-core": "beside"}))
	path, err := p.Fetch(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "beside" || path != filepath.Join(dir, "9.9.9", "herdr-core") {
		t.Fatalf("%s holds %q", path, got)
	}
	if held, _ := os.Readlink(filepath.Join(dir, "current")); held != "0.0.1" {
		t.Fatalf("current moved to %q", held)
	}
}

// "i need to not get locked out ever"
// 「[Opus 5.5] Every pinned version is on disk; one that did not fetch keeps none from serving.」
func TestEnsureAllPutsEveryVersionAndPointsAtTheOneForNewSessions(t *testing.T) {
	chosen := pinFor(t, archive(t, map[string]string{"herdr-core": "new"}))
	chosen.NewSessions = true
	before := pinFor(t, archive(t, map[string]string{"herdr-core": "before"}))
	before.Version = "9.9.8"
	broken := pinFor(t, archive(t, map[string]string{"herdr-core": "broken"}))
	broken.Version = "9.9.7"
	for k, a := range broken.Artifacts {
		a.SHA256 = hex.EncodeToString(make([]byte, 32))
		broken.Artifacts[k] = a
	}
	dir := t.TempDir()
	path, failed, err := EnsureAll(context.Background(), dir, []Pin{before, broken, chosen})
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, "9.9.9", "herdr-core") {
		t.Fatalf("path %s", path)
	}
	if held, _ := os.Readlink(filepath.Join(dir, "current")); held != "9.9.9" {
		t.Fatalf("current is %q", held)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "9.9.8", "herdr-core")); string(got) != "before" {
		t.Fatalf("9.9.8 holds %q", got)
	}
	if len(failed) != 1 || failed["9.9.7"] == nil {
		t.Fatalf("failed %v", failed)
	}
}

// "switch onlt for new sessions"
// "old ones unaffectd"
func TestANewSessionStartsInTheChosenVersionsCore(t *testing.T) {
	dir := "/n/herdr-core"
	byItself := Core{HC: dir + "/current/herdr-core"}
	ours := Core{HC: dir + "/0.1.23-teranos.1/herdr-core", Session: "0.1.23-teranos.1"}
	pinned := []string{"0.1.23", "0.1.23-teranos.1"}

	chosen, held := ChooseCore(byItself, "0.1.23", "0.1.23", pinned, dir)
	if chosen != byItself {
		t.Errorf("the core serving the chosen version: new sessions in %+v", chosen)
	}
	if len(held) != 1 || held[0] != ours {
		t.Errorf("every other pinned version's core is held for its sessions: %+v", held)
	}

	chosen, held = ChooseCore(byItself, "0.1.23", "0.1.23-teranos.1", pinned, dir)
	if chosen != ours {
		t.Errorf("new sessions in %+v, want %+v", chosen, ours)
	}
	if len(held) != 1 || held[0] != byItself {
		t.Errorf("the core before is held for its sessions, and the version it serves has no second core: %+v", held)
	}

	chosen, held = ChooseCore(byItself, "", "0.1.23", pinned, dir)
	if chosen != byItself || len(held) != 0 {
		t.Errorf("no core served yet: new sessions in %+v, held %+v", chosen, held)
	}
}

// 「[Opus 5.5] Choosing again moves new sessions only: every core stays held, so a session goes on」
// 「[Opus 5.5] where it is, whichever version was chosen after it started.」
func TestChoosingAnotherVersionKeepsEveryCoreHeld(t *testing.T) {
	dir := "/n/herdr-core"
	byItself := Core{HC: dir + "/current/herdr-core"}
	pinned := []string{"0.1.23", "0.1.23-teranos.1", "0.1.24"}
	for _, version := range pinned {
		chosen, held := ChooseCore(byItself, "0.1.23", version, pinned, dir)
		all := map[Core]bool{chosen: true}
		for _, core := range held {
			if all[core] {
				t.Errorf("choosing %s: %+v twice", version, core)
			}
			all[core] = true
		}
		if len(all) != len(pinned) {
			t.Errorf("choosing %s: %d cores, one per pinned version: %+v %+v", version, len(all), chosen, held)
		}
	}
}
