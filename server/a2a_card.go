package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	a2asdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2acompat/a2av0"
	"github.com/a2aproject/a2a-go/v2/a2acrypto"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/nodedid"
	"github.com/teranos/QNTX/internal/version"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/reach"
	"github.com/teranos/QNTX/server/sigil"
	"github.com/teranos/QNTX/server/syscap"
	errors "github.com/teranos/sacred-error"
)

// agentCardPath is where an agent that has never seen the node finds it
// (§8.2, §14.3).
const agentCardPath = "/.well-known/agent-card.json"

// agentCardSigna is the signa the public card shows, in this order, the ones
// of these that are signa:
// "Namespaces, MCP, Plugins, Attestations, Staand, i, mail, access tokens"
var agentCardSigna = []string{"namespaces", "plugins", "staands", "i", "mail"}

// nodeExtensionURI names the extension that carries what the AgentCard has no
// field for: the node's DID, its health and what this build can do.
const nodeExtensionURI = "https://github.com/teranos/QNTX/blob/main/docs/adr/ADR-039-sigils.md#the-node-extension-v1"

// cardBase is the card without its skills: what am.toml says of the node, the
// ways it is reached, and the node extension.
func (s *QNTXServer) cardBase(r *http.Request) agentCard {
	return agentCard{
		Name:        appcfg.GetString("node.name"),
		Description: appcfg.GetString("node.description"),
		Version:     version.VersionTag,
		Node:        nodeURL(r),
		GRPC:        appcfg.GetString("a2a.grpc"),
		// "Implement default output types": what the node gives is JSON,
		// everywhere, and the Node Agent's text is its skill's own.
		OutputModes: cardModes,
		Skills:      []cardSkill{},
		Extensions:  []a2asdk.AgentExtension{s.nodeExtension(r)},
		Session:     auth.SessionCookie,
	}
}

// nodeExtension is the node's DID, the origin a request signed for it names,
// its health as /health says it, its
// system capabilities as am syscap says them, and where its MCP answers.
func (s *QNTXServer) nodeExtension(r *http.Request) a2asdk.AgentExtension {
	params := map[string]any{}
	if node, held := s.nodeKey(); held {
		params["did"] = node.DID
	}
	// "The Node should state their own name right?"
	// 「[Opus 5.5] The card's name is the node's; origin is what a request signed for this node names.」
	if s.authHandler != nil {
		params["origin"] = s.authHandler.PublicOrigin()
	}
	_, params["health"] = s.health(r.Context())
	// "it lets agents figure out MCP surface amongst other things"
	params["mcp"] = map[string]any{"url": nodeURL(r) + "/mcp", "protocolVersion": mcpProtocolVersion}
	// "make K announce itself"
	// 「[Opus 5.6] What this node keeps for its peers, which hear it here (keeps.go).」
	if kept := s.keeps(); len(kept) > 0 {
		params["keeps"] = anyOf(kept)
	}
	// A Struct takes JSON's values, so the capabilities go through JSON.
	if raw, err := json.Marshal(syscap.Get(s.store)); err == nil {
		var capabilities map[string]any
		if json.Unmarshal(raw, &capabilities) == nil {
			params["syscap"] = capabilities
		}
	}
	return a2asdk.AgentExtension{
		URI:         nodeExtensionURI,
		Description: governance.Say("a2a-card"),
		Params:      params,
	}
}

// nodeKey is the node's own identity, when it holds one: its DID, and the key
// that signs as it.
func (s *QNTXServer) nodeKey() (*nodedid.Handler, bool) {
	if s.nodeDID != nil && s.nodeDID.DID != "" {
		return s.nodeDID, true
	}
	return nil, false
}

// skillOf is a signum as a skill. Its id is the signum. The Node Agent is what
// a message sent to the node reaches, and it takes and gives turnModes.
func skillOf(signum *protocol.Signum) cardSkill {
	skill := cardSkill{ID: signum.GetName(), Name: signum.GetName(), Description: signum.GetDescription(), Tags: signum.GetTags()}
	if signum.GetName() == nodeAgentSignumName {
		skill.Modes = turnModes
	}
	return skill
}

