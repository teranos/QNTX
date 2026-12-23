package server

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
)

// openapi is the document of what the node serves (ADR-039).

func (s *QNTXServer) openapiSignum() sigil.Signum {
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "openapi",
			Description: governance.Say("openapi"),
			Tags:        []string{"openapi", "document", "reach"},
			Oasf:        []string{"software_engineering/api_development/api_specification"},
			Sigils: []*protocol.Sigil{
				{
					Name: "document",
					Does: governance.Say("openapi-document"),
					Gives: []*protocol.Field{
						{Name: "openapi", Says: governance.Say("openapi-document-openapi")},
						{Name: "info", Says: governance.Say("openapi-document-info")},
						{Name: "paths", Says: governance.Say("openapi-document-paths")},
					},
					Http: &protocol.Endpoint{Method: http.MethodGet, Path: "/openapi.json"},
				},
			},
		},
		Answers: map[string]sigil.Answer{"document": s.openapiDocument},
	}
}

func (s *QNTXServer) openapiDocument(context.Context, sigil.Sent) (any, *protocol.Refusal) {
	document, err := s.openapiServed()
	if err != nil {
		s.logger.Errorw("the OpenAPI document is not servable", "error", err)
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	return json.RawMessage(document), nil
}
