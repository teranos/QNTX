package server

import (
	"context"
	"crypto/ed25519"
	_ "embed"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"

	connect "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/teranos/QNTX/internal/access"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/parity"
	"github.com/teranos/QNTX/server/sigil"
	rnsv1 "github.com/teranos/ios-common/rns/v1"
	"github.com/teranos/ios-common/rns/v1/rnsv1connect"
	errors "github.com/teranos/sacred-error"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// "this will need to be a QNTX Signum, so very likely is that Agents would actually bbe using that more than the actual D cli, but the cli is still usefull for reference i would say"
//
// "it would be practically the same thing, but for agents able to reach the QNTX Node."
//
// "but this signum is based on the RNS contract"
//
// "1. agents"
//
// 「[Opus 5.5] Each sigil is a call of the contract's ActivityService」
// 「[Opus 5.5] (teranos/ios-common proto/rns/v1/rns.proto): its name, what it takes and」
// 「[Opus 5.5] what it answers are the contract's, and its generated client speaks it.」
// 「[Opus 5.5] Each agent is its own caller, signing with a key the node derives for it.」

//go:embed rns.says.json
var rnsSaysJSON []byte

// 「[Opus 5.5] rnsSays is what the contract says of each message, field and method, as」
// 「[Opus 5.5] make says read it from the generated Go.」
var rnsSays = sync.OnceValues(func() (map[string]string, error) {
	says := map[string]string{}
	if err := json.Unmarshal(rnsSaysJSON, &says); err != nil {
		return nil, errors.Wrap(err, "rns.says.json did not read")
	}
	// 「[Opus 5.5] What each response's fields give is said where the node reads what a sigil gives.」
	parity.AlsoSays(says)
	return says, nil
})

// 「[Opus 5.5] rnsCall is one call of ActivityService, spoken through the contract's client.」
type rnsCall struct {
	rpc string
	// 「[Opus 5.5] request is the call's request, empty, to be read into.」
	request func() proto.Message
	call    func(context.Context, rnsv1connect.ActivityServiceClient, proto.Message) (proto.Message, error)
}

// 「[Opus 5.5] rnsCalls are ActivityService's calls, in the contract's order.」
var rnsCalls = []rnsCall{
	rnsSpeaks("Start", rnsv1connect.ActivityServiceClient.Start),
	rnsSpeaks("Feed", rnsv1connect.ActivityServiceClient.Feed),
	rnsSpeaks("Ask", rnsv1connect.ActivityServiceClient.Ask),
	rnsSpeaks("Answer", rnsv1connect.ActivityServiceClient.Answer),
	rnsSpeaks("End", rnsv1connect.ActivityServiceClient.End),
}

// 「[Opus 5.5] rnsSpeaks is the call that reads its request into In and speaks it with call.」
func rnsSpeaks[T any, In interface {
	*T
	proto.Message
}, Out proto.Message](rpc string, call func(rnsv1connect.ActivityServiceClient, context.Context, In) (Out, error)) rnsCall {
	return rnsCall{
		rpc:     rpc,
		request: func() proto.Message { return In(new(T)) },
		call: func(ctx context.Context, client rnsv1connect.ActivityServiceClient, m proto.Message) (proto.Message, error) {
			return call(client, ctx, m.(In))
		},
	}
}

// 「[Opus 5.5] rnsPurpose is what an agent's key for the service is derived for: one」
// 「[Opus 5.5] purpose per agent, by its own DID.」
const rnsPurpose = "rns:"

// 「[Opus 5.5] rnsSignum is ActivityService's calls, each a sigil as the contract states it.」
func (s *QNTXServer) rnsSignum() (sigil.Signum, error) {
	says, err := rnsSays()
	if err != nil {
		return sigil.Signum{}, err
	}
	service := rnsv1.File_rns_v1_rns_proto.Services().ByName("ActivityService")
	if service == nil {
		return sigil.Signum{}, errors.New("the contract holds no ActivityService")
	}
	signum := &protocol.Signum{
		Name: "rns",
		// 「[Opus 5.5] The contract's words of ActivityService, which its generated Go does not keep.」
		Description: governance.Say("rns"),
		Tags:        []string{"agent", "rns"},
	}
	answers := map[string]sigil.Answer{}
	for _, call := range rnsCalls {
		method := service.Methods().ByName(protoreflect.Name(call.rpc))
		if method == nil {
			return sigil.Signum{}, errors.Newf("the contract's ActivityService has no %s", call.rpc)
		}
		signum.Sigils = append(signum.Sigils, &protocol.Sigil{
			Name:   call.rpc,
			Does:   says[string(method.FullName())],
			Takes:  rnsTakes(method, says),
			Answer: string(method.Output().FullName()),
			Http:   &protocol.Endpoint{Method: http.MethodPost, Path: "/api/rns/" + call.rpc},
		})
		answers[call.rpc] = s.rnsCalled(call, method.Input())
	}
	return sigil.Signum{Signum: signum, Answers: answers}, nil
}

// 「[Opus 5.5] rnsTakes is what a call takes: the fields of its request as the contract」
// 「[Opus 5.5] says them. A field the contract says nothing of where it is says it where」
// 「[Opus 5.5] Start takes it: activity is the caller's name for it in every call.」
func rnsTakes(method protoreflect.MethodDescriptor, says map[string]string) []*protocol.Param {
	start := rnsv1.File_rns_v1_rns_proto.Messages().ByName("StartRequest")
	var takes []*protocol.Param
	fields := method.Input().Fields()
	for i := 0; i < fields.Len(); i++ {
		field := fields.Get(i)
		said := says[string(field.FullName())]
		if said == "" {
			if same := start.Fields().ByName(field.Name()); same != nil {
				said = says[string(same.FullName())]
			}
		}
		takes = append(takes, &protocol.Param{Name: string(field.Name()), Says: said})
	}
	return takes
}

// 「[Opus 5.5] rnsOrigin is where the service answers: am.toml's [rns] origin.」
func (s *QNTXServer) rnsOrigin() string {
	if s.deps == nil || s.deps.cfg == nil {
		return ""
	}
	return strings.TrimSuffix(strings.TrimSpace(s.deps.cfg.RNS.Origin), "/")
}

// 「[Opus 5.5] rnsCalled answers a call: what was sent read as the contract's request, the」
// 「[Opus 5.5] service asked as the agent asking here, and the contract's response given.」
func (s *QNTXServer) rnsCalled(call rnsCall, input protoreflect.MessageDescriptor) sigil.Answer {
	return func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
		origin := s.rnsOrigin()
		if origin == "" {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("this-node-names-no-remote-notification-service")}
		}
		if err := layeReachable(origin); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("am-tomls-rns-origin", "origin", origin, "error", err.Error())}
		}
		agent, refusal := rnsAgentOf(ctx)
		if refusal != nil {
			return nil, refusal
		}
		if s.nodeDID == nil || len(s.nodeDID.PrivateKey) != ed25519.PrivateKeySize {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("this-node-has-no-key-of-its-3", "agent", agent)}
		}
		key, err := access.DeriveKey(s.nodeDID.PrivateKey, rnsPurpose+agent)
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
		said, refusal := a2aRequestJSON(input, rnsTimestampsQuoted(input, sent))
		if refusal != nil {
			return nil, refusal
		}
		request := call.request()
		if err := protojson.Unmarshal(said, request); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Says: governance.Say("what-was-sent-is-no", "full-name", string(input.FullName()), "error", err.Error())}
		}
		client := rnsv1connect.NewActivityServiceClient(connect.NewClient(
			connecthttp.NewTransport(&http.Client{Transport: rnsSigned{key: key, origin: origin}}, origin)))
		answered, err := call.call(ctx, client, request)
		if err != nil {
			return nil, rnsRefusal(call.rpc, key, err)
		}
		return answered, nil
	}
}

