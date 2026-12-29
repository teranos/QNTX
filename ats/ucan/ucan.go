// 「[Opus 5.6] Package ucan reads a line that came as a UCAN delegation, and says whether it holds.」
//
// "so we keep the attestation model"
// "but we interop with UCAN with our DSL"
//
// 「[Opus 5.6] ALICE is read of ROBERT by BOB: aud is cmd of sub by iss. The bytes are what was signed and the」
// 「[Opus 5.6] line is read out of them, so whoever relies on a line kept from one reads the bytes again (FromAs).」
package ucan

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/ipfs/go-cid"
	"github.com/ipld/go-ipld-prime"
	"github.com/ipld/go-ipld-prime/codec/dagcbor"
	"github.com/ipld/go-ipld-prime/codec/dagjson"
	"github.com/ipld/go-ipld-prime/datamodel"
	cidlink "github.com/ipld/go-ipld-prime/linking/cid"
	"github.com/ucan-wg/go-did-it/crypto"
	"github.com/ucan-wg/go-did-it/crypto/ed25519"
	_ "github.com/ucan-wg/go-did-it/verifiers/did-key" // 「[Opus 5.6] A did:key is read by this.」
	"github.com/ucan-wg/go-ucan/pkg/meta"
	"github.com/ucan-wg/go-ucan/token"
	"github.com/ucan-wg/go-ucan/token/delegation"
	"github.com/ucan-wg/go-ucan/token/invocation"

	"github.com/teranos/QNTX/ats/types"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] Every key here is ed25519, as every did:key in QNTX is. A P-256 signature has a second form that」
// 「[Opus 5.6] verifies too, and with it a second CID that no revocation names.」
func init() { crypto.Register(ed25519.KeyType()) }

const (
	// 「[Opus 5.6] Source is the source of a line that came as a UCAN.」
	Source = types.SourceUCAN
	// 「[Opus 5.6] Revokes is the predicate of a line that takes a delegation back.」
	Revokes = "ucan/revoke"

	attributeBytes     = "ucan"
	attributeBroughtBy = "brought_by"
	attributeSentAlong = "sent_along"
)

var (
	// 「[Opus 5.6] ErrUnread is bytes that are no UCAN, or one its issuer did not sign.」
	ErrUnread = errors.New("this is no UCAN signed by its issuer")
	// 「[Opus 5.6] ErrNotALine is a UCAN that says what a line does not.」
	ErrNotALine = errors.New("this UCAN says what a line does not")
	// 「[Opus 5.6] ErrNotItsUCAN is a kept line that says something else than the UCAN beside it.」
	ErrNotItsUCAN = errors.New("the line does not say what its UCAN says")
)

// 「[Opus 5.6] Line is one line, with the UCAN it came as.」
type Line struct {
	// 「[Opus 5.6] ID is the CID of the bytes: brought twice, it is one line.」
	ID string
	// 「[Opus 5.6] Is, What, Of and By are the line read out loud: Is is What of Of by By.」
	// 「[Opus 5.6] On a line that takes a delegation back, Is is the CID of that delegation.」
	Is, What, Of, By string

	// 「[Opus 5.6] sentAlong is meta: words the signer put beside the line. By says who relayed them, and not whose」
	// 「[Opus 5.6] they are, so they are kept apart from what the line says.」
	sentAlong map[string]any

	bytes []byte
	cid   cid.Cid
	// 「[Opus 5.6] given is the delegation; nil on a line that takes one back.」
	given *delegation.Token
}

// 「[Opus 5.6] Read is the line sealed says, once its issuer signed it.」
func Read(sealed []byte) (Line, error) {
	if err := asEncoded(sealed); err != nil {
		return Line{}, err
	}
	read, id, err := token.FromSealed(sealed)
	if err != nil {
		return Line{}, errors.WithSecondaryError(errors.Wrapf(ErrUnread, "%v", err), err)
	}
	line := Line{ID: id.String(), bytes: sealed, cid: id}
	switch said := read.(type) {
	case *delegation.Token:
		if line.sentAlong, err = beside(said.Meta()); err != nil {
			return Line{}, err
		}
		return line.givenAs(said)
	case *invocation.Token:
		if line.sentAlong, err = beside(said.Meta()); err != nil {
			return Line{}, err
		}
		return line.takenBack(said)
	}
	return Line{}, errors.Wrapf(ErrNotALine, "it is a %T", read)
}

// 「[Opus 5.6] beside is meta as an attribute is: what JSON has no word for is said as DAG-JSON says it.」
func beside(said meta.ReadOnly) (map[string]any, error) {
	if said.Len() == 0 {
		return nil, nil
	}
	along := map[string]any{}
	for name, node := range said.Iter() {
		text, err := ipld.Encode(node, dagjson.Encode)
		if err != nil {
			return nil, errors.WithSecondaryError(errors.Wrapf(ErrNotALine, "what it sends along as %q is not said in JSON: %v", name, err), err)
		}
		var value any
		if err := json.Unmarshal(text, &value); err != nil {
			return nil, errors.WithSecondaryError(errors.Wrapf(ErrNotALine, "what it sends along as %q is not said in JSON: %v", name, err), err)
		}
		along[name] = value
	}
	return along, nil
}

