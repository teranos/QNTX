package parity

import (
	"testing"
	"testing/fstest"
)

func manifest(version, base string, newSessions bool, commit string) *fstest.MapFile {
	b := `{"version":"` + version + `","commit":"` + commit + `"`
	if base != "" {
		b += `,"base":"` + base + `"`
	}
	if newSessions {
		b += `,"new_sessions":true`
	}
	b += `,"artifacts":{"linux-x86_64":{"file":"herdr-core-linux-x86_64.tar.gz","sha256":"` + "00" + `"}}}`
	return &fstest.MapFile{Data: []byte(b)}
}

// "but make it so we can support multiple versions of it though and that we can roll back easily"
func TestEveryPinnedHerdrCoreReads(t *testing.T) {
	pins, err := herdrCores(fstest.MapFS{
		"herdrcore_0.1.23_d214843/manifest.json":           manifest("0.1.23", "", false, "d21484342a1431b018f41e753b328ad049983649"),
		"herdrcore_0.1.23-teranos.1_e3970c0/manifest.json": manifest("0.1.23-teranos.1", "https://github.com/teranos/herdr-core/releases/download/v0.1.23-teranos.1", true, "e3970c0feab345cbd09a7a43d4d15cde2d706b9d"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pins) != 2 {
		t.Fatalf("%d pins", len(pins))
	}
	byVersion := map[string]HerdrCorePin{}
	for _, p := range pins {
		byVersion[p.Version] = p
	}
	if p := byVersion["0.1.23"]; p.NewSessions || p.Base != "" || p.Artifacts["linux-x86_64"].File != "herdr-core-linux-x86_64.tar.gz" {
		t.Fatalf("0.1.23: %+v", p)
	}
	if p := byVersion["0.1.23-teranos.1"]; !p.NewSessions || p.Base != "https://github.com/teranos/herdr-core/releases/download/v0.1.23-teranos.1" {
		t.Fatalf("0.1.23-teranos.1: %+v", p)
	}
}

// "switch onlt for new sessions"
func TestOnePinIsTheOneNewSessionsStartIn(t *testing.T) {
	two := func(a, b bool) fstest.MapFS {
		return fstest.MapFS{
			"herdrcore_1.0.0_aaaaaaa/manifest.json": manifest("1.0.0", "", a, "aaaaaaaaaa"),
			"herdrcore_2.0.0_bbbbbbb/manifest.json": manifest("2.0.0", "", b, "bbbbbbbbbb"),
		}
	}
	if _, err := herdrCores(two(false, false)); err == nil {
		t.Fatal("two pins, neither for new sessions, read")
	}
	if _, err := herdrCores(two(true, true)); err == nil {
		t.Fatal("two pins, both for new sessions, read")
	}
	// 「[Opus 5.5] A pin alone is the one new sessions start in, marked or not.」
	pins, err := herdrCores(fstest.MapFS{"herdrcore_1.0.0_aaaaaaa/manifest.json": manifest("1.0.0", "", false, "aaaaaaaaaa")})
	if err != nil || len(pins) != 1 || !pins[0].NewSessions {
		t.Fatalf("%+v, %v", pins, err)
	}
}

func TestAPinNamesItsVersionAndCommit(t *testing.T) {
	if _, err := herdrCores(fstest.MapFS{"herdrcore_1.0.0_ccccccc/manifest.json": manifest("1.0.0", "", true, "aaaaaaaaaa")}); err == nil {
		t.Fatal("a pin whose directory names another commit read")
	}
	if _, err := herdrCores(fstest.MapFS{}); err == nil {
		t.Fatal("no pin read")
	}
}

func TestThePinsThisBuildCarriesRead(t *testing.T) {
	pins, err := HerdrCores()
	if err != nil {
		t.Fatal(err)
	}
	chosen := 0
	for _, p := range pins {
		if p.NewSessions {
			chosen++
		}
	}
	if chosen != 1 {
		t.Fatalf("%d pins are for new sessions: %+v", chosen, pins)
	}
}
