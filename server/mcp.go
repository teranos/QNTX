package server

// What the node does, as MCP tools (ADR-038).
//
// "a new thing is a new handler is a new mcp tool is a new api endpoint".
// "no handrolled tools".
//
// A sigil is the one place something QNTX does is defined (ADR-039), and a
// tool is one sigil: MCP is a surface of it, asked through the gate every
// route is behind and answered by the sigil itself (signa.go).
//
// "WHY DERIVE FROM SOMETHING THAT IS DERIVED IN THE FIRST PLACE"
//
// Every path no sigil answers yet is a tool too, read off what the node serves
// (reach.Served.Routes): no document, no source.

// Nothing there says which methods a path answers or what it is for, so the
// caller names the method and the tool says only its route.

// Such a call is a request on the served mux with the caller's own credential,
// so it meets the gate its path's line sets. A caller is shown only what they reach.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/version"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/reach"
	"github.com/teranos/QNTX/server/sigil"
	"go.uber.org/zap"
)

// operation is one route no sigil answers yet, called with one method.
type operation struct {
	Path   string
	Method string
	// Prefix is a route Go's mux matches by prefix: /api/types/ answers
	// /api/types/anything.
	Prefix bool
}

// routeTool is whether a served route is a tool: not a socket, which a call
// cannot hold open, not a path sigils answer, not the MCP endpoint itself, and
// not what answers with a credential, which no model is handed, and not the
// code an element is (/g/), which a browser imports.
//
// 「[Opus 5.5] Nor an MCP server the node consumes, which is an MCP server of its own and not a tool of this one.」
func routeTool(route reach.Route) bool {
	return !route.Socket && !route.Gates && route.Path != "/mcp" && route.Path != "/mcp/" && route.Path != githubCredentialPath && route.Path != elementPathPrefix &&
		!strings.HasPrefix(route.Path, ConsumedServedAt)
}

// declaredBy is a plugin's path whose plugin serves a signum of its own: the
// plugin said what it serves (DeclaredRoutes, ADR-001), each a sigil and its
// tool, and the rest of its prefix is not offered beside them.
func declaredBy(signa []sigil.Signum, path string, pluginRoute func(string) bool) bool {
	rest, ok := strings.CutPrefix(path, "/api/")
	if !ok || !pluginRoute(path) {
		return false
	}
	plugin, _, _ := strings.Cut(rest, "/")
	return slices.ContainsFunc(signa, func(signum sigil.Signum) bool { return signum.GetName() == plugin })
}

// namespaced is a path that says or moves where its caller acts. To a
// connector the namespace does not exist (ADR-038), so none is offered to one.
// ROOT's client is ROOT, and reaches every namespace by its level.
func namespaced(admitted auth.Admission, path string) bool {
	if admitted.ClientDID == "" || admitted.IsRoot() {
		return false
	}
	return path == "/i/" || path == "/i/standing" || strings.HasPrefix(path, "/api/namespaces")
}

// toolName is the route in the characters a tool name allows, after the
// surface it is called over: /api/attestations is http_api_attestations.
func toolName(path string) string {
	name := []byte(reach.OverHTTP)
	for i := 0; i < len(path); i++ {
		c := path[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			name = append(name, c)
			continue
		}
		name = append(name, '_')
	}
	return string(name)
}

// calledThrough is what every tool takes until a sigil states its own shape
// (ADR-039): the method, which path, the query, and the JSON body.
type calledThrough struct {
	Method string            `json:"method"`
	Path   string            `json:"path,omitempty"`
	Query  map[string]string `json:"query,omitempty"`
	Body   json.RawMessage   `json:"body,omitempty"`
}

