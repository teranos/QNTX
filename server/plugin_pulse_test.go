package server

import "testing"

// 「[Opus 5.5] k on 2026-12-19: gaze was started with 4261 MB available, and gave way. It is not」
// 「[Opus 5.5] started again with as much, and is with more.」
func TestAPluginThatGaveWayWaitsForMoreMemory(t *testing.T) {
	const mb = 1 << 20
	needs := needsAfter(3000*mb, 4261*mb, true)
	if why := holdsOn(needs, 4261*mb); why == "" {
		t.Errorf("it needs %d MB and is started with what was not enough", needs/mb)
	}
	if why := holdsOn(needs, 5200*mb); why != "" {
		t.Errorf("with more memory it is held: %s", why)
	}
	// 「[Opus 5.5] One that ended its work needs what it took, whatever was available.」
	if needs := needsAfter(3000*mb, 7000*mb, false); needs < 3000*mb || needs >= 3256*mb {
		t.Errorf("it took 3000 MB and needs %d", needs/mb)
	}
	// 「[Opus 5.5] What is not known holds nothing.」
	if holdsOn(0, 100*mb) != "" || holdsOn(needs, 0) != "" {
		t.Error("held on what is not known")
	}
}

// "i am overloaded"
func TestOnlyAnOverloadedMachineStopsAPlugin(t *testing.T) {
	var said machineSaid
	p := &pulsePlugins{machine: "K", says: func(string) (machineSaid, error) { return said, nil }}
	for says, stops := range map[string]bool{"": false, machineReady: false, "i am working": false, machineOverloaded: true} {
		said = machineSaid{Says: says}
		if got := p.overloaded() != ""; got != stops {
			t.Errorf("%q: stops %v", says, got)
		}
	}
}
