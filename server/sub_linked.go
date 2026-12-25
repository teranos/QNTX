package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/watcher"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/pulse/async"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/namespaces"
	"github.com/teranos/QNTX/server/parity"
	"github.com/teranos/QNTX/server/reach"
	"github.com/teranos/QNTX/server/sigil"
	"github.com/teranos/QNTX/server/statusline"
	"github.com/teranos/QNTX/server/subsystem"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// The subsystems linked into this binary (ADR-056, server/subsystem). Each
// registered itself from the package that links it; this is where the node
// reads them: their rows stand, each is started with the node as its host,
// and what each declared it registers is checked to be there.
//
// Fatal: a subsystem is the build's own, and a build whose subsystem does not
// start is a build that is wrong, the way a line in the tablet naming a path
// nothing answers is.
type linkedSubsystem struct{}

func (linkedSubsystem) Name() string { return "linked" }

func (linkedSubsystem) Init(s *QNTXServer) error {
	for _, sub := range subsystem.Registered() {
		decl := sub.Declare()
		rows, err := subsystem.Standing(decl)
		if err != nil {
			return errors.Wrapf(err, "the subsystem %s declares a standing row that cannot stand", decl.GetName())
		}
		if err := watcher.Stand(rows...); err != nil {
			return errors.Wrapf(err, "the subsystem %s stood a row that cannot stand", decl.GetName())
		}
		// What its messages say, for its sigils' fields to be described from
		// when the signa are checked (signa.go, answeredOf).
		parity.AlsoSays(decl.GetSays())
		began := time.Now()
		if err := sub.Start(linkedHost{s}); err != nil {
			return errors.Wrapf(err, "the subsystem %s did not start", decl.GetName())
		}
		for _, name := range decl.GetHandlerNames() {
			if !s.daemon.Registry().Has(name) {
				return errors.Newf("the subsystem %s declares the built-in %s and registered none by that name", decl.GetName(), name)
			}
		}
		s.logger.Infow("A subsystem linked into this build started",
			"subsystem", decl.GetName(), "took_ms", time.Since(began).Milliseconds(), "signa", len(decl.GetSigna()), "standing", len(rows), "handlers", decl.GetHandlerNames(), "github_events", decl.GetGithubEvents())
	}
	return nil
}

// linkedSigna is every linked subsystem's signa, with their answers, served
// as the node's own (signa.go).
func (s *QNTXServer) linkedSigna() []sigil.Signum {
	var signa []sigil.Signum
	for _, sub := range subsystem.Registered() {
		signa = append(signa, subsystem.Signa(sub)...)
	}
	return signa
}

// deliveries is what each linked subsystem that reads this event answered to
// one delivery, under its name. A listener that failed is said under its name
// too, in the log and in the answer, and is not a failed delivery GitHub
// would hand in again.
func (s *QNTXServer) deliveries(ctx context.Context, event string, body []byte) map[string]any {
	var said map[string]any
	for _, sub := range subsystem.Registered() {
		decl := sub.Declare()
		if !slices.Contains(decl.GetGithubEvents(), event) {
			continue
		}
		listener, reads := sub.(subsystem.Delivered)
		if !reads {
			s.logger.Errorw("A subsystem names GitHub events and reads no delivery", "subsystem", decl.GetName(), "event", event)
			continue
		}
		if said == nil {
			said = map[string]any{}
		}
		answered, err := listener.Delivered(ctx, event, body)
		if err != nil {
			s.logger.Errorw("A subsystem did not read a delivery", "subsystem", decl.GetName(), "event", event, "error", err)
			said[decl.GetName()] = "error: " + err.Error()
			continue
		}
		said[decl.GetName()] = answered
	}
	return said
}

// linkedHost is the node as a subsystem is handed it: the methods of
// subsystem.Host, each over what the server already holds.
type linkedHost struct{ s *QNTXServer }

func (h linkedHost) Read(namespace string) (namespaces.Reading, error) {
	if h.s.held == nil {
		return nil, errors.New("no namespaces are held to read from")
	}
	return h.s.held.Read(namespace)
}

func (h linkedHost) Known() storage.Namespaces {
	if h.s.held == nil {
		return nil
	}
	return h.s.held.Known()
}

func (h linkedHost) StoreFor(ctx context.Context) (ats.AttestationStore, error) {
	caller := sigil.Caller(ctx)
	if caller == nil {
		return nil, errors.New("the asking carried no request to find the caller's namespace by")
	}
	return h.s.storeFor(caller)
}

func (h linkedHost) NamespaceFor(ctx context.Context) (string, error) {
	caller := sigil.Caller(ctx)
	if caller == nil {
		return "", errors.New("the asking carried no request to find the caller's namespace by")
	}
	admitted, gated := auth.AdmissionFrom(caller.Context())
	u, err := h.s.universeFor(admitted, gated)
	if err != nil {
		return "", err
	}
	return u.Name(), nil
}

