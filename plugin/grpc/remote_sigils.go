package grpc

// "are sigils not exposed to plugin's via gRPC ?"

import (
	"context"
	"encoding/json"

	"github.com/teranos/QNTX/plugin"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	errors "github.com/teranos/sacred-error"
	"google.golang.org/grpc"
)

// 「[Opus 5.5] RemoteSigils is how a Go plugin asks a sigil the node serves: by its signum」
// 「[Opus 5.5] and its name, as the caller of the call the plugin is answering.」
type RemoteSigils struct {
	client    protocol.SigilServiceClient
	conn      *grpc.ClientConn
	authToken string
}

// 「[Opus 5.5] NewRemoteSigils reaches the SigilService at endpoint, with the token the node」
// 「[Opus 5.5] handed the plugin at Initialize.」
func NewRemoteSigils(endpoint, authToken string) (*RemoteSigils, error) {
	conn, err := dialService(endpoint, "Sigil")
	if err != nil {
		return nil, err
	}
	return &RemoteSigils{client: protocol.NewSigilServiceClient(conn), conn: conn, authToken: authToken}, nil
}

// 「[Opus 5.5] SigilsOf is the SigilService a plugin's config names, or why the node runs」
// 「[Opus 5.5] without it.」
func SigilsOf(config plugin.Config) (*RemoteSigils, error) {
	if why := config.GetString("_sigil_not_running"); why != "" {
		return nil, errors.Newf("the node asks no sigil for its plugins: %s", why)
	}
	endpoint := config.GetString("_sigil_endpoint")
	if endpoint == "" {
		return nil, errors.New("the node named no SigilService for this plugin")
	}
	return NewRemoteSigils(endpoint, config.GetString("_auth_token"))
}

// 「[Opus 5.5] Ask is one sigil, as the caller of the call whose X-Qntx-Store-Token is」
// 「[Opus 5.5] storeToken; with none, as nobody. It gives the sigil's answer as JSON, or its no.」
func (r *RemoteSigils) Ask(ctx context.Context, storeToken, signum, sigil string, arrived map[string]any) (json.RawMessage, *protocol.Refusal, error) {
	sent := "{}"
	if len(arrived) > 0 {
		body, err := json.Marshal(arrived)
		if err != nil {
			return nil, nil, errors.Wrapf(err, "what is sent to %s %s does not marshal", signum, sigil)
		}
		sent = string(body)
	}
	said, err := r.client.Ask(ctx, &protocol.AskSigilRequest{
		AuthToken:  r.authToken,
		Signum:     signum,
		Sigil:      sigil,
		Arrived:    sent,
		StoreToken: storeToken,
	})
	if err != nil {
		return nil, nil, errors.Wrapf(err, "%s %s was not asked", signum, sigil)
	}
	if said.GetRefused() != nil {
		return nil, said.GetRefused(), nil
	}
	return json.RawMessage(said.GetAnswer()), nil, nil
}

// 「[Opus 5.5] Close closes the gRPC connection.」
func (r *RemoteSigils) Close() error {
	return r.conn.Close()
}
