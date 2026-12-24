package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/named"
	"github.com/teranos/QNTX/plugin/grpc"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/reach"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

// "a plugin hands the node a Signum to say what it can do" (sigil.proto). It
// arrives with Initialize, holding no answers: what answers for it is the
// plugin, asked through HandleHTTP on the path each sigil is bound to.

// signaHolder is a plugin that handed the node signa, and the one way it is
// asked. grpc.ExternalDomainProxy is one.
type signaHolder interface {
	GetSigilsFrom() protocol.SigilsFrom
	GetSigna() []*protocol.Signum
	GetHTTPRoutes() []*protocol.RouteInfo
	AnswerHTTP(ctx context.Context, req *protocol.HTTPRequest) (*protocol.HTTPResponse, error)
}

// Who is asking, as the node admitted them, on every request a sigil hands a
// plugin. The node sets them and nothing a caller sends does (proxyHTTPRequest).
const (
	// HeaderAsker is the identity that admitted the caller: an account URL or a
	// did:key. A token carries the identity that minted it.
	HeaderAsker = "X-Qntx-Asker"
	// HeaderAskerDID is the token's own did:key, when a token made the request:
	// a grant's, or the one a connector presented.
	HeaderAskerDID = "X-Qntx-Asker-Did"
	// HeaderAskerLabel is that token's name, what it was minted under.
	HeaderAskerLabel = "X-Qntx-Asker-Label"
	// HeaderAskerClient is the OAuth client a connector's token was issued
	// through: the client's own did:key.
	HeaderAskerClient = "X-Qntx-Asker-Client"
	// HeaderStoreToken is what the plugin presents to the ATS store for this one
	// call, and it reaches the store of the namespace the caller acts in.
	HeaderStoreToken = "X-Qntx-Store-Token"
	// HeaderNamespace is the namespace that token reaches.
	HeaderNamespace = "X-Qntx-Namespace"
	// HeaderAskerUser is the User the node admitted, and HeaderAskerLevel
	// their level.
	HeaderAskerUser  = "X-Qntx-Asker-User"
	HeaderAskerLevel = "X-Qntx-Asker-Level"
)

// openedCall is what a call's token holds: the store it reaches, and who made
// the call and the namespace they act in.
type openedCall struct {
	store     ats.AttestationStore
	userID    string
	namespace string
	// 「[Opus 5.5] admitted is who the gate let make the call, which is who a sigil the plugin asks」
	// 「[Opus 5.5] within it is asked as. A run of a schedule was let in by no gate, and holds none.」
	admitted *auth.Admission
}

// callRefused is a caller who reaches no namespace, said as the refusal the
// sigil answers with.
type callRefused struct {
	refusal *protocol.Refusal
	cause   error
}

func (c callRefused) Error() string { return c.cause.Error() }

// openCall is a token for one call a plugin answers, reaching the store of the
// namespace its caller acts in, and what closes it once the plugin has answered.
// A caller who reaches no namespace is refused with a callRefused, which carries why.
func (s *QNTXServer) openCall(admitted auth.Admission) (string, func(), error) {
	universe, err := s.universeFor(admitted, true)
	if err != nil {
		return "", nil, callRefused{refusal: &protocol.Refusal{Why: sigil.NotAllowed, Says: err.Error()}, cause: err}
	}
	// A universe is made with its store (namespaces.NewUniverse refuses one
	// without), so the caller's namespace has one.
	return s.mintCall(openedCall{store: universe.Store(), userID: admitted.UserID, namespace: universe.Name(), admitted: &admitted})
}

type callDoneKey struct{}

// callFor is ctx carrying a call opened for an admitted caller who reaches a
// store, for a plugin answering over HTTP, and what closes it. A stranger, or
// a User who reaches no store, is handed on with none.
func (s *QNTXServer) callFor(ctx context.Context) context.Context {
	admitted, gated := auth.AdmissionFrom(ctx)
	if !gated {
		return ctx
	}
	token, done, err := s.openCall(admitted)
	if err != nil {
		return ctx
	}
	caller, open := s.callerOf(token)
	if !open {
		done()
		return ctx
	}
	ctx = grpc.WithCall(ctx, token, caller.Namespace)
	return context.WithValue(ctx, callDoneKey{}, done)
}

