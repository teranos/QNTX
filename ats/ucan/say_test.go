package ucan

import (
	"crypto/ed25519"
	"testing"
)

// 「[Opus 5.6] What a key gives of itself holds until it takes it back. The same claim by a」
// 「[Opus 5.6] key nobody gave it, or passed on by one who was given it, is not given by it.」
func TestAKeyGivesOfItselfAndTakesItBack(t *testing.T) {
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	garden, harbour := someone(t), someone(t)
	given, err := Give(key, garden.did.String(), "memory/keep")
	if err != nil {
		t.Fatal(err)
	}
	if given.Is != garden.did.String() || given.What != "memory/keep" || given.Of != given.By {
		t.Fatalf("the line says %s is %s of %s by %s", given.Is, given.What, given.Of, given.By)
	}
	held := Keep([]Line{given}).GivenBy(given.By, "memory/keep")
	if len(held) != 1 || held[0].ID != given.ID {
		t.Fatalf("what was given does not hold: %v", held)
	}
	if other := Keep([]Line{given}).GivenBy(given.By, "memory"); len(other) != 0 {
		t.Fatalf("another word was given: %v", other)
	}

	back, err := TakeBack(key, given)
	if err != nil {
		t.Fatal(err)
	}
	if held := Keep([]Line{given, back}).GivenBy(given.By, "memory/keep"); len(held) != 0 {
		t.Fatalf("what was taken back holds: %v", held)
	}

	_, stranger, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := Give(stranger, harbour.did.String(), "memory/keep")
	if err != nil {
		t.Fatal(err)
	}
	if held := Keep([]Line{given, theirs}).GivenBy(given.By, "memory/keep"); len(held) != 1 || held[0].Is != garden.did.String() {
		t.Fatalf("a stranger's line counts as this key's: %v", held)
	}
	if notBack, err := TakeBack(stranger, given); err != nil {
		t.Fatal(err)
	} else if held := Keep([]Line{given, notBack}).GivenBy(given.By, "memory/keep"); len(held) != 1 {
		t.Fatal("a stranger took the line back")
	}
}