func (h linkedHost) OfStandingRow(namespace string) (ats.AttestationStore, error) {
	if h.s.held == nil {
		return nil, errors.New("no namespaces are held to write in")
	}
	return h.s.held.OfStandingRow(namespace)
}

func (h linkedHost) Held(name string, migrations []subsystem.Migration) (subsystem.Held, error) {
	path, err := heldPath(h.s.dbPath, name)
	if err != nil {
		return nil, err
	}
	return h.s.holdStore(name, path, migrations)
}

// heldPath is where a subsystem's own DuckDB is kept: subsystems/<name>.duckdb
// beside the node's database. The name is one segment of a path.
func heldPath(dbPath, name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\'`) {
		return "", errors.Newf("%q names no file a subsystem's DuckDB can be kept in", name)
	}
	return filepath.Join(filepath.Dir(dbPath), "subsystems", name+".duckdb"), nil
}

func (h linkedHost) Registry() *async.HandlerRegistry { return h.s.daemon.Registry() }

func (h linkedHost) Enqueue(job *async.Job) error {
	if h.s.daemon == nil {
		return errors.New("the node has no daemon to enqueue a job on")
	}
	return h.s.daemon.GetQueue().Enqueue(job)
}

func (h linkedHost) WorkHeld() string {
	if h.s.daemon == nil {
		return ""
	}
	return h.s.daemon.WorkHeld()
}

func (h linkedHost) News() *statusline.NewsLog { return h.s.news }

func (h linkedHost) MintedBy(did string) (string, bool) { return h.s.authHandler.MintedBy(did) }

// 「[Fable 5.1] AskGitHub asks GitHubService one operation as the App's installation, and」
// 「[Fable 5.1] hands back GitHub's answer, or the service's own error as one.」
func (h linkedHost) AskGitHub(ctx context.Context, operation string, request any) ([]byte, error) {
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, errors.Wrapf(err, "what %s takes did not encode", operation)
	}
	relay, relayed, err := h.s.nodeRecords().Relay()
	if err != nil {
		return nil, errors.Wrapf(err, "whether %s goes through another node was not read", operation)
	}
	if relayed {
		return relayAsk(ctx, h.s.signedAsNode, relay, operation, raw)
	}
	answered, err := h.s.gitHubService().Ask(services.AsInstallation(ctx), operation, raw)
	if err != nil {
		return nil, err
	}
	var said struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(answered, &said); err != nil {
		return nil, errors.Wrapf(err, "what %s answered did not read", operation)
	}
	if !said.Success {
		return nil, errors.Newf("%s: %s", operation, said.Error)
	}
	return answered, nil
}

// 「[Opus 5.5] GitCredential is minted here when this node holds the App, else asked of」
// 「[Opus 5.5] the relay it asks GitHub through, as itself.」
func (h linkedHost) GitCredential(ctx context.Context, owner, repo string) (subsystem.GitCredential, error) {
	relay, relayed, err := h.s.nodeRecords().Relay()
	if err != nil {
		return subsystem.GitCredential{}, errors.Wrapf(err, "whether a credential for %s/%s is asked of another node was not read", owner, repo)
	}
	if relayed {
		return relayCredential(ctx, h.s.signedAsNode, relay, owner, repo)
	}
	minted, err := h.s.gitHubService().InstallationToken(ctx, owner, repo)
	if err != nil {
		return subsystem.GitCredential{}, errors.Wrapf(err, "no credential for %s/%s was minted", owner, repo)
	}
	return subsystem.GitCredential{Username: gitCredentialUser, Password: minted.Token}, nil
}

func (h linkedHost) Logger() *zap.SugaredLogger { return h.s.logger }

// Ask is a sigil the node serves, asked by a subsystem from inside the node:
// everything accessible through signa is there for a subsystem to call.
func (h linkedHost) Ask(ctx context.Context, signum, name string, arrived map[string]any) (any, *protocol.Refusal) {
	for _, served := range h.s.checkedSigna() {
		if served.GetName() != signum {
			continue
		}
		for _, held := range served.GetSigils() {
			if held.GetName() != name {
				continue
			}
			if !onSurface(held, reach.OverSubsystem) {
				return nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: governance.Say("is-not-asked-over-the-subsystem-surface", "signum", signum, "name", name)}
			}
			answer, answers := served.Answers[name]
			if !answers {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("has-nothing-that-answers-it", "signum", signum, "name", name)}
			}
			return sigil.Within(ctx, held, answer, arrived)
		}
	}
	return nil, &protocol.Refusal{Why: sigil.NotFound, Says: governance.Say("the-node-serves-no-sigil-of", "name", name, "signum", signum)}
}
