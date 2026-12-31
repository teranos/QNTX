package ucan

import (
	"os"
	"testing"

	"github.com/ipfs/go-cid"
	didkey "github.com/ucan-wg/go-did-it/verifiers/did-key"

	did "github.com/ucan-wg/go-did-it"
	"github.com/ucan-wg/go-did-it/crypto"
	"github.com/ucan-wg/go-did-it/crypto/ed25519"
	"github.com/ucan-wg/go-ucan/pkg/command"
	"github.com/ucan-wg/go-ucan/pkg/policy"
	"github.com/ucan-wg/go-ucan/token/delegation"
	"github.com/ucan-wg/go-ucan/token/invocation"

	errors "github.com/teranos/sacred-error"
)

type one struct {
	key crypto.PrivateKeySigningBytesVarsig
	did did.DID
}

func someone(t *testing.T) one {
	t.Helper()
	_, key, err := ed25519.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	return one{key: key, did: didkey.FromPrivateKey(key)}
}

// 「[Opus 5.6] says is IS is WHAT of OF by the one it is called on, sealed.」
func (by one) says(t *testing.T, is one, what string, of one, opts ...delegation.Option) []byte {
	t.Helper()
	said, err := delegation.New(by.did, is.did, command.MustParse("/"+what), policy.Policy{}, of.did, opts...)
	if err != nil {
		t.Fatal(err)
	}
	sealed, _, err := said.ToSealed(by.key)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func (by one) takesBack(t *testing.T, line Line) Line {
	t.Helper()
	id, err := cid.Decode(line.ID)
	if err != nil {
		t.Fatal(err)
	}
	said, err := invocation.New(by.did, command.MustParse("/"+Revokes), by.did, nil, invocation.WithArgument("revoke", id))
	if err != nil {
		t.Fatal(err)
	}
	sealed, _, err := said.ToSealed(by.key)
	if err != nil {
		t.Fatal(err)
	}
	return read(t, sealed)
}

func read(t *testing.T, sealed []byte) Line {
	t.Helper()
	line, err := Read(sealed)
	if err != nil {
		t.Fatal(err)
	}
	return line
}

func file(t *testing.T, name string) []byte {
	t.Helper()
	held, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return held
}

// 「[Opus 5.6] The files laye and QNTX are both held to, made by laye's side.」
func TestTheAgreedLines(t *testing.T) {
	line := func(name string) Line { return read(t, file(t, name+".cbor")) }
	bob, alice, allister := line("1-bob-by-robert"), line("2-alice-by-bob"), line("3-allister-by-alice")
	if want := string(file(t, "robert.did")); bob.By+"\n" != want && bob.By != want {
		t.Fatalf("the first line is by %s, want %s", bob.By, want)
	}
	if alice.What != "read" || alice.Of != bob.By || alice.By != bob.Is {
		t.Fatalf("the second line reads %s is %s of %s by %s", alice.Is, alice.What, alice.Of, alice.By)
	}

	all := Keep([]Line{allister, bob, alice, line("allister-by-mallory")})
	for name, kept := range map[string]Line{"BOB": bob, "ALICE": alice, "ALLISTER": allister} {
		if err := all.Holds(kept); err != nil {
			t.Errorf("%s may read ROBERT, and it does not hold: %v", name, err)
		}
	}
	if err := all.Holds(line("allister-by-mallory")); !errors.Is(err, ErrNoChain) {
		t.Errorf("by one who was given nothing: %v", err)
	}
	if err := Keep([]Line{alice}).Holds(alice); !errors.Is(err, ErrNoChain) {
		t.Errorf("the second without the first: %v", err)
	}
	// 「[Opus 5.6] These two begin with somebody who is not ROBERT and narrow to him by a policy.」
	for _, name := range []string{"alice-by-bob-from-bob", "mallory-by-mallory"} {
		if _, err := Read(file(t, name+".cbor")); !errors.Is(err, ErrNotALine) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestATakenBackLineNeverHoldsAgain(t *testing.T) {
	robert, bob, alice, mallory := someone(t), someone(t), someone(t), someone(t)
	first, second := read(t, robert.says(t, bob, "read", robert)), read(t, bob.says(t, alice, "read", robert))

	for name, back := range map[string]Line{
		"by whom it is of":          robert.takesBack(t, second),
		"by who gave it":            bob.takesBack(t, second),
		"the line it rests on":      robert.takesBack(t, first),
		"brought before what it is": robert.takesBack(t, second),
	} {
		if err := Keep([]Line{back, first, second}).Holds(second); !errors.Is(err, ErrRevoked) {
			t.Errorf("%s: %v", name, err)
		}
		if err := Keep([]Line{back, first, second}).Holds(back); err != nil {
			t.Errorf("%s, it says it takes nothing back: %v", name, err)
		}
	}
	for name, back := range map[string]Line{
		"by a stranger":         mallory.takesBack(t, second),
		"by who was given it":   alice.takesBack(t, second),
		"of another delegation": bob.takesBack(t, read(t, bob.says(t, alice, "read", robert))),
	} {
		if err := Keep([]Line{back, first, second}).Holds(second); err != nil {
			t.Errorf("taken back %s: %v", name, err)
		}
		if err := Keep([]Line{back, first, second}).Holds(back); !errors.Is(err, ErrNotTheirs) && !errors.Is(err, ErrNothingToTake) {
			t.Errorf("taken back %s, it says it does: %v", name, err)
		}
	}
}