var calledThroughSchema = map[string]any{
	"type":     "object",
	"required": []string{"method"},
	"properties": map[string]any{
		"method": map[string]any{
			"type":        "string",
			"enum":        []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete},
			"description": "The HTTP method. No sigil answers this route yet, so nothing says which methods it answers.",
		},
		"path": map[string]any{
			"type":        "string",
			"description": "The path to call. Defaults to the tool's route. A route ending in / or naming {a segment} answers more than one path; name the one meant here.",
		},
		"query": map[string]any{
			"type":                 "object",
			"additionalProperties": map[string]any{"type": "string"},
			"description":          "Query parameters.",
		},
		"body": map[string]any{
			"description": "The JSON body, for a method that takes one.",
		},
	},
}

// "a plugin exposes a signum, and that plugin is a connector to something,"
// "you would expect it's signum to be the only real authority on what goes in there."
// "so everything is its own capability in a more truer sense  of the word"

// 「[Fable 5.2] mcpSignumOf is the signum an MCP URL names: /mcp/<signum> is that signum's」
// 「[Fable 5.2] server, and /mcp is the node's (ADR-038).」
func mcpSignumOf(path string) (string, bool) {
	rest, under := strings.CutPrefix(path, "/mcp/")
	if !under {
		return "", false
	}
	signum, _, _ := strings.Cut(rest, "/")
	return signum, signum != ""
}

// 「[Fable 5.2] mcpServerRefuses is why the MCP server r asks is not its caller's, or zero.」
// 「[Fable 5.2] A connector answers at a signum's server, in the one namespace its client」
// 「[Fable 5.2] names (ADR-038).」
func mcpServerRefuses(r *http.Request) (int, string) {
	named, namesOne := mcpSignumOf(r.URL.Path)
	admitted, known := auth.AdmissionFrom(r.Context())
	// A connector stands at CONNECTOR. ROOT through a client is ROOT's client,
	// and is the node's like anyone but a connector (ADR-038).
	if known && admitted.ClientDID != "" && !admitted.IsRoot() {
		if len(admitted.Namespaces) != 1 {
			return http.StatusForbidden, governance.Say("a-connector-acts-in-one-namespace-and", "namespaces", fmt.Sprintf("%d", len(admitted.Namespaces)))
		}
		if !namesOne {
			return http.StatusNotFound, governance.Say("a-connector-answers-at-a-signums-mcp")
		}
		return 0, ""
	}
	// Anyone but a connector is the node's.
	if namesOne {
		return http.StatusNotFound, governance.Say("mcp-serves-a-signum-to-a-connector-and", "named", fmt.Sprintf("%s", named))
	}
	return 0, ""
}

// HandleMCP answers an MCP client with the API as tools.
//
// Stateless: a call is served under the request that carried it, so it is
// asked of the API with that request's credential and nobody else's.
func (s *QNTXServer) HandleMCP(w http.ResponseWriter, r *http.Request) {
	if status, why := mcpServerRefuses(r); status != 0 {
		writeError(w, status, why)
		return
	}
	// "very large requests we should not want to deal with"
	//
	// The node's MCP server takes what the Node Agent's A2A agent takes, and a
	// 「[Fable 5.2] signum's what an agent at a tenant's takes.」
	most := nodeBodyMost
	if _, named := mcpSignumOf(r.URL.Path); named {
		most = tenantBodyMost
	}
	if r.Body != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, int64(most)+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, governance.Say("the-mcp-request-body-did-not-read", "error", err.Error()))
			return
		}
		if len(body) > most {
			writeError(w, http.StatusRequestEntityTooLarge,
				governance.Say("the-mcp-request-body-is-more-than", "most", fmt.Sprintf("%d", most), "path", fmt.Sprintf("%s", r.URL.Path)))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
	}
	s.mcpOnce.Do(func() {
		s.mcpHTTP = mcp.NewStreamableHTTPHandler(s.mcpServerFor, &mcp.StreamableHTTPOptions{
			Stateless: true,
			// The node listens on loopback behind the proxy, so every request
			// arrives on 127.0.0.1 naming the public host, which the SDK refuses
			// as DNS rebinding. The gate in front has already admitted the caller.
			DisableLocalhostProtection: true,
		})
	})
	// What the request carries and what is written back to it are recorded
	// here, around the MCP server: a call nobody answers still ends here.
	logger := s.logger
	if logger == nil {
		logger = zap.NewNop().Sugar()
	}
	asked := &mcpAsked{arrived: time.Now(), logger: logger}
	wrote := &writtenBack{ResponseWriter: w}
	s.mcpHTTP.ServeHTTP(wrote, r.WithContext(withMCPAsked(r.Context(), asked)))
	asked.ends(wrote)
}

