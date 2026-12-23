package server

import (
	"context"
	"net/http"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
)

// Plugins is the signum of the plugins this node runs (ADR-039): what they
// are, what they serve, and bringing one up or down.

func (s *QNTXServer) pluginsSignum() sigil.Signum {
	name := &protocol.Param{Name: "name", Required: true, Says: governance.Say("plugins-name")}
	action := func(verb, does string) *protocol.Sigil {
		return &protocol.Sigil{
			Name:   verb,
			Does:   does,
			Takes:  []*protocol.Param{name},
			Answer: "protocol.PluginAction",
			Http:   &protocol.Endpoint{Method: http.MethodPost, Path: "/api/plugins/{name}/" + verb},
		}
	}
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "plugins",
			Description: governance.Say("plugins"),
			Tags:        []string{"plugins", "extensions", "health"},
			Sigils: []*protocol.Sigil{
				{
					Name:   "list",
					Does:   governance.Say("plugins-list"),
					Answer: "protocol.PluginsList",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: "/api/plugins"},
				},
				{
					Name:   "routes",
					Does:   governance.Say("plugins-routes"),
					Answer: "protocol.PluginRoutes",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: "/api/plugins/routes"},
				},
				{
					Name:   "elements",
					Does:   governance.Say("plugins-elements"),
					Answer: "protocol.PluginElements",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: "/api/plugins/elements"},
				},
				{
					Name: "add",
					Does: governance.Say("plugins-add"),
					Takes: []*protocol.Param{{Name: "repo", Required: true,
						Says: governance.Say("plugins-add-repo")}},
					Answer: "protocol.PluginAdded",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: "/api/plugins"},
				},
				{
					Name: "check",
					Does: governance.Say("plugins-check"),
					Takes: []*protocol.Param{{Name: "repo", Required: true,
						Says: governance.Say("plugins-check-repo")}},
					Answer: "protocol.PluginChecked",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: "/api/plugins/check"},
				},
				action("pause", governance.Say("plugins-pause")),
				action("resume", governance.Say("plugins-resume")),
				action("restart", governance.Say("plugins-restart")),
				action("enable", governance.Say("plugins-enable")),
				action("disable", governance.Say("plugins-disable")),
				action("archive", governance.Say("plugins-archive")),
			},
		},
		Answers: map[string]sigil.Answer{
			"list": func(context.Context, sigil.Sent) (any, *protocol.Refusal) { return s.pluginHandler.list(), nil },
			"routes": func(context.Context, sigil.Sent) (any, *protocol.Refusal) {
				routes, err := s.pluginHandler.routes()
				if err != nil {
					return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
				}
				return routes, nil
			},
			"elements": func(ctx context.Context, _ sigil.Sent) (any, *protocol.Refusal) {
				return s.pluginHandler.elements(ctx), nil
			},
			"add": func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
				added, err := s.pluginRecords().AddPlugin(actorOf(ctx), sent["repo"])
				if err != nil {
					return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "repo", Says: err.Error()}
				}
				return &protocol.PluginAdded{Name: added.Name, Repo: added.Repo, Enabled: added.Enabled}, nil
			},
			"check": func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
				checked, err := s.checkPlugin(ctx, sent["repo"])
				if err != nil {
					return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "repo", Says: err.Error()}
				}
				return checked, nil
			},
			"pause":   s.pluginActionAnswer("pause"),
			"resume":  s.pluginActionAnswer("resume"),
			"restart": s.pluginActionAnswer("restart"),
			"enable":  s.pluginActionAnswer("enable"),
			"disable": s.pluginActionAnswer("disable"),
			"archive": s.pluginActionAnswer("archive"),
		},
	}
}

func (s *QNTXServer) pluginActionAnswer(action string) sigil.Answer {
	return func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
		return s.pluginAction(ctx, sent["name"], action)
	}
}