// a2aCard is the card the node can give the caller of r, with a skill per
// signum the caller reaches over A2A (ADR-039). GetExtendedAgentCard answers
// it (§3.1.11), and am node shows it.
func (s *QNTXServer) a2aCard(r *http.Request) agentCard {
	admitted, known := auth.AdmissionFrom(r.Context())
	return s.a2aCardOf(r, admitted, known)
}

// a2aCardOf is a2aCard for a caller already read off r.
func (s *QNTXServer) a2aCardOf(r *http.Request, admitted auth.Admission, known bool) agentCard {
	card := s.cardBase(r)
	for _, signum := range s.checkedSigna() {
		// "make am the card, not a skill on it": the Agent Card describes the
		// node, and a skill is a capability the node can perform.
		if signum.GetName() == amSignumName {
			continue
		}
		reached := false
		for _, sigil := range signum.GetSigils() {
			held := heldBy{signum: signum.GetName(), sigil: sigil}
			if !onSurface(sigil, reach.OverA2A) {
				continue
			}
			if reaching, anyone := s.reachingOver(reach.OverA2A, held); offeredTo(admitted, known, reaching, anyone) {
				reached = true
				break
			}
		}
		if !reached {
			continue
		}
		card.Skills = append(card.Skills, skillOf(signum.Signum))
	}
	return card
}

// publicCard is the card at agentCardPath, read by somebody the node does not
// know: the signa agentCardSigna names, each saying it takes the bearer token.
func (s *QNTXServer) publicCard(r *http.Request) agentCard {
	card := s.cardBase(r)
	held := s.checkedSigna()
	for _, name := range agentCardSigna {
		at := slices.IndexFunc(held, func(signum sigil.Signum) bool { return signum.GetName() == name })
		if at < 0 {
			continue
		}
		skill := skillOf(held[at].Signum)
		skill.Bearer = true
		card.Skills = append(card.Skills, skill)
	}
	return card
}

// HandleAgentCard serves the public card: a2a-go's card handler, the card
// signed with the node's own key (§8.4) by a2a-go's signed card producer.
func (s *QNTXServer) HandleAgentCard(w http.ResponseWriter, r *http.Request) {
	cardCached(a2asrv.NewAgentCardHandler(cardIn03And10{s: s, card: s.publicCard(r).sdk()})).ServeHTTP(w, r)
}

// cardIn03And10 is a card both versions read: 1.0's as a2a-go writes it, and
// 0.3's as a2av0 writes it, merged key by key, each version's reader taking its
// own keys and passing over the other's. a2av0's own union writes the security
// schemes in 0.3's shape alone, which a2a-go's 1.0 reader refuses. It is signed
// as written, since a card is verified over the bytes it is served as.
type cardIn03And10 struct {
	s    *QNTXServer
	card *a2asdk.AgentCard
}

func (c cardIn03And10) Card(ctx context.Context) (*a2asdk.AgentCard, error) {
	return c.s.signedCard(ctx, c.card)
}

func (c cardIn03And10) CardJSON(ctx context.Context) ([]byte, error) {
	in10, err := json.Marshal(c.card)
	if err != nil {
		return nil, errors.Wrap(err, "the card was not written in 1.0")
	}
	// 「[Opus 5.5] A client that speaks 0.3 alone reads where to go from url and」
	// 「[Opus 5.5] preferredTransport, which a2av0 takes from the first interface: 0.3's」
	// 「[Opus 5.5] stand first in what it is given, or 0.3 would be sent to 1.0.」
	for03 := *c.card
	for03.SupportedInterfaces = slices.Clone(c.card.SupportedInterfaces)
	slices.SortStableFunc(for03.SupportedInterfaces, func(a, b *a2asdk.AgentInterface) int {
		return boolOrder(b.ProtocolVersion == a2av0.Version) - boolOrder(a.ProtocolVersion == a2av0.Version)
	})
	in03, err := a2av0.NewStaticAgentCardProducer(&for03).(a2asrv.AgentCardJSONProducer).CardJSON(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "the card was not written in 0.3")
	}
	var held10, held03 any
	if err := json.Unmarshal(in10, &held10); err != nil {
		return nil, errors.Wrap(err, "the card written in 1.0 did not read back")
	}
	if err := json.Unmarshal(in03, &held03); err != nil {
		return nil, errors.Wrap(err, "the card written in 0.3 did not read back")
	}
	union, isObject := merged(held10, held03).(map[string]any)
	if !isObject {
		return nil, errors.New("the card is no JSON object")
	}
	delete(union, "signatures")
	raw, err := json.Marshal(union)
	if err != nil {
		return nil, errors.Wrap(err, "the card in 0.3 and 1.0 was not written")
	}
	signers, err := c.s.cardSigners(ctx)
	if err != nil {
		return nil, err
	}
	sigs := []*a2asdk.AgentCardSignature{}
	for _, signer := range signers {
		sig, err := signer.Sign(ctx, raw)
		if err != nil {
			return nil, errors.Wrap(err, "the card was not signed")
		}
		sigs = append(sigs, sig)
	}
	union["signatures"] = sigs
	return json.Marshal(union)
}