// mcpServerFor is the server one request is answered by: one tool per
// operation, each calling through with this request's credential.
func (s *QNTXServer) mcpServerFor(r *http.Request) *mcp.Server {
	// Who is asking was settled by the gate in front of /mcp and is in the
	// request's context.
	admitted, known := auth.AdmissionFrom(r.Context())
	// The record of this request, which each tool writes its call into.
	call := mcpAskedOf(r.Context())

	// A caller is shown only what they reach, so what this server lists is
	// that caller's, and no cache is to hand it to another (cacheScope). A
	// node with no login knows nobody and lists the same to everyone.
	options := &mcp.ServerOptions{SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) {
		if known {
			c.CacheScope = "private"
		}
	}}
	// A connector's server tells the agent what its client says to: the
	// instructions on the client it was minted through, read now, so a change
	// holds from the connector's next initialize. Nobody else is told anything.
	if known && admitted.ClientDID != "" && s.authHandler != nil {
		options.Instructions = s.authHandler.ConnectorInstructions(admitted.ClientDID)
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "qntx", Version: version.VersionTag}, options)
	// "they aren't like things that are part of every MCP ever"
	//
	// 「[Fable 5.2] A signum's server holds that signum's sigils and nothing beside them:」
	// 「[Fable 5.2] no other signum's, and no route's. One no signum is named by holds nothing.」
	own, ofOne := mcpSignumOf(r.URL.Path)
	// A sigil is one tool, read from the sigil itself (ADR-039). Its path gates
	// itself and is no route tool below, so one thing is offered once.
	signa := s.checkedSigna()
	if ofOne && !slices.ContainsFunc(signa, func(signum sigil.Signum) bool { return signum.GetName() == own }) && s.logger != nil {
		s.logger.Warnw("an MCP server was asked for that no signum is named by, and it holds nothing", "named", own, "path", r.URL.Path)
	}
	for _, signum := range signa {
		if ofOne && signum.GetName() != own {
			continue
		}
		for _, sigil := range signum.GetSigils() {
			held := heldBy{signum: signum.GetName(), sigil: sigil, answer: signum.Answers[sigil.GetName()]}
			if !onSurface(sigil, reach.OverMCP) {
				continue
			}
			if reaching, anyone := s.reachingOver(reach.OverMCP, held); !offeredTo(admitted, known, reaching, anyone) {
				continue
			}
			if namespaced(admitted, sigil.GetHttp().GetPath()) {
				continue
			}
			schema := takenAsSchema(held.sigil)
			if signum.Declared {
				schema["additionalProperties"] = true
				schema["description"] = "What the route takes, as a JSON object: it arrives at the plugin whole. The plugin declares the route and names none of it."
			}
			tool := &mcp.Tool{
				Name: toolNameOf(held.signum, held.sigil),
				// The tool as a person reads it: the signum and the sigil, in words.
				Title:       held.signum + " " + sigil.GetName(),
				Description: sigil.GetDoes(),
				InputSchema: schema,
				Annotations: annotationsOf(held.sigil),
			}
			// A declared route's answer is the plugin's own and is not held to
			// what it gives on the plugin path, so it is not promised here.
			var given promise
			if !signum.Declared {
				promised, err := givenAsSchema(held.sigil)
				if err != nil {
					// answeredOf states every answer's schema before a signum is
					// served, so a checked sigil never fails here; one that did
					// would promise what cannot be held, and is not offered.
					continue
				}
				given = promised
			}
			if given.says {
				tool.OutputSchema = given.schema
			}
			server.AddTool(tool, call.recording(tool.Name, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				args := map[string]any{}
				if len(req.Params.Arguments) > 0 {
					if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
						return refused("%s", governance.Say("the-arguments-to-did-not-read", "sigil", fmt.Sprintf("%s", held.sigil.GetName()), "err", fmt.Sprintf("%v", err))), nil
					}
				}
				if refusal, taken := takenAsSaid(schema, toolNameOf(held.signum, held.sigil), args); !taken {
					return refusal, nil
				}
				if s.served == nil {
					return refused("%s", governance.Say("the-node-is-not-serving-so-cannot", "sigil", fmt.Sprintf("%s", held.sigil.GetName()))), nil
				}
				// Who reaches it is asked again on the call, so a line written
				// since the list was drawn holds, and a listed tool is still gated.
				return overMCP(ctx, s.gate, s.reachingOver, r, held, args, given), nil
			}))
		}
	}

	// Before anything is open the node serves nothing, and there is no route to
	// 「[Fable 5.2] make a tool of. A route is the node's, and no signum's.」
	if s.served == nil || ofOne {
		return server
	}
	for _, route := range s.served.Routes() {
		if !routeTool(route) || declaredBy(signa, route.Path, s.pluginRoute) {
			continue
		}
		// The same cut for a route's tool: who reaches its path. A path served
		// to ANYONE is "served without asking who is calling" (reach/table.go):
		// a door, a discovery document, a receive point. Whoever calls a tool
		// was asked at /mcp, so none of them is theirs to call.
		reaching, anyone := s.served.Reaching(route.Path)
		if anyone || !offeredTo(admitted, known, reaching, anyone) {
			continue
		}
		if namespaced(admitted, route.Path) {
			continue
		}
		path := route.Path
		prefix := strings.HasSuffix(path, "/") && path != "/"
		server.AddTool(&mcp.Tool{
			Name:        toolName(path),
			Description: describe(path, prefix),
			InputSchema: calledThroughSchema,
		}, call.recording(toolName(path), func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var in calledThrough
			if len(req.Params.Arguments) > 0 {
				if err := json.Unmarshal(req.Params.Arguments, &in); err != nil {
					return refused("%s", governance.Say("the-arguments-to-did-not-read-2", "path", fmt.Sprintf("%s", toolName(path)), "err", fmt.Sprintf("%v", err))), nil
				}
			}
			// Nothing says which methods a route answers, so the method is one
			// the schema names, and none is refused.
			if refusal, taken := takenAsSaid(calledThroughSchema, toolName(path), in); !taken {
				return refusal, nil
			}
			op := operation{Path: path, Method: strings.ToUpper(in.Method), Prefix: prefix}
			mcpAskedOf(ctx).says("method", op.Method)
			return callThrough(ctx, s.served, r, op, in), nil
		}))
	}
	return server
}