// openRun is a token for one run of a job a caller's schedule started, reaching
// the store of the namespace that caller acted in, minted the way openCall
// mints one, and what closes it once the run is done.
func (s *QNTXServer) openRun(userID, namespace string) (string, func(), error) {
	universe, err := s.held.ScheduledRun(namespace)
	if err != nil {
		return "", nil, errors.Wrapf(err, "namespace %s of User %s is not served", namespace, userID)
	}
	return s.mintCall(openedCall{store: universe.Store(), userID: userID, namespace: namespace})
}

// mintCall draws a token for an opened call, and what closes it.
func (s *QNTXServer) mintCall(call openedCall) (string, func(), error) {
	raw := make([]byte, 32)
	if drawn, err := rand.Read(raw); err != nil {
		return "", nil, errors.Wrapf(err, "no token could be drawn for the call: %d of %d bytes drawn", drawn, len(raw))
	}
	token := hex.EncodeToString(raw)
	s.callStores.Store(token, call)
	return token, func() { s.callStores.Delete(token) }, nil
}

// storeOfCall is the store an open call's token reaches.
func (s *QNTXServer) storeOfCall(token string) (ats.AttestationStore, bool) {
	held, open := s.callStores.Load(token)
	if !open {
		return nil, false
	}
	call, ok := held.(openedCall)
	return call.store, ok
}

// callerOf is who made an open call, and the namespace they act in.
func (s *QNTXServer) callerOf(token string) (services.Caller, bool) {
	held, open := s.callStores.Load(token)
	if !open {
		return services.Caller{}, false
	}
	call, ok := held.(openedCall)
	return services.Caller{UserID: call.userID, Namespace: call.namespace}, ok
}

// 「[Opus 5.5] admissionOfCall is who the gate let make an open call, and whether one did.」
func (s *QNTXServer) admissionOfCall(token string) (auth.Admission, bool) {
	held, open := s.callStores.Load(token)
	if !open {
		return auth.Admission{}, false
	}
	call, ok := held.(openedCall)
	if !ok || call.admitted == nil {
		return auth.Admission{}, false
	}
	return *call.admitted, true
}

// pluginSigna is the signa every ready plugin handed the node. A plugin's
// signum is named after the plugin and binds only paths under /api/{plugin}/,
// because a reach line names a signum by its name and a sigil by its path: a
// plugin naming another's would be reached by whoever reaches that one. A
// signum that does not is served nowhere, and why is said in the plugin's
// signa_refused in plugins_list (pluginSigilRows).
func (s *QNTXServer) pluginSigna() []sigil.Signum {
	var signa []sigil.Signum
	for _, name := range s.pluginRegistry.ListEnabled() {
		signa = append(signa, s.pluginSignaOf(name).served...)
	}
	return signa
}

// handedSigna is what one plugin handed the node: the signa it serves, and why
// it serves none of the rest.
type handedSigna struct {
	served  []sigil.Signum
	refused []string
}

// pluginSignaOf is what one ready plugin handed the node.
func (s *QNTXServer) pluginSignaOf(name string) handedSigna {
	var handed handedSigna
	if !s.pluginRegistry.IsReady(name) {
		return handed
	}
	p, ok := s.pluginRegistry.Get(name)
	if !ok {
		return handed
	}
	holder, holds := p.(signaHolder)
	if !holds {
		return handed
	}
	signa, declared, err := signaOf(name, holder)
	if err != nil {
		handed.refused = append(handed.refused, err.Error())
		return handed
	}
	for _, signum := range signa {
		if err := boundUnder(name, signum); err != nil {
			handed.refused = append(handed.refused, err.Error())
			continue
		}
		answers := map[string]sigil.Answer{}
		for _, held := range signum.GetSigils() {
			answers[held.GetName()] = s.pluginAnswer(name, held, declared)
		}
		served := sigil.Signum{Signum: signum, Answers: answers, Declared: declared}
		if err := served.Check(); err != nil {
			handed.refused = append(handed.refused, err.Error())
			continue
		}
		handed.served = append(handed.served, served)
	}
	return handed
}