// 「[Opus 5.6] asEncoded refuses bytes that are not the one DAG-CBOR encoding of a signature and what it signs. A」
// 「[Opus 5.6] revocation names the CID, which is over the bytes: written another way, or with more in the list than」
// 「[Opus 5.6] those two, a delegation taken back would hold again.」
func asEncoded(sealed []byte) error {
	node, err := ipld.Decode(sealed, dagcbor.Decode)
	if err != nil {
		return errors.WithSecondaryError(errors.Wrapf(ErrUnread, "%v", err), err)
	}
	if node.Kind() != datamodel.Kind_List || node.Length() != 2 {
		return errors.Wrap(ErrUnread, "it is not a signature and what it signs")
	}
	again, err := ipld.Encode(node, dagcbor.Encode)
	if err != nil {
		return errors.WithSecondaryError(errors.Wrapf(ErrUnread, "%v", err), err)
	}
	if !bytes.Equal(sealed, again) {
		return errors.Wrap(ErrUnread, "it is not in the one encoding DAG-CBOR has for it")
	}
	return nil
}

func (l Line) givenAs(said *delegation.Token) (Line, error) {
	if said.IsPowerline() {
		return Line{}, errors.Wrap(ErrNotALine, "it names nobody it is of")
	}
	if len(said.Policy()) > 0 {
		return Line{}, errors.Wrapf(ErrNotALine, "it has a policy: %s", said.Policy())
	}
	what := strings.TrimPrefix(said.Command().String(), "/")
	if what == "" {
		return Line{}, errors.Wrap(ErrNotALine, "it gives every command, and names none")
	}
	l.Is, l.What, l.Of, l.By = said.Audience().String(), what, said.Subject().String(), said.Issuer().String()
	l.given = said
	return l, nil
}

func (l Line) takenBack(said *invocation.Token) (Line, error) {
	what := strings.TrimPrefix(said.Command().String(), "/")
	if what != Revokes {
		return Line{}, errors.Wrapf(ErrNotALine, "it asks for %s, and says nothing to keep", what)
	}
	node, err := said.Arguments().GetNode("revoke")
	if err != nil {
		return Line{}, errors.WithSecondaryError(errors.Wrap(ErrNotALine, "it names no delegation to take back"), err)
	}
	link, err := node.AsLink()
	if err != nil {
		return Line{}, errors.WithSecondaryError(errors.Wrap(ErrNotALine, "what it takes back is no CID"), err)
	}
	named, ok := link.(cidlink.Link)
	if !ok {
		return Line{}, errors.Wrapf(ErrNotALine, "what it takes back is a %T, and no CID", link)
	}
	l.Is, l.What, l.Of, l.By = named.Cid.String(), what, said.Subject().String(), said.Issuer().String()
	return l, nil
}

// 「[Opus 5.6] TakesBack says whether the line takes a delegation back.」
func (l Line) TakesBack() bool { return l.given == nil }

// 「[Opus 5.6] Ended says whether the line is past its end. What is taken back stays taken back.」
func (l Line) Ended(at time.Time) bool {
	return l.given != nil && l.given.Expiration() != nil && at.After(*l.given.Expiration())
}

// 「[Opus 5.6] As is the line as it is kept: by the key that signed the UCAN, with the UCAN beside it and who brought it.」
//
// 「[Opus 5.6] At is when it was brought. A delegation does not say when it was made, so that time decides nothing.」
func (l Line) As(broughtBy string, at time.Time) *types.As {
	attributes := map[string]any{
		attributeBytes:     base64.StdEncoding.EncodeToString(l.bytes),
		attributeBroughtBy: broughtBy,
	}
	if len(l.sentAlong) > 0 {
		attributes[attributeSentAlong] = l.sentAlong
	}
	return &types.As{
		ID:         l.ID,
		Subjects:   []string{l.Is},
		Predicates: []string{l.What},
		Contexts:   []string{l.Of},
		Actors:     []string{l.By},
		Timestamp:  at,
		CreatedAt:  at,
		Source:     Source,
		Attributes: attributes,
	}
}

// 「[Opus 5.6] FromAs reads a kept line again from its bytes, and false is one that came as no UCAN.」
//
// 「[Opus 5.6] Anyone who may write an attestation can write that attribute, under a word that is theirs to write.」
// 「[Opus 5.6] So a line counts only when it says what its UCAN says: whoever wrote it might write that word.」
func FromAs(as *types.As) (Line, bool, error) {
	held, ok := as.Attributes[attributeBytes]
	if !ok {
		return Line{}, false, nil
	}
	text, ok := held.(string)
	if !ok {
		return Line{}, true, errors.Wrapf(ErrUnread, "%s keeps a %T as its UCAN", as.ID, held)
	}
	sealed, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return Line{}, true, errors.WithSecondaryError(errors.Wrapf(ErrUnread, "the UCAN of %s is no base64", as.ID), err)
	}
	line, err := Read(sealed)
	if err != nil {
		return Line{}, true, errors.Wrapf(err, "the UCAN of %s", as.ID)
	}
	if as.ID != line.ID || as.Source != Source ||
		!slices.Equal(as.Subjects, []string{line.Is}) || !slices.Equal(as.Predicates, []string{line.What}) ||
		!slices.Equal(as.Contexts, []string{line.Of}) || !slices.Equal(as.Actors, []string{line.By}) {
		return Line{}, true, errors.Wrapf(ErrNotItsUCAN, "%s keeps the UCAN %s", as.ID, line.ID)
	}
	return line, true, nil
}