// takenAsSaid holds a call's arguments, as they were read, to the inputSchema
// its tool says, before anything is asked: what a tool says it takes is what
// it takes over MCP. When they are not held, the tool error says why.
func takenAsSaid(schema map[string]any, tool string, arguments any) (*mcp.CallToolResult, bool) {
	sent, err := json.Marshal(arguments)
	if err != nil {
		return refused("%s", governance.Say("the-arguments-to-do-not-marshal", "tool", fmt.Sprintf("%s", tool), "err", fmt.Sprintf("%v", err))), false
	}
	if err := heldTo(schema, sent); err != nil {
		return refused("%s", governance.Say("arguments-does-not-take-what-was-sent", "invalid", fmt.Sprintf("%s", sigil.Invalid), "tool", fmt.Sprintf("%s", tool), "err", fmt.Sprintf("%v", err))), false
	}
	return nil, true
}

// describe is the route a tool calls. Nothing else is known of it until a
// sigil answers there.
func describe(path string, prefix bool) string {
	route := path
	if prefix {
		route += " (and every path under it)"
	}
	return governance.Say("calls-on-this-nodes-http-api-no", "route", route)
}

// callThrough asks the served API what the tool was asked, as the caller.
func callThrough(ctx context.Context, served http.Handler, asked *http.Request, op operation, in calledThrough) *mcp.CallToolResult {
	path := op.Path
	if in.Path != "" {
		path = in.Path
	}
	if !answersOn(op, path) {
		return refused("%s", governance.Say("is-not-a-path-answers", "path", fmt.Sprintf("%s", path), "method", fmt.Sprintf("%s", op.Method), "path2", fmt.Sprintf("%s", op.Path)))
	}
	// A route naming a segment answers any path, so the one asked is checked too.
	if admitted, _ := auth.AdmissionFrom(asked.Context()); namespaced(admitted, path) {
		return refused("%s", governance.Say("is-not-a-path-answers", "path", fmt.Sprintf("%s", path), "method", fmt.Sprintf("%s", op.Method), "path2", fmt.Sprintf("%s", op.Path)))
	}

	target := path
	if len(in.Query) > 0 {
		query := url.Values{}
		for key, value := range in.Query {
			query.Set(key, value)
		}
		target += "?" + query.Encode()
	}
	var body *bytes.Reader
	if len(in.Body) > 0 && string(in.Body) != "null" {
		body = bytes.NewReader(in.Body)
	} else {
		body = bytes.NewReader(nil)
	}

	req, err := http.NewRequestWithContext(ctx, op.Method, target, body)
	if err != nil {
		return refused("%s", governance.Say("could-not-be-asked-2", "method", fmt.Sprintf("%s", op.Method), "target", fmt.Sprintf("%s", target), "err", fmt.Sprintf("%v", err)))
	}
	req.Host = asked.Host
	req.RemoteAddr = asked.RemoteAddr
	if len(in.Body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, carried := range []string{"Authorization", "X-Forwarded-For"} {
		if value := asked.Header.Get(carried); value != "" {
			req.Header.Set(carried, value)
		}
	}

	answer := &toolAnswer{header: http.Header{}}
	served.ServeHTTP(answer, req)

	status := answer.status
	if status == 0 {
		status = http.StatusOK
	}
	said := answer.body.String()
	if status >= http.StatusBadRequest {
		return refused("%s", governance.Say("answered-2", "method", fmt.Sprintf("%s", op.Method), "target", fmt.Sprintf("%s", target), "status", fmt.Sprintf("%d", status), "said", fmt.Sprintf("%s", strings.TrimSpace(said))))
	}
	if said == "" {
		said = fmt.Sprintf("%s %s answered %d", op.Method, target, status)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: said}}}
}

// answersOn reports whether a path is one this operation's route answers:
// itself, anything under a prefix route, and anything at all for a route that
// names a segment, which the mux settles.
func answersOn(op operation, path string) bool {
	switch {
	case strings.Contains(op.Path, "{"):
		return true
	case op.Prefix:
		return strings.HasPrefix(path, op.Path)
	default:
		return path == op.Path
	}
}

// refused is a tool result that says what went wrong, in words.
func refused(format string, args ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, args...)}},
	}
}

// toolAnswer holds what the served API wrote, so it can be handed back as a
// tool result rather than written to the MCP client's connection.
type toolAnswer struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (a *toolAnswer) Header() http.Header { return a.header }

func (a *toolAnswer) WriteHeader(status int) {
	if a.status == 0 {
		a.status = status
	}
}

func (a *toolAnswer) Write(b []byte) (int, error) {
	if a.status == 0 {
		a.status = http.StatusOK
	}
	return a.body.Write(b)
}
