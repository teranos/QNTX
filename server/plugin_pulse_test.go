package server

import (
	"runtime/debug"
	"testing"
)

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
	// 「[Opus 5.5] On k it took 3.3 GB of 4.7 with 3.4 said to be left, and the machine was overloaded by it.」
	if needs := needsAfter(3300*mb, 4785*mb, true); holdsOn(needs, 4785*mb) == "" {
		t.Errorf("it needs %d MB and is started where it overloaded the machine", needs/mb)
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

// "right, so it should jus tbe one loop. and Pulse as the resource aware owner right?"
//
// 「[Opus 5.5] What the node holds empty is counted, and is gone once it was given back.」
func TestWhatTheNodeHoldsEmptyIsGivenBack(t *testing.T) {
	const mb = 1 << 20
	debug.FreeOSMemory()
	before := heldEmpty()
	took := make([][]byte, 128)
	for i := range took {
		took[i] = make([]byte, mb)
		took[i][0] = 1
	}
	if len(took) != 128 {
		t.Fatal("it was not taken")
	}
	clear(took)
	debug.FreeOSMemory()
	if after := heldEmpty(); after > before+32*mb {
		t.Errorf("%d MB held empty after it was given back, %d before", after/mb, before/mb)
	}
}
