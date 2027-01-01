package ucan

import (
	"testing"
	"time"

	"github.com/ucan-wg/go-did-it/crypto/p256"
	didkey "github.com/ucan-wg/go-did-it/verifiers/did-key"
	"github.com/ucan-wg/go-ucan/pkg/command"
	"github.com/ucan-wg/go-ucan/pkg/policy"
	"github.com/ucan-wg/go-ucan/token/delegation"

	"github.com/teranos/QNTX/ats/types"
	errors "github.com/teranos/sacred-error"
)

func TestALineEnds(t *testing.T) {
	robert, bob, alice := someone(t), someone(t), someone(t)
	// 「[Opus 5.6] go-ucan makes none that has ended already, and an end is said in whole seconds.」
	ended := read(t, robert.says(t, bob, "read", robert, delegation.WithExpiration(time.Now().Add(2*time.Second))))
	second := read(t, bob.says(t, alice, "read", robert))
	if err := Keep([]Line{ended, second}).Holds(second); err != nil {
		t.Errorf("before its end: %v", err)
	}
	time.Sleep(2100 * time.Millisecond)
	if !ended.Ended(time.Now()) {
		t.Error("a line past its end has not ended")
	}
	if err := Keep([]Line{ended, second}).Holds(second); !errors.Is(err, ErrNotNow) {
		t.Errorf("a line that rests on an ended one: %v", err)
	}
}

// 「[Opus 5.6] The first by gives only of itself, and nobody gives more than they were given.」
func TestNobodyGivesWhatTheyWereNotGiven(t *testing.T) {
	robert, bob, alice := someone(t), someone(t), someone(t)
	first := read(t, robert.says(t, bob, "read", robert))
	says := read(t, bob.says(t, alice, "say", robert))
	if err := Keep([]Line{first, says}).Holds(says); !errors.Is(err, ErrNoChain) {
		t.Errorf("given read, gave say: %v", err)
	}
	// 「[Opus 5.6] In a circle that ROBERT is not in, each was given it by the other.」
	there, back := read(t, bob.says(t, alice, "say", robert)), read(t, alice.says(t, bob, "say", robert))
	if err := Keep([]Line{there, back}).Holds(there); !errors.Is(err, ErrNoChain) {
		t.Errorf("a circle holds itself up: %v", err)
	}
}

func TestLinesThatLeadNowhereAreNotLookedThrough(t *testing.T) {
	robert, bob, alice, mallory := someone(t), someone(t), someone(t), someone(t)
	second := read(t, bob.says(t, alice, "read", robert))
	lines := []Line{second}
	for range 64 {
		stranger := someone(t)
		lines = append(lines, read(t, stranger.says(t, bob, "read", robert)), read(t, mallory.says(t, stranger, "read", robert)))
	}
	lines = append(lines, read(t, robert.says(t, bob, "read", robert)))
	kept := Keep(lines)
	if err := kept.Holds(second); err != nil {
		t.Fatal(err)
	}
	if led := len(kept.from(second.Of).given); led != 2 {
		t.Fatalf("%d lines are looked through, want the two that lead back to ROBERT", led)
	}
}

// 「[Opus 5.6] BOB was given it by ROBERT, and also by a way round that is longer than is looked through. The long way」
// 「[Opus 5.6] is there first.」
func TestALongWayRoundHidesNoShortOne(t *testing.T) {
	robert, bob, alice := someone(t), someone(t), someone(t)
	var lines []Line
	by := robert
	for range longestChain + 1 {
		next := someone(t)
		lines = append(lines, read(t, by.says(t, next, "read", robert)))
		by = next
	}
	lines = append(lines, read(t, by.says(t, bob, "read", robert)))
	last := read(t, bob.says(t, alice, "read", robert))
	if err := Keep(append(lines, last)).Holds(last); !errors.Is(err, ErrTooMany) {
		t.Fatalf("the long way alone: %v", err)
	}
	lines = append(lines, last, read(t, robert.says(t, bob, "read", robert)))
	if err := Keep(lines).Holds(last); err != nil {
		t.Fatalf("beside the short one: %v", err)
	}
}