// 「[Opus 5.5] rnsAgentOf is the DID of the agent asking in ctx, or why what asks is no agent.」
//
// "it’s ridiculous, it should just be the user of connector"
// 「[Fable 5.2] On q, 2026-12-24, Start asked through claude.ai's connector was refused: "an」
// 「[Fable 5.2] activity is an agent's, asked by its own DID: i name names an agent by its own」
// 「[Fable 5.2] DID, and this asks as a person". A person asks as themselves, through a」
// 「[Fable 5.2] connector or in their own session: the caller is who the node admitted, and」
// 「[Fable 5.2] the node derives that person's key for the service as it derives an agent's.」
func rnsAgentOf(ctx context.Context) (string, *protocol.Refusal) {
	caller := sigil.Caller(ctx)
	if caller == nil {
		return "", &protocol.Refusal{Why: sigil.NotAllowed, Says: governance.Say("an-activity-is-an-agents-and-nobody")}
	}
	admitted, gated := auth.AdmissionFrom(caller.Context())
	if !gated {
		return "", &protocol.Refusal{Why: sigil.NotAllowed, Says: governance.Say("an-activity-is-an-agents-and-nobody")}
	}
	did, refusal := itsOwnDID(admitted)
	if refusal == nil {
		return did, nil
	}
	// 「[Fable 5.2] No agent by a DID of its own, and a person the node admitted: a token」
	// 「[Fable 5.2] issued through another client than its grant's is neither, and is refused.」
	if admitted.Grant == nil && admitted.Identity != "" {
		return admitted.Identity, nil
	}
	return "", &protocol.Refusal{Why: refusal.GetWhy(), Says: governance.Say("an-activity-is-an-agents-asked-by", "says", refusal.GetSays())}
}

