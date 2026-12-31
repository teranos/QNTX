package auth

import (
	"context"
	"net/url"
	"time"

	"github.com/ory/fosite"
	errors "github.com/teranos/sacred-error"
)

// A client is a door. A door in am.toml is answered by the origin
// it was named after; a client is answered by its DID, and what it answers is
// where its codes go — written by the same hand at minting. returnableTo
// sends somebody only where am.toml already said; returnableToClient sends a
// code only where the record already said.

type Client struct {
	// DID is the client id: the token's own did:key.
	DID   string
	Label string
	// MintedBy is who wrote the door, the way ROOT writes one in am.toml.
	MintedBy string
	// Namespaces are where a token issued through it acts: the door a client
	// was minted at, or the namespaces a peer serves.
	Namespaces    []string
	ReturnAddress string
	// Instructions is what the connector's MCP server tells the agent on
	// initialize (ADR-038).
	//
	// "guide your agent is easy to add"
	Instructions string
	// Root is ROOT's client for the node's MCP server (ADR-038).
	//
	// "but i want a MCP specifically for the Node, only for ROOT"
	Root bool
	// Origin is where a peer answers, which requests for it are carried to.
	Origin *url.URL
	// Node is a peer nodes.peers declares by its did:key.
	Node bool
}

// clientByDID is the live client this DID names, or false. A revoked or
// expired client is not a door, and is refused here rather than at the token
// endpoint.
//
// 「[Fable 5.2] It is asked on every request a key signs (admissionOf), a session's own key」
// 「[Fable 5.2] among them, which names no client. So the store is asked for the client by」
// 「[Fable 5.2] its DID and the list is not read: read whole for each, it was what q spent」
// 「[Fable 5.2] its CPU on until it starved (2026-11-13, QNTX #1715). A store that cannot」
// 「[Fable 5.2] find one by its DID is listed, as before.」
func (h *Handler) clientByDID(did string) (Client, bool) {
	if node, declared := h.nodes[did]; declared {
		return node, true
	}
	if h.tokens == nil || did == "" {
		return Client{}, false
	}
	var listed []TokenInfo
	if indexed, finds := h.tokens.(findsClients); finds {
		found, held := indexed.ClientByDID(did)
		if !held {
			return Client{}, false
		}
		listed = []TokenInfo{found}
	} else {
		all, err := h.tokens.List()
		if err != nil {
			h.logger.Errorw("could not list tokens, so no client answers", "did", did, "error", err)
			return Client{}, false
		}
		listed = all
	}
	for _, t := range listed {
		if t.DID != did || t.Level != LevelOAuth {
			continue
		}
		if t.RevokedAt != nil || expiredAt(t.ExpiresAt) {
			return Client{}, false
		}
		// Where it acts is the first the record names, and nowhere when it
		// names none.
		var namespaces []string
		if len(t.Namespaces) > 0 {
			namespaces = []string{t.Namespaces[0]}
		}
		return Client{
			DID:           t.DID,
			Label:         t.Label,
			MintedBy:      t.MintedBy,
			Namespaces:    namespaces,
			ReturnAddress: t.ReturnAddress,
			Instructions:  t.Instructions,
			Root:          t.Root,
		}, true
	}
	return Client{}, false
}

// 「[Fable 5.2] findsClients is a TokenStore that finds the client a DID names without listing」
// 「[Fable 5.2] every token. The operational table is one; a store that is not is listed.」
type findsClients interface {
	ClientByDID(did string) (TokenInfo, bool)
}

// ConnectorInstructions is what a connector's MCP server tells the agent on
// 「[Fable 5.2] initialize: the instructions on the client it was minted through, what the」
// 「[Fable 5.2] issuer said of a connector it keeps itself, and none for a DID neither」
// 「[Fable 5.2] answers to.」
func (h *Handler) ConnectorInstructions(clientDID string) string {
	client, ok := h.clientByDID(clientDID)
	if !ok {
		return h.issued.toldTo(clientDID)
	}
	return client.Instructions
}