// 「[Opus 5.6] What a signer puts in meta may be somebody else's words, so it is not said as the line's.」
func TestWhatIsSentAlongIsKeptApart(t *testing.T) {
	robert, bob := someone(t), someone(t)
	line := read(t, robert.says(t, bob, "read", robert, delegation.WithMeta("why", "for the summary"), delegation.WithMeta("times", 3)))
	kept := line.As("ground", time.Now())
	along, ok := kept.Attributes[attributeSentAlong].(map[string]any)
	if !ok || along["why"] != "for the summary" || along["times"] != float64(3) || len(along) != 2 {
		t.Fatalf("%v", kept.Attributes[attributeSentAlong])
	}
	if _, ok := read(t, robert.says(t, bob, "read", robert)).As("ground", time.Now()).Attributes[attributeSentAlong]; ok {
		t.Fatal("nothing was sent along, and it is said")
	}
}

func TestWhatIsNoLineIsRefused(t *testing.T) {
	robert, bob := someone(t), someone(t)
	sealed := robert.says(t, bob, "read", robert)

	forged := append([]byte{}, sealed...)
	forged[len(forged)-1] ^= 1
	// 「[Opus 5.6] The same UCAN with the length of its list said in two bytes, where one does: 0x82 is 0x98 0x02.」
	longer := append([]byte{0x98, 0x02}, sealed[1:]...)
	for name, brought := range map[string][]byte{
		"changed":             forged,
		"written another way": longer,
		"with more after it":  append(append([]byte{}, sealed...), 0),
		// 「[Opus 5.6] A list of three, 0x83: the signature, what it signs, and a zero nobody signed.」
		"with more in it":     append(append([]byte{0x83}, sealed[1:]...), 0),
		"nothing":             {},
		"no UCAN but encoded": {0x82, 0x01, 0x02},
	} {
		if _, err := Read(brought); !errors.Is(err, ErrUnread) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAKeyOfAnotherKindIsRefused(t *testing.T) {
	bob := someone(t)
	_, key, err := p256.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	other := one{key: key, did: didkey.FromPrivateKey(key)}
	if _, err := Read(other.says(t, bob, "read", other)); !errors.Is(err, ErrUnread) {
		t.Errorf("by a P-256 key: %v", err)
	}
}

func TestAUCANThatSaysNoLineIsRefused(t *testing.T) {
	robert, bob := someone(t), someone(t)
	everyone, err := delegation.Powerline(robert.did, bob.did, command.MustParse("/read"), policy.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	ofNobody, _, err := everyone.ToSealed(robert.key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Read(ofNobody); !errors.Is(err, ErrNotALine) {
		t.Errorf("of nobody: %v", err)
	}
	if _, err := Read(robert.says(t, bob, "", robert)); !errors.Is(err, ErrNotALine) {
		t.Errorf("every command: %v", err)
	}
}

// 「[Opus 5.6] A UCAN kept under a word its writer may write, where they may not write what it says, counts for nothing.」
func TestAKeptLineSaysWhatItsUCANSays(t *testing.T) {
	robert, bob, mallory := someone(t), someone(t), someone(t)
	kept := read(t, robert.says(t, bob, "read", robert)).As("ground", time.Now())
	if kept.Actors[0] != robert.did.String() || kept.Attributes[attributeBroughtBy] != "ground" {
		t.Fatalf("kept as by %v, brought by %v", kept.Actors, kept.Attributes[attributeBroughtBy])
	}
	line, carried, err := FromAs(kept)
	if err != nil || !carried {
		t.Fatalf("%v, %v", carried, err)
	}
	if line.Is != bob.did.String() || line.What != "read" {
		t.Fatalf("%s is %s", line.Is, line.What)
	}
	for name, other := range map[string]func(*types.As){
		"another word": func(as *types.As) { as.Predicates = []string{"noted"} },
		"one more":     func(as *types.As) { as.Predicates = append(as.Predicates, "noted") },
		"another is":   func(as *types.As) { as.Subjects = []string{mallory.did.String()} },
		"another of":   func(as *types.As) { as.Contexts = []string{mallory.did.String()} },
		"another by":   func(as *types.As) { as.Actors = []string{mallory.did.String()} },
		"another id":   func(as *types.As) { as.ID = "AS-NOTED" },
	} {
		said := line.As("ground", time.Now())
		other(said)
		if _, _, err := FromAs(said); !errors.Is(err, ErrNotItsUCAN) {
			t.Errorf("%s: %v", name, err)
		}
	}
	kept.Attributes[attributeBytes] = "bm90IG9uZQ=="
	if _, _, err := FromAs(kept); !errors.Is(err, ErrUnread) {
		t.Fatalf("bytes that are no UCAN: %v", err)
	}
}