// signaOf is the signa a plugin's sigils are taken from, where it said they
// are: its own signa, or its declared routes as one signum named after it
// (declared), or none. A plugin naming none of these is refused.
func signaOf(name string, holder signaHolder) ([]*protocol.Signum, bool, error) {
	switch holder.GetSigilsFrom() {
	case protocol.SigilsFrom_SIGILS_FROM_SIGNA:
		return holder.GetSigna(), false, nil
	case protocol.SigilsFrom_SIGILS_FROM_HTTP_ROUTES:
		return []*protocol.Signum{declaredSignum(name, holder.GetHTTPRoutes())}, true, nil
	case protocol.SigilsFrom_SIGILS_FROM_NONE:
		return []*protocol.Signum{}, false, nil
	case protocol.SigilsFrom_SIGILS_FROM_UNNAMED:
		return nil, false, errors.Newf("plugin %s names no source of its sigils: built against a QNTX older than this node, it is served none until rebuilt", name)
	}
	return nil, false, errors.Newf("plugin %s takes its sigils from %d, which this node does not know", name, holder.GetSigilsFrom())
}

// declaredSignum is a plugin that declares routes as its own signum (ADR-001):
// named after it, each declared route a sigil bound to it under /api/{plugin}.
func declaredSignum(plugin string, routes []*protocol.RouteInfo) *protocol.Signum {
	signum := &protocol.Signum{Name: plugin}
	onPath := map[string]int{}
	for _, route := range routes {
		onPath[route.GetPath()]++
	}
	for _, route := range routes {
		name := sigilNameOf(route.GetPath())
		if onPath[route.GetPath()] > 1 {
			name += "_" + strings.ToLower(route.GetMethod())
		}
		signum.Sigils = append(signum.Sigils, &protocol.Sigil{
			Name: name,
			Does: route.GetDescription(),
			Http: &protocol.Endpoint{Method: route.GetMethod(), Path: "/api/" + plugin + route.GetPath()},
		})
	}
	return signum
}

// sigilNameOf is a declared route's path in the characters a tool name allows:
// /kvk/zoek/naam is kvk_zoek_naam. Every other character is an underscore, and
// a tool name does not start with one.
func sigilNameOf(path string) string {
	name := make([]byte, len(path))
	for i := 0; i < len(path); i++ {
		c := path[i]
		name[i] = '_'
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			name[i] = c
		}
	}
	return strings.TrimLeft(string(name), "_")
}

// pluginSigilRows is one plugin's sigils for the panel, asked of the same lines
// the gate is given, and why any signum it handed is not served.
func (s *QNTXServer) pluginSigilRows(name string) ([]*protocol.SigilRow, []string) {
	handed := s.pluginSignaOf(name)
	served, refused := handed.served, handed.refused
	var rows []*protocol.SigilRow
	for _, signum := range served {
		for _, held := range signum.GetSigils() {
			row := &protocol.SigilRow{
				Signum: signum.GetName(), Sigil: held.GetName(), Tool: toolNameOf(signum.GetName(), held),
				Method: held.GetHttp().GetMethod(), Path: held.GetHttp().GetPath(), Does: held.GetDoes(),
				Takes: held.GetTakes(), Gives: held.GetGives(), Reach: map[string]*protocol.SigilReach{},
			}
			for _, surface := range []string{reach.OverHTTP, reach.OverMCP, reach.OverA2A} {
				reaching, anyone := s.reachingOver(surface, heldBy{signum: signum.GetName(), sigil: held})
				who := &protocol.SigilReach{Anyone: anyone, Roles: reaching.Roles()}
				for _, level := range reaching.Beyond() {
					who.Levels = append(who.Levels, string(level))
				}
				row.Reach[surface] = who
			}
			rows = append(rows, row)
		}
	}
	return rows, refused
}

// boundUnder refuses a signum that is not the plugin's own: named otherwise, or
// bound to a path outside /api/{plugin}/, or to a path naming a segment, which
// no surface fills yet.
func boundUnder(plugin string, handed *protocol.Signum) error {
	if handed.GetName() != plugin {
		return errors.Newf("the plugin %s handed a signum named %s; a plugin's signum is named after the plugin", plugin, handed.GetName())
	}
	under := "/api/" + plugin + "/"
	for _, held := range handed.GetSigils() {
		path := held.GetHttp().GetPath()
		if !strings.HasPrefix(path, under) {
			return errors.Newf("the sigil %s of %s is bound to %s, which is not under %s", held.GetName(), plugin, path, under)
		}
		if path == under {
			return errors.Newf("the sigil %s of %s is bound to %s itself and names no path under it", held.GetName(), plugin, path)
		}
		if strings.ContainsAny(path, "{}") {
			return errors.Newf("the sigil %s of %s is bound to %s, and a plugin's path names no segment", held.GetName(), plugin, path)
		}
	}
	return nil
}