// expiredAt is whether an RFC3339 expiry has passed. An expiry that does not
// read is treated as passed: a token whose lifetime cannot be read is not one
// to send a code to.
func expiredAt(expiresAt *string) bool {
	if expiresAt == nil || *expiresAt == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, *expiresAt)
	if err != nil {
		return true
	}
	return !t.After(time.Now())
}

// returnableToClient is whether this client may be sent a code at this
// address: the one written on it, whole. Same rule as returnableTo, one
// record down — a place this node sends a code only if minting already said so.
func (h *Handler) returnableToClient(did, address string) (Client, bool) {
	found, ok := h.clientByDID(did)
	if !ok || address == "" || found.ReturnAddress != address {
		return Client{}, false
	}
	return found, true
}

// ClientDoors is the door lookup as fosite asks it: which client this id
// names, and where it may be sent a code.
type ClientDoors struct {
	h *Handler
}

func (h *Handler) ClientDoors() ClientDoors { return ClientDoors{h: h} }

var _ fosite.ClientManager = ClientDoors{}

// GetClient answers a live client by its DID. Its one return address is the
// only redirect it may name; a code goes to one place, and it is the place
// the record says.
//
// No secret is hashed into this record. What a client presents at the token
// endpoint is looked up by its hash the way every token is (ClientSecrets),
// so the "hashed secret" fosite hands back to be compared is the DID: the
// token the secret resolves to has to be this client.
func (d ClientDoors) GetClient(_ context.Context, id string) (fosite.Client, error) {
	found, ok := d.h.clientByDID(id)
	if !ok {
		return nil, errors.WithStack(fosite.ErrNotFound.WithHintf("no client answers to %s", id))
	}
	return clientFor(found), nil
}

// ClientSecrets is fosite's secrets hasher over the token store. A client's
// secret is the raw token it was minted as (admission.go, LevelOAuth), so
// checking it is the lookup every bearer gets: hash it, resolve it, and the
// live token it resolves to must be a client with the DID being compared.
// Revoking the client is what makes its secret stop working.
type ClientSecrets struct {
	h *Handler
}

func (h *Handler) ClientSecrets() ClientSecrets { return ClientSecrets{h: h} }

var _ fosite.Hasher = ClientSecrets{}

func (c ClientSecrets) Compare(_ context.Context, hash, secret []byte) error {
	did := string(hash)
	if c.h.tokens == nil || len(secret) == 0 {
		return errors.Newf("no secret was presented for client %s", did)
	}
	grant, ok := c.h.tokens.Lookup(sha256Hex(string(secret)))
	if !ok {
		return errors.Newf("the secret presented for client %s is not a live token", did)
	}
	if grant.Level != LevelOAuth || grant.DID != did {
		return errors.Newf("the secret presented for client %s is a %s token named %s, not this client", did, grant.Level, grant.DID)
	}
	return nil
}

// Hash is the form of a secret the store keeps, for the interface's sake.
// Nothing calls it: a client's secret is hashed where it is minted.
func (ClientSecrets) Hash(_ context.Context, secret []byte) ([]byte, error) {
	return []byte(sha256Hex(string(secret))), nil
}

// ClientAssertionJWTValid refuses: a client presents its secret, the raw
// token it was minted as, and nothing else names it.
func (ClientDoors) ClientAssertionJWTValid(_ context.Context, jti string) error {
	return errors.WithStack(fosite.ErrInvalidClient.WithHintf(
		"a client presents its secret; a JWT assertion (jti %s) does not name one", jti))
}

func (ClientDoors) SetClientAssertionJWT(_ context.Context, jti string, _ time.Time) error {
	return errors.WithStack(fosite.ErrInvalidClient.WithHintf(
		"a client presents its secret; a JWT assertion (jti %s) does not name one", jti))
}