// 「[Opus 5.5] rnsTimestampsQuoted is sent with each Timestamp the contract takes quoted,」
// 「[Opus 5.5] so ends is sent as RFC 3339 as it is written.」
func rnsTimestampsQuoted(input protoreflect.MessageDescriptor, sent sigil.Sent) sigil.Sent {
	quoted := sigil.Sent{}
	for name, value := range sent {
		quoted[name] = value
	}
	timestamp := (&timestamppb.Timestamp{}).ProtoReflect().Descriptor().FullName()
	fields := input.Fields()
	for i := 0; i < fields.Len(); i++ {
		field := fields.Get(i)
		value := strings.TrimSpace(quoted[string(field.Name())])
		if field.Message() != nil && field.Message().FullName() == timestamp && value != "" && !strings.HasPrefix(value, `"`) {
			quoted[string(field.Name())] = strconv.Quote(value)
		}
	}
	return quoted
}

// 「[Opus 5.5] rnsSigned signs each request to the service with the agent's key, for the」
// 「[Opus 5.5] service's origin, once, for a minute.」
type rnsSigned struct {
	key    ed25519.PrivateKey
	origin string
}

func (t rnsSigned) RoundTrip(r *http.Request) (*http.Response, error) {
	signed, err := auth.SignAs(t.key, t.origin)
	if err != nil {
		return nil, err
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", signed)
	return http.DefaultTransport.RoundTrip(r)
}

// 「[Opus 5.5] rnsRefusal is the service's refusal as the sigil's: the Connect code read」
// 「[Opus 5.5] as a kind of no, and the Error whole in what it says, its reason the」
// 「[Opus 5.5] contract's Reason and its Error as the service wrote it.」
func rnsRefusal(rpc string, key ed25519.PrivateKey, err error) *protocol.Refusal {
	var refused *connect.Error
	if !errors.As(err, &refused) {
		return &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-service-did-not-answer", "rpc", rpc, "error", err.Error())}
	}
	why := sigil.Failed
	switch refused.Code() {
	case connect.CodeInvalidArgument:
		why = sigil.Invalid
	case connect.CodeNotFound:
		why = sigil.NotFound
	case connect.CodeUnauthenticated, connect.CodePermissionDenied:
		why = sigil.NotAllowed
	}
	says := "the service refused " + rpc + ": " + refused.Error()
	for _, detail := range refused.Details() {
		value, err := connectproto.UnmarshalErrorDetail(detail)
		if err != nil {
			says += "; a detail did not read: " + err.Error()
			continue
		}
		switch is := value.(type) {
		case *errdetails.ErrorInfo:
			says += "; reason " + is.GetReason()
		case *structpb.Struct:
			whole, err := protojson.Marshal(is)
			if err != nil {
				says += "; the Error did not write: " + err.Error()
				continue
			}
			says += "; the Error " + string(whole)
		}
	}
	// 「[Opus 5.5] The service knows a caller by its DID among its callers: this is the one it did not know.」
	if refused.Code() == connect.CodeUnauthenticated {
		says += "; this agent asks the service as " + access.EncodeDIDKey(key.Public().(ed25519.PublicKey))
	}
	return &protocol.Refusal{Why: why, Says: says}
}
