package services

// "are sigils not exposed to plugin's via gRPC ?"

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] SigilAsker is a sigil the node serves, asked by its signum and its name, within」
// 「[Opus 5.5] the sigil call storeToken opened, or none. It gives the answer as JSON.」
type SigilAsker func(ctx context.Context, storeToken, signum, name string, arrived map[string]any) (json.RawMessage, *protocol.Refusal, error)

// 「[Opus 5.5] SigilServer is the SigilService gRPC server: every sigil the node serves, asked by a plugin.」
type SigilServer struct {
	protocol.UnimplementedSigilServiceServer
	authToken string
	plugins   atomic.Pointer[PluginNames]
	asker     atomic.Pointer[SigilAsker]
}

// 「[Opus 5.5] NewSigilServer is the service before the node hands it what asks its sigils.」
func NewSigilServer(authToken string) *SigilServer {
	s := &SigilServer{authToken: authToken}
	none := PluginNames(noPluginNamed)
	s.plugins.Store(&none)
	return s
}

// 「[Opus 5.5] SetAsker hands the service what asks the node's sigils.」
func (s *SigilServer) SetAsker(asker SigilAsker) {
	s.asker.Store(&asker)
}

// 「[Opus 5.5] SetPluginNames hands the service which plugin each token the node minted is for.」
func (s *SigilServer) SetPluginNames(plugins PluginNames) {
	s.plugins.Store(&plugins)
}

// 「[Opus 5.5] Ask is one sigil the node serves, asked by a plugin holding a token the node handed it.」
func (s *SigilServer) Ask(ctx context.Context, req *protocol.AskSigilRequest) (*protocol.AskSigilResponse, error) {
	if !sameToken(req.GetAuthToken(), s.authToken) {
		if _, minted := (*s.plugins.Load())(req.GetAuthToken()); !minted {
			return nil, errors.New("invalid authentication token")
		}
	}
	asker := s.asker.Load()
	if asker == nil {
		return nil, errors.New("the node has not finished starting, so it asks no sigil yet")
	}
	arrived := map[string]any{}
	if req.GetArrived() != "" {
		// 「[Opus 5.5] A number keeps its digits: an int64 past 2^53 is not rounded to a float64.」
		decoder := json.NewDecoder(strings.NewReader(req.GetArrived()))
		decoder.UseNumber()
		if err := decoder.Decode(&arrived); err != nil {
			return nil, errors.Wrapf(err, "what was sent to %s %s is not a JSON object", req.GetSignum(), req.GetSigil())
		}
	}
	answer, refused, err := (*asker)(ctx, req.GetStoreToken(), req.GetSignum(), req.GetSigil(), arrived)
	if err != nil {
		return nil, err
	}
	if refused != nil {
		return &protocol.AskSigilResponse{Refused: refused}, nil
	}
	return &protocol.AskSigilResponse{Answer: string(answer)}, nil
}