// pluginAnswer is a plugin's sigil answered by the plugin. What was sent goes
// to HandleHTTP on the sigil's path, below /api/{plugin} as every plugin path
// arrives: in the query for a GET or a DELETE, as a JSON object otherwise, each
// value as text. The plugin is looked up on every asking, because a restart is
// a new process and a new connection.
//
// A declared route names nothing it takes or gives, so what arrived goes to
// the plugin whole, and what the plugin says comes back as it said it.
func (s *QNTXServer) pluginAnswer(plugin string, held *protocol.Sigil, declared bool) sigil.Answer {
	return func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
		failed := func(err error) (any, *protocol.Refusal) {
			s.logger.Errorw("a plugin's sigil failed", "plugin", plugin, "sigil", held.GetName(), "error", err)
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("of-failed", "held", held.GetName(), "plugin", plugin, "error", err.Error())}
		}

		p, ok := s.pluginRegistry.Get(plugin)
		if !ok || !s.pluginRegistry.IsReady(plugin) {
			return failed(errors.Newf("%s is not loaded", plugin))
		}
		holder, holds := p.(signaHolder)
		if !holds {
			return failed(errors.Newf("%s cannot be asked a sigil", plugin))
		}

		// A declared route is handed what arrived whole; a sigil, what was sent.
		carried := map[string]any{}
		if declared {
			maps.Copy(carried, sigil.Arrived(ctx))
		} else {
			for name, value := range sent {
				carried[name] = value
			}
		}
		req, err := forwarded(plugin, held, carried, ctx)
		if err != nil {
			return failed(err)
		}

		// A stranger on an ANYONE sigil is asked through and handed no store:
		// only an admitted caller has a namespace to act in.
		if admitted, gated := auth.AdmissionFrom(ctx); gated {
			token, done, err := s.openCall(admitted)
			var notYours callRefused
			if errors.As(err, &notYours) {
				return nil, notYours.refusal
			}
			if err != nil {
				return failed(err)
			}
			defer done()
			caller, open := s.callerOf(token)
			if !open {
				return failed(errors.Newf("the call to %s closed before it was handed", plugin))
			}
			req.Headers = append(req.Headers,
				&protocol.HTTPHeader{Name: HeaderStoreToken, Values: []string{token}},
				&protocol.HTTPHeader{Name: HeaderNamespace, Values: []string{caller.Namespace}})
		}
		resp, err := holder.AnswerHTTP(ctx, req)
		if err != nil {
			return failed(errors.Wrapf(err, "%s %s did not answer", req.GetMethod(), req.GetPath()))
		}

		if resp.GetStatusCode() >= 200 && resp.GetStatusCode() < 300 {
			if !declared {
				if err := sigil.Holds(held, resp.GetBody()); err != nil {
					return failed(err)
				}
			}
			return json.RawMessage(resp.GetBody()), nil
		}
		if declared {
			return nil, &protocol.Refusal{Why: whyOf(resp.GetStatusCode()), Says: strings.TrimSpace(string(resp.GetBody()))}
		}
		refusal, err := refusedBy(resp)
		if err != nil {
			return failed(errors.Wrapf(err, "%s %s answered %d", req.GetMethod(), req.GetPath(), resp.GetStatusCode()))
		}
		return nil, refusal
	}
}