// 「[Opus 5.5] boolOrder is true as 1 and false as 0, to sort what is true first by.」
func boolOrder(b bool) int {
	if b {
		return 1
	}
	return 0
}

// merged is a and b as one JSON value: objects key by key, arrays of one
// length item by item, and a where both hold something else.
func merged(a, b any) any {
	switch inA := a.(type) {
	case map[string]any:
		inB, isObject := b.(map[string]any)
		if !isObject {
			return a
		}
		both := make(map[string]any, len(inA)+len(inB))
		for key, value := range inB {
			both[key] = value
		}
		for key, value := range inA {
			if fromB, held := inB[key]; held {
				value = merged(value, fromB)
			}
			both[key] = value
		}
		return both
	case []any:
		inB, isArray := b.([]any)
		if !isArray || len(inB) != len(inA) {
			return a
		}
		both := make([]any, len(inA))
		for i := range inA {
			both[i] = merged(inA[i], inB[i])
		}
		return both
	}
	return a
}

// cardMaxAge is how long a client keeps the public card: short, because health
// is on the card (§8.6.1).
const cardMaxAge = "60"

// cardCached is the card a2a-go's handler answers, with how a client caches it:
// a strong ETag of the card it would be sent, and 304 when it holds that one.
func cardCached(handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			handler.ServeHTTP(w, r)
			return
		}
		held := &cardHeld{header: http.Header{}, status: http.StatusOK}
		handler.ServeHTTP(held, r)
		for name, values := range held.header {
			w.Header()[name] = values
		}
		if held.status != http.StatusOK {
			w.WriteHeader(held.status)
			_, _ = w.Write(held.body.Bytes())
			return
		}
		sum := sha256.Sum256(held.body.Bytes())
		etag := `"` + hex.EncodeToString(sum[:]) + `"`
		w.Header().Set("Cache-Control", "public, max-age="+cardMaxAge)
		w.Header().Set("ETag", etag)
		if etagMatches(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(held.body.Bytes())
	})
}

// cardHeld is what a2a-go's card handler answered, held until how it is
// cached is known.
type cardHeld struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (c *cardHeld) Header() http.Header         { return c.header }
func (c *cardHeld) Write(b []byte) (int, error) { return c.body.Write(b) }
func (c *cardHeld) WriteHeader(status int)      { c.status = status }

// etagMatches is If-None-Match against one strong ETag (RFC 9110 §13.1.2): a
// list of tags, a weak one compared by its opaque part, or *.
func etagMatches(header, etag string) bool {
	for _, tag := range strings.Split(header, ",") {
		tag = strings.TrimPrefix(strings.TrimSpace(tag), "W/")
		if tag == "*" || tag == etag {
			return true
		}
	}
	return false
}

// cardSigners is the node's own key, under the key id its DID document names
// it by, so whoever holds the node's did:key holds what verifies its cards.
func (s *QNTXServer) cardSigners(context.Context) ([]*a2acrypto.Signer, error) {
	node, held := s.nodeKey()
	if !held {
		return nil, errors.New("a card is signed with the node's key, and this node holds none")
	}
	signer, err := a2acrypto.NewSigner(a2acrypto.SignerConfig{PrivateKey: node.PrivateKey, KeyID: node.KeyID()})
	if err != nil {
		return nil, errors.Wrap(err, "the node's key signs no card")
	}
	return []*a2acrypto.Signer{signer}, nil
}

