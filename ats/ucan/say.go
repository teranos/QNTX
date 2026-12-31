package ucan

import (
	stded25519 "crypto/ed25519"

	did "github.com/ucan-wg/go-did-it"
	"github.com/ucan-wg/go-did-it/crypto/ed25519"
	didkey "github.com/ucan-wg/go-did-it/verifiers/did-key"
	"github.com/ucan-wg/go-ucan/pkg/command"
	"github.com/ucan-wg/go-ucan/pkg/policy"
	"github.com/ucan-wg/go-ucan/token/delegation"
	"github.com/ucan-wg/go-ucan/token/invocation"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] Give is the line IS is WHAT of the key by the key: what a key gives of itself, signed.」
func Give(key stded25519.PrivateKey, is, what string) (Line, error) {
	signer, err := ed25519.PrivateKeyFromBytes(key)
	if err != nil {
		return Line{}, errors.Wrap(err, "this is no ed25519 key to sign a line with")
	}
	to, err := did.Parse(is)
	if err != nil {
		return Line{}, errors.Wrapf(err, "%q is no did a line can be about", is)
	}
	named, err := command.Parse("/" + what)
	if err != nil {
		return Line{}, errors.Wrapf(err, "%q is no word a line can say", what)
	}
	by := didkey.FromPrivateKey(signer)
	said, err := delegation.New(by, to, named, policy.Policy{}, by)
	if err != nil {
		return Line{}, errors.Wrapf(err, "%s is %s was not said", is, what)
	}
	sealed, _, err := said.ToSealed(signer)
	if err != nil {
		return Line{}, errors.Wrapf(err, "%s is %s was not signed", is, what)
	}
	return Read(sealed)
}

// 「[Opus 5.6] TakeBack is the line that takes given back, signed by the key.」
func TakeBack(key stded25519.PrivateKey, given Line) (Line, error) {
	signer, err := ed25519.PrivateKeyFromBytes(key)
	if err != nil {
		return Line{}, errors.Wrap(err, "this is no ed25519 key to sign a line with")
	}
	by := didkey.FromPrivateKey(signer)
	said, err := invocation.New(by, command.MustParse("/"+Revokes), by, nil, invocation.WithArgument("revoke", given.cid))
	if err != nil {
		return Line{}, errors.Wrapf(err, "taking %s back was not said", given.ID)
	}
	sealed, _, err := said.ToSealed(signer)
	if err != nil {
		return Line{}, errors.Wrapf(err, "taking %s back was not signed", given.ID)
	}
	return Read(sealed)
}

// 「[Opus 5.6] GivenBy is every line that holds now and gives what of by, by by itself. One」
// 「[Opus 5.6] passed on by somebody who was given it is not among them.」
func (k Kept) GivenBy(by, what string) []Line {
	var holding []Line
	for _, line := range k.given {
		if line.By == by && line.Of == by && line.What == what && k.Holds(line) == nil {
			holding = append(holding, line)
		}
	}
	return holding
}