// forwarded is the request a plugin is handed for one asking.
func forwarded(plugin string, held *protocol.Sigil, carried map[string]any, ctx context.Context) (*protocol.HTTPRequest, error) {
	method := held.GetHttp().GetMethod()
	req := &protocol.HTTPRequest{
		Method: method,
		Path:   strings.TrimPrefix(held.GetHttp().GetPath(), "/api/"+plugin),
	}
	if carriesBody(method) {
		body, err := json.Marshal(carried)
		if err != nil {
			return nil, errors.Wrapf(err, "what was sent to %s did not marshal", held.GetName())
		}
		req.Body = body
		req.Headers = append(req.Headers, &protocol.HTTPHeader{Name: "Content-Type", Values: []string{"application/json"}})
	} else {
		// The path with what was carried as its query, which a URL leaves off
		// when nothing was.
		query := url.Values{}
		for name, value := range carried {
			query.Set(name, fmt.Sprint(value))
		}
		req.Path = (&url.URL{Path: req.Path, RawQuery: query.Encode()}).String()
	}

	// Who is asking, each header saying what the admission holds as it holds
	// it, as on every request the node proxies to a plugin. A node with no
	// login admits nobody by name, and says nobody.
	//
	// "i know i minted the oauth specifically for Manus to use and the
	// token even has a name"
	req.Headers = append(req.Headers, grpc.HeadersFor(ctx)...)
	return req, nil
}

// refusedBy is a plugin saying no, in the sigil's terms. A plugin refuses with
// a status and a JSON protocol.Refusal; one whose refusal names no why key is
// read by its status, a why naming no kind of no is refused, and one whose body
// is not a refusal is the plugin failing.
func refusedBy(resp *protocol.HTTPResponse) (*protocol.Refusal, error) {
	var said map[string]json.RawMessage
	if err := json.Unmarshal(resp.GetBody(), &said); err != nil {
		return nil, errors.Wrapf(err, "the answer is not a refusal: %s", resp.GetBody())
	}
	var says, param string
	if err := readRefusalKey(said, "says", &says); err != nil {
		return nil, errors.Wrapf(err, "the refusal does not say: %s", resp.GetBody())
	}
	text, err := named.TextOf("the refusal's says", says)
	if err != nil {
		return nil, errors.Wrapf(err, "the refusal says nothing: %s", resp.GetBody())
	}
	if _, sent := said["param"]; sent {
		if err := readRefusalKey(said, "param", &param); err != nil {
			return nil, errors.Wrapf(err, "the refusal's param is not text: %s", resp.GetBody())
		}
	}
	why := whyOf(resp.GetStatusCode())
	if _, sent := said["why"]; sent {
		if err := readRefusalKey(said, "why", &why); err != nil {
			return nil, errors.Wrapf(err, "the refusal's why is not text: %s", resp.GetBody())
		}
	}
	if !slices.Contains(kindsOfNo, why) {
		return nil, errors.Newf("%q is not a kind of no", why)
	}
	return &protocol.Refusal{Why: why, Param: param, Says: text.String()}, nil
}

// readRefusalKey reads one key of a refusal as text, refusing a key that is not
// there or does not hold text.
func readRefusalKey(said map[string]json.RawMessage, key string, into *string) error {
	raw, sent := said[key]
	if !sent {
		return errors.Newf("the refusal names no %s", key)
	}
	return errors.Wrapf(json.Unmarshal(raw, into), "the refusal's %s is %s", key, raw)
}

// kindsOfNo is every kind of no a plugin's refusal may say.
var kindsOfNo = []string{sigil.Missing, sigil.NotOneOf, sigil.Invalid, sigil.NotFound, sigil.NotAllowed, sigil.Failed}

// whyOf is the kind of no a plugin's status says, when it says no other.
func whyOf(status int32) string {
	switch status {
	case http.StatusBadRequest:
		return sigil.Invalid
	case http.StatusNotFound:
		return sigil.NotFound
	case http.StatusForbidden:
		return sigil.NotAllowed
	}
	return sigil.Failed
}

// ServePluginSigils serves again with the signa every ready plugin holds now.
// A plugin's sigils arrive with its Initialize, after the node has opened, and
// a restart may hand different ones.
//
// The node has opened by then: plugins load on onReady, which Start fires
// once open has built what the node serves, and a restart is of a plugin
// loaded so.
func (s *QNTXServer) ServePluginSigils() {
	s.opening.Lock()
	defer s.opening.Unlock()
	s.answerSigils()
	unnamed, err := s.reopenHeld()
	if err != nil {
		s.logger.Errorw("Plugin sigils are not served; what the node serves is unchanged", "error", err)
		return
	}
	s.logger.Debugw("Plugin sigils served", "unnamed", unnamed)
}