// signedCard is card signed with the node's key, as a2a-go's signed card
// producer signs the public one.
func (s *QNTXServer) signedCard(ctx context.Context, card *a2asdk.AgentCard) (*a2asdk.AgentCard, error) {
	return a2asrv.NewSignedCardProducer(a2asrv.AgentCardProducerFn(func(context.Context) (*a2asdk.AgentCard, error) {
		return card, nil
	}), s.cardSigners).Card(ctx)
}

// mcpProtocolVersion is the newest MCP the go-sdk this node is built with
// speaks, which a client asking for the newest is answered in. The SDK keeps it
// unexported, so TestTheCardNamesTheMCPTheNodeSpeaks holds it to a handshake.
const mcpProtocolVersion = "2026-07-28"

// nodeURL is the node as the caller of r reached it.
func nodeURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// cardSkill is one signum as A2A sees it: "On the Agent Card a signum is
// described as an AgentSkill" (ADR-039).
type cardSkill struct {
	ID, Name, Description string
	Tags                  []string
	// Bearer says calling the skill takes the node's bearer token, for a card
	// that shows a skill to whoever reads it.
	Bearer bool
	// Modes is the media types the skill takes and gives, in place of the
	// card's; nil holds the card's.
	Modes []string
}

// cardModes is the media types the node takes and gives: JSON, everywhere.
var cardModes = []string{"application/json"}

// agentCard is what the node can say of itself to one caller.
type agentCard struct {
	Name, Description, Version string
	// 「[Opus 5.5] Node is the node as the caller reached it, beneath which each version」
	// 「[Opus 5.5] is mounted (a2aSpoken), and Tenant the agent behind it.」
	Node, Tenant string
	// GRPC is where A2A over gRPC is reached, as am.toml's a2a.grpc names it
	// (host:port): the node serves it on its own port, and whether its front
	// door passes HTTP/2 is the deployment's to say. Empty lists none.
	GRPC string
	// OutputModes is the card's default output modes, which a skill's Modes
	// override.
	OutputModes []string
	Skills      []cardSkill
	Extensions  []a2asdk.AgentExtension
	// Session is the cookie a person's passkey session is carried in, which
	// the node admits as it admits the bearer token.
	Session string
}

// 「[Opus 5.5] sdk is the card as a2a-go's AgentCard, reached at each version and binding」
// 「[Opus 5.5] a2aSpoken holds (interfacesOf).」
func (c agentCard) sdk() *a2asdk.AgentCard {
	bearer := a2asdk.SecurityRequirements{"bearer": {}}
	card := &a2asdk.AgentCard{
		Name: c.Name, Description: c.Description, Version: c.Version,
		SupportedInterfaces:  interfacesOf(c.Node, c.GRPC, c.Tenant),
		Capabilities:         a2asdk.AgentCapabilities{Streaming: true, PushNotifications: true, ExtendedAgentCard: true, Extensions: c.Extensions},
		SecuritySchemes:      a2asdk.NamedSecuritySchemes{"bearer": a2asdk.HTTPAuthSecurityScheme{Scheme: "Bearer"}},
		SecurityRequirements: a2asdk.SecurityRequirementsOptions{bearer},
		DefaultInputModes:    cardModes,
		DefaultOutputModes:   c.OutputModes,
		Skills:               []a2asdk.AgentSkill{},
	}
	if c.Session != "" {
		card.SecuritySchemes["session"] = a2asdk.APIKeySecurityScheme{Description: "A person's passkey session", Location: a2asdk.APIKeySecuritySchemeLocationCookie, Name: c.Session}
		card.SecurityRequirements = append(card.SecurityRequirements, a2asdk.SecurityRequirements{"session": {}})
	}
	for _, skill := range c.Skills {
		tags := skill.Tags
		if tags == nil {
			tags = []string{}
		}
		held := a2asdk.AgentSkill{ID: skill.ID, Name: skill.Name, Description: skill.Description, Tags: tags, InputModes: skill.Modes, OutputModes: skill.Modes}
		if skill.Bearer {
			held.SecurityRequirements = a2asdk.SecurityRequirementsOptions{bearer}
		}
		card.Skills = append(card.Skills, held)
	}
	return card
}

// cardJSON is the card as a2a-go writes it.
func cardJSON(card *a2asdk.AgentCard) (json.RawMessage, error) {
	raw, err := json.Marshal(card)
	return raw, errors.Wrap(err, "the card did not marshal")
}
