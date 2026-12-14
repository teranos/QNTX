package grpc

import (
	"context"
	"crypto/rand"
	"net"
	"sync"
	"sync/atomic"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/internal/sacred"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/pulse/async"
	"github.com/teranos/QNTX/pulse/schedule"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
	"google.golang.org/grpc"
)

// ServiceEndpoints is where each service the node runs for plugins answers,
// or why the node runs without it, and the token plugins reach them with.
type ServiceEndpoints struct {
	ATSStore     ServiceEndpoint
	Queue        ServiceEndpoint
	Schedule     ServiceEndpoint
	FileService  ServiceEndpoint
	LLM          ServiceEndpoint
	Embedding    ServiceEndpoint
	VectorSearch ServiceEndpoint
	Search       ServiceEndpoint
	Fetch        ServiceEndpoint
	Mail         ServiceEndpoint
	GitHub       ServiceEndpoint
	Sigil        ServiceEndpoint
	AuthToken    string
}

// Endpoints is the endpoints as they are: what a fixed set of them holds.
func (e ServiceEndpoints) Endpoints() ServiceEndpoints { return e }

// ServicesManager manages gRPC service servers for plugin callbacks
type ServicesManager struct {
	atsStoreServer     *grpc.Server
	atsStore           *services.ATSStoreServer // for stream cancellation on plugin restart
	queueServer        *grpc.Server
	scheduleServer     *grpc.Server
	scheduleSrv        *services.ScheduleServer // handed the callers of open sigil calls
	openRun            atomic.Pointer[OpenRun]
	fileServiceServer  *grpc.Server
	keepFile           services.FileKeeper // how the node keeps a file a plugin brings
	fileSrv            *services.FileServiceServer
	llmServer          *grpc.Server
	llm                routing[*services.LLMServer]
	llmConfig          config.LLMConfig
	embeddingServer    *grpc.Server
	embeddingRouter    *services.EmbeddingServer // Exposed for late backend registration
	vectorSearchServer *grpc.Server
	vectorSearchRouter *services.VectorSearchServer // Exposed for provider registration after plugin init
	searchServer       *grpc.Server
	search             routing[*services.SearchServer]
	fetchServer        *grpc.Server
	fetchSrv           *services.FetchServer // for version resolver injection
	fetchCfg           config.FetchConfig
	node               string // The node's DID, who writes what a plugin named no actor for
	mailServer         *grpc.Server
	mailSrv            *services.MailServer // wired once the node has Users and its DID
	githubServer       *grpc.Server
	sigilServer        *grpc.Server
	sigilSrv           *services.SigilServer // 「[Opus 5.5] handed what asks the node's sigils once they are served」
	github             handedGitHub // the node's GitHubService, handed before Start
	logger             *zap.SugaredLogger
	// running is every service server that started, in the order it did.
	running []*grpc.Server

	// Where each service answers, or why the node runs without it. QNTX boots
	// without a service that did not start, and runs on without one that
	// stopped serving, so the reason outlives both: a plugin initialized after
	// is handed it in place of an address.
	endpointsMu sync.Mutex
	endpoints   ServiceEndpoints
}

// Endpoints is where each service answers now, or why the node runs without it.
func (m *ServicesManager) Endpoints() ServiceEndpoints {
	m.endpointsMu.Lock()
	defer m.endpointsMu.Unlock()
	return m.endpoints
}

// degrade is the endpoint of a service QNTX runs without: why it does, said
// loudly, and handed to every plugin in place of an address.
func (m *ServicesManager) degrade(service string, err error) ServiceEndpoint {
	m.logger.Errorw("Service is not running; plugins are told why when they ask for it",
		"service", service, "error", err)
	return NotRunning(errors.Wrapf(err, "the %s service is not running", service))
}

// routing is a router providers register with once their plugin is up, or why
// the node runs without it.
type routing[R any] interface {
	// routes is the router, or why the node runs without it.
	routes() (R, error)
}

// routed is the router the node runs.
type routed[R any] struct {
	router R
}

// unrouted is a node running without the router, and why.
type unrouted[R any] struct {
	why error
}

func (r routed[R]) routes() (R, error) { return r.router, nil }

func (u unrouted[R]) routes() (R, error) {
	var none R
	return none, u.why
}

// NewServicesManager creates a new services manager. node is the node's DID.
// Until the node hands over how to mint a run's store token, minting one is
// refused.
func NewServicesManager(llmCfg config.LLMConfig, fetchCfg config.FetchConfig, node string, logger *zap.SugaredLogger) *ServicesManager {
	m := &ServicesManager{
		llmConfig: llmCfg,
		fetchCfg:  fetchCfg,
		node:      node,
		logger:    logger,
		llm:       unrouted[*services.LLMServer]{why: errors.New("the LLM service has not started")},
		search:    unrouted[*services.SearchServer]{why: errors.New("the search service has not started")},
		github:    githubNotHanded{},
	}
	notYet := OpenRun(func(_, namespace string) (string, func(), error) {
		return "", nil, errors.Newf("the node has not handed over how to mint a store token for namespace %s yet", namespace)
	})
	m.openRun.Store(&notYet)
	return m
}

// Start starts the gRPC service servers with dynamic port allocation.
// filesDir is the path to stored files (for the FileService).
//
// The services the node hands things to after Start (the ATS store, schedule,
// fetch and mail services) are made before any listens, so each is there
// whether or not its server came to serve.
//
// The ATS store, queue, schedule and file services are what every plugin is
// joined by, so one that does not start fails Start. Each other one that does
// not start is held with why, and the node boots without it.
func (m *ServicesManager) Start(ctx context.Context, store ats.AttestationStore, queue *async.Queue, scheduleStore *schedule.Store, filesDir string) error {
	// The token plugins reach every service with
	authToken := rand.Text()
	m.atsStore = services.NewATSStoreServer(store, authToken, m.node, m.logger)
	m.scheduleSrv = services.NewScheduleServer(scheduleStore, authToken, m.logger)
	m.fetchSrv = services.NewFetchServer(store, authToken, m.node, m.fetchCfg, m.logger)
	m.mailSrv = services.NewMailServer(authToken, m.logger)
	m.sigilSrv = services.NewSigilServer(authToken)

	m.endpointsMu.Lock()
	defer m.endpointsMu.Unlock()
	m.endpoints.AuthToken = authToken

	// Start ATSStore service
	atsStoreAddr, err := m.startATSStoreService(ctx)
	if err != nil {
		return errors.Wrap(err, "failed to start ATS store service")
	}
	m.endpoints.ATSStore = ServingAt(atsStoreAddr)

	// Start Queue service
	queueAddr, err := m.startQueueService(ctx, queue, authToken)
	if err != nil {
		m.stopRunning()
		return errors.Wrap(err, "failed to start queue service")
	}
	m.endpoints.Queue = ServingAt(queueAddr)

	// Start Schedule service
	scheduleAddr, err := m.startScheduleService(ctx)
	if err != nil {
		m.stopRunning()
		return errors.Wrap(err, "failed to start schedule service")
	}
	m.endpoints.Schedule = ServingAt(scheduleAddr)

	// Start File service
	fileServiceAddr, err := m.startFileService(ctx, filesDir, authToken)
	if err != nil {
		m.stopRunning()
		return errors.Wrap(err, "failed to start file service")
	}
	m.endpoints.FileService = ServingAt(fileServiceAddr)

	// Start LLM service (starts empty, providers register after plugin init)
	m.endpoints.LLM = m.startOptional("llm", func() (string, error) {
		addr, err := m.startLLMService(ctx, store)
		if err != nil {
			m.llm = unrouted[*services.LLMServer]{why: errors.Wrap(err, "the LLM service did not start")}
		}
		return addr, err
	})

	// Start Embedding service (starts empty, backend registers after embedding engine init)
	m.endpoints.Embedding = m.startOptional("embedding", func() (string, error) {
		return m.startEmbeddingService(ctx, authToken)
	})

	// Start VectorSearch service (starts empty, provider registers after plugin init)
	m.endpoints.VectorSearch = m.startOptional("vectorsearch", func() (string, error) {
		return m.startVectorSearchService(ctx, authToken)
	})

	// Start Search service (starts empty, provider registers after plugin init)
	m.endpoints.Search = m.startOptional("search", func() (string, error) {
		addr, err := m.startSearchService(ctx)
		if err != nil {
			m.search = unrouted[*services.SearchServer]{why: errors.Wrap(err, "the search service did not start")}
		}
		return addr, err
	})

	// Start Fetch service
	m.endpoints.Fetch = m.startOptional("fetch", func() (string, error) {
		return m.startFetchService(ctx)
	})

	// Start Mail service (sends nothing until the node wires it: ADR-041)
	m.endpoints.Mail = m.startOptional("mail", func() (string, error) {
		return m.startMailService(ctx)
	})

	// Start GitHub service, as the namespace each plugin stands in (ADR-043)
	m.endpoints.GitHub = m.startOptional("github", func() (string, error) {
		return m.startGitHubService(ctx)
	})

	// 「[Opus 5.5] Start the sigil service: every sigil the node serves, asked by a plugin.」
	m.endpoints.Sigil = m.startOptional("sigil", func() (string, error) {
		return m.startSigilService(ctx)
	})

	return nil
}

// handedGitHub is whether the node handed the manager its GitHubService.
type handedGitHub interface{ handsGitHub() }

// githubHanded is the node's GitHubService, and how a plugin's token names its namespace.
type githubHanded struct {
	server     *services.GitHubServer
	namespaces services.PluginNamespaces
}

// githubNotHanded is a manager the node handed no GitHubService.
type githubNotHanded struct{}

func (githubHanded) handsGitHub()    {}
func (githubNotHanded) handsGitHub() {}

// TODO(forge): The manager holds the GitHubServer. Plugins' calls to a forge go through a Forge, chosen by the repository's host.
// SetGitHub hands the manager the node's GitHubService, and how a plugin's
// token names the namespace it stands in. Handed before Start, or Start runs
// without it and says so.
func (m *ServicesManager) SetGitHub(server *services.GitHubServer, namespaces services.PluginNamespaces) {
	m.github = githubHanded{server: server, namespaces: namespaces}
}

func (m *ServicesManager) startGitHubService(ctx context.Context) (string, error) {
	handed, ok := m.github.(githubHanded)
	if !ok {
		return "", errors.Newf("the node handed no GitHubService before its plugin services started (%T)", m.github)
	}
	listener, err := listenLocal()
	if err != nil {
		return "", err
	}

	m.githubServer = grpc.NewServer(grpc.UnaryInterceptor(handed.server.ForPlugins(handed.namespaces)))
	protocol.RegisterGitHubServiceServer(m.githubServer, handed.server)

	return m.serveAt(ctx, "GitHub", m.githubServer, listener, &m.endpoints.GitHub), nil
}

// startOptional starts a service the node boots without when it does not
// start: where it answers, or why the node runs without it.
func (m *ServicesManager) startOptional(service string, start func() (string, error)) ServiceEndpoint {
	addr, err := start()
	if err != nil {
		return m.degrade(service, errors.Wrap(err, "it did not start"))
	}
	return ServingAt(addr)
}

// listenLocal listens on a dynamic port. It is 127.0.0.1 and not "localhost",
// to avoid IPv6 [::1] resolution.
func listenLocal() (net.Listener, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, errors.Wrap(err, "failed to listen")
	}
	return listener, nil
}

// serveAt runs one gRPC service on the listener and says where it answers.
func (m *ServicesManager) serveAt(
	ctx context.Context, name string, server *grpc.Server, listener net.Listener, at *ServiceEndpoint,
) string {
	m.serve(ctx, name, server, listener, at)

	addr := listener.Addr().String()
	m.logger.Debugw(name+" service started", "address", addr)
	return addr
}

// serve runs one gRPC service: it answers on the listener until that closes,
// and stops gracefully when ctx is done.
//
// Both goroutines go through sacred. These are where a plugin's own code is
// reached, so a panic in a handler was the end of the node — which made every
// plugin a way to stop everything else running on it. Ten services had a
// hand-written copy of this pair, twenty of the eighty-eight goroutines the
// node could die inside without saying anything.
//
// A service that stops serving is one plugins run without from then on: at
// is its endpoint, and becomes why.
func (m *ServicesManager) serve(
	ctx context.Context, name string, server *grpc.Server, listener net.Listener, at *ServiceEndpoint,
) {
	m.running = append(m.running, server)
	sacred.Go("grpc."+name+".shutdown", func() {
		<-ctx.Done()
		m.logger.Debugw("Context cancelled, stopping service", "service", name)
		server.GracefulStop()
	})
	sacred.Go("grpc."+name+".serve", func() {
		if err := server.Serve(listener); err != nil {
			stopped := m.degrade(name, errors.Wrapf(err, "it stopped serving at %s", listener.Addr()))
			m.endpointsMu.Lock()
			defer m.endpointsMu.Unlock()
			*at = stopped
		}
	})
}

// 「[Opus 5.5] atsStoreCallMost is the most one call to the node's ATSStore holds: what its」
// 「[Opus 5.5] server takes in, and what a batch from a plugin is split under.」
const atsStoreCallMost = 4 << 20

// startATSStoreService starts the ATSStore gRPC service
func (m *ServicesManager) startATSStoreService(ctx context.Context) (string, error) {
	listener, err := listenLocal()
	if err != nil {
		return "", err
	}

	// Create gRPC server
	m.atsStoreServer = grpc.NewServer(grpc.MaxRecvMsgSize(atsStoreCallMost))
	protocol.RegisterATSStoreServiceServer(m.atsStoreServer, m.atsStore)

	return m.serveAt(ctx, "ATSStore", m.atsStoreServer, listener, &m.endpoints.ATSStore), nil
}

// startQueueService starts the Queue gRPC service
func (m *ServicesManager) startQueueService(ctx context.Context, queue *async.Queue, authToken string) (string, error) {
	listener, err := listenLocal()
	if err != nil {
		return "", err
	}

	// Create gRPC server
	m.queueServer = grpc.NewServer()
	queueServer := services.NewQueueServer(queue, authToken, m.logger)
	protocol.RegisterQueueServiceServer(m.queueServer, queueServer)

	return m.serveAt(ctx, "Queue", m.queueServer, listener, &m.endpoints.Queue), nil
}

// startScheduleService starts the Schedule gRPC service
func (m *ServicesManager) startScheduleService(ctx context.Context) (string, error) {
	listener, err := listenLocal()
	if err != nil {
		return "", err
	}

	// Create gRPC server
	m.scheduleServer = grpc.NewServer()
	protocol.RegisterScheduleServiceServer(m.scheduleServer, m.scheduleSrv)

	return m.serveAt(ctx, "Schedule", m.scheduleServer, listener, &m.endpoints.Schedule), nil
}

// KeepFilesWith hands the manager how the node keeps a file a plugin brings.
// It is called before Start.
func (m *ServicesManager) KeepFilesWith(keep services.FileKeeper) { m.keepFile = keep }

// startFileService starts the File gRPC service
func (m *ServicesManager) startFileService(ctx context.Context, filesDir string, authToken string) (string, error) {
	listener, err := listenLocal()
	if err != nil {
		return "", err
	}

	// "i see, we would want the real original for this"
	// A plugin hands a file whole in one message: as large as a person may upload, and its framing.
	m.fileServiceServer = grpc.NewServer(grpc.MaxRecvMsgSize(services.KeepFileMost))
	fileServer := services.NewFileServiceServer(filesDir, authToken, m.logger)
	fileServer.KeepWith(m.keepFile)
	m.fileSrv = fileServer
	protocol.RegisterFileServiceServer(m.fileServiceServer, fileServer)

	return m.serveAt(ctx, "File", m.fileServiceServer, listener, &m.endpoints.FileService), nil
}

// startLLMService starts the LLM routing gRPC service.
// The server starts empty — providers register after their own initialization completes.
func (m *ServicesManager) startLLMService(ctx context.Context, store ats.AttestationStore) (string, error) {
	listener, err := listenLocal()
	if err != nil {
		return "", err
	}

	router := services.NewLLMServer(m.llmConfig, store, m.logger)
	m.llm = routed[*services.LLMServer]{router: router}
	m.llmServer = grpc.NewServer()
	protocol.RegisterLLMServiceServer(m.llmServer, router)

	return m.serveAt(ctx, "LLM", m.llmServer, listener, &m.endpoints.LLM), nil
}

// startEmbeddingService starts the Embedding gRPC service.
// The server starts empty — the backend registers after the embedding engine initializes.
func (m *ServicesManager) startEmbeddingService(ctx context.Context, authToken string) (string, error) {
	listener, err := listenLocal()
	if err != nil {
		return "", err
	}

	m.embeddingRouter = services.NewEmbeddingServer(authToken, m.logger)
	m.embeddingServer = grpc.NewServer()
	protocol.RegisterEmbeddingServiceServer(m.embeddingServer, m.embeddingRouter)

	return m.serveAt(ctx, "Embedding", m.embeddingServer, listener, &m.endpoints.Embedding), nil
}

// startVectorSearchService starts the VectorSearch routing gRPC service.
// The server starts empty — the provider registers after its own initialization completes.
func (m *ServicesManager) startVectorSearchService(ctx context.Context, authToken string) (string, error) {
	listener, err := listenLocal()
	if err != nil {
		return "", err
	}

	m.vectorSearchRouter = services.NewVectorSearchServer(authToken, m.logger)
	m.vectorSearchServer = grpc.NewServer()
	protocol.RegisterVectorSearchServiceServer(m.vectorSearchServer, m.vectorSearchRouter)

	return m.serveAt(ctx, "VectorSearch", m.vectorSearchServer, listener, &m.endpoints.VectorSearch), nil
}

// startSearchService starts the Search routing gRPC service.
// The server starts empty — the provider registers after its own initialization completes.
func (m *ServicesManager) startSearchService(ctx context.Context) (string, error) {
	listener, err := listenLocal()
	if err != nil {
		return "", err
	}

	router := services.NewSearchServer(m.logger)
	m.search = routed[*services.SearchServer]{router: router}
	m.searchServer = grpc.NewServer()
	protocol.RegisterSearchServiceServer(m.searchServer, router)

	return m.serveAt(ctx, "Search", m.searchServer, listener, &m.endpoints.Search), nil
}

func (m *ServicesManager) startFetchService(ctx context.Context) (string, error) {
	listener, err := listenLocal()
	if err != nil {
		return "", err
	}

	m.fetchServer = grpc.NewServer()
	protocol.RegisterFetchServiceServer(m.fetchServer, m.fetchSrv)

	return m.serveAt(ctx, "Fetch", m.fetchServer, listener, &m.endpoints.Fetch), nil
}

func (m *ServicesManager) startMailService(ctx context.Context) (string, error) {
	listener, err := listenLocal()
	if err != nil {
		return "", err
	}

	m.mailServer = grpc.NewServer()
	protocol.RegisterMailServiceServer(m.mailServer, m.mailSrv)

	return m.serveAt(ctx, "Mail", m.mailServer, listener, &m.endpoints.Mail), nil
}

func (m *ServicesManager) startSigilService(ctx context.Context) (string, error) {
	listener, err := listenLocal()
	if err != nil {
		return "", err
	}

	m.sigilServer = grpc.NewServer()
	protocol.RegisterSigilServiceServer(m.sigilServer, m.sigilSrv)

	return m.serveAt(ctx, "Sigil", m.sigilServer, listener, &m.endpoints.Sigil), nil
}

// 「[Opus 5.5] SetSigilAsker hands the sigil service what asks the node's sigils. Until then a」
// 「[Opus 5.5] plugin asking one is told the node has not finished starting.」
func (m *ServicesManager) SetSigilAsker(asker services.SigilAsker) {
	m.sigilSrv.SetAsker(asker)
}

// MailServer is the mail service, for what the node mails in its own name
// (ADR-042). Made by Start whether or not its server came to serve plugins.
func (m *ServicesManager) MailServer() *services.MailServer {
	return m.mailSrv
}

// SetMail hands the mail service what it sends with. Until then a plugin
// asking to send is told the node has not finished starting.
func (m *ServicesManager) SetMail(w services.MailWiring) {
	m.mailSrv.Wire(w)
}

// SetVersionResolver installs a source→version resolver on ATSStore and Fetch services.
// Call after plugin registry is populated so attestations carry source_version automatically.
func (m *ServicesManager) SetVersionResolver(resolver services.VersionResolver) {
	m.atsStore.SetVersionResolver(resolver)
	m.fetchSrv.SetVersionResolver(resolver)
	m.mailSrv.SetVersionResolver(resolver)
}

// SetCallStores hands the ATS store service the stores of the calls plugins are
// answering, so a plugin reads and writes where its caller acts.
func (m *ServicesManager) SetCallStores(calls services.CallStores) {
	m.atsStore.SetCallStores(calls)
}

// SetPluginStores hands the ATS store and fetch services the stores of the
// namespaces plugins stand in, by the tokens the node handed them (ADR-046).
func (m *ServicesManager) SetPluginStores(plugins services.PluginStores) {
	m.atsStore.SetPluginStores(plugins)
	m.fetchSrv.SetPluginStores(plugins)
}

// SetPluginNames hands the mail service which plugin each token the node handed out is for.
func (m *ServicesManager) SetPluginNames(plugins services.PluginNames) {
	m.mailSrv.SetPluginNames(plugins)
	m.sigilSrv.SetPluginNames(plugins)
	// The file service knows a plugin by its own token too: one standing in a
	// namespace is handed that and not the shared one.
	if m.fileSrv != nil {
		m.fileSrv.SetPluginNames(plugins)
	}
}

// SetCallers hands the schedule service the callers of the calls plugins are
// answering, so a schedule created during one remembers who created it and
// where.
func (m *ServicesManager) SetCallers(callers services.Callers) {
	m.scheduleSrv.SetCallers(callers)
}

// OpenRun mints a store token for one run of a job, reaching the store of the
// namespace the schedule's creator acted in, and what closes it once the run
// is done.
type OpenRun func(userID, namespace string) (token string, done func(), err error)

// SetOpenRun hands the manager how the node mints a run's store token.
func (m *ServicesManager) SetOpenRun(open OpenRun) {
	m.openRun.Store(&open)
}

// OpenRunFor mints a run's store token, or says why none can be: until the
// node hands over how, NewServicesManager's refusal answers.
func (m *ServicesManager) OpenRunFor(userID, namespace string) (string, func(), error) {
	return (*m.openRun.Load())(userID, namespace)
}

// GetSearchRouter returns the search router for provider registration, or
// why the node runs without one.
func (m *ServicesManager) GetSearchRouter() (*services.SearchServer, error) {
	return m.search.routes()
}

// SearchProvides is whether search is answered: the node runs its search
// router, and a provider registered with it.
func (m *ServicesManager) SearchProvides() bool {
	switch search := m.search.(type) {
	case routed[*services.SearchServer]:
		return search.router.HasProvider()
	case unrouted[*services.SearchServer]:
	}
	return false
}

// LLMProvides is whether the provider by this name answers through the
// node's LLM router: the node runs it, and the provider registered with it.
func (m *ServicesManager) LLMProvides(providerName string) bool {
	switch llm := m.llm.(type) {
	case routed[*services.LLMServer]:
		return llm.router.HasProvider(providerName)
	case unrouted[*services.LLMServer]:
	}
	return false
}

// ClearProviders forgets every search and LLM provider, so nothing routes to
// a plugin being stopped. A router the node runs without holds none.
func (m *ServicesManager) ClearProviders() {
	switch search := m.search.(type) {
	case routed[*services.SearchServer]:
		search.router.ClearProviders()
	case unrouted[*services.SearchServer]:
	}
	switch llm := m.llm.(type) {
	case routed[*services.LLMServer]:
		llm.router.ClearProviders()
	case unrouted[*services.LLMServer]:
	}
}

// CancelATSStreams cancels all active ATSStore streams.
// Called during plugin restart to free the database mutex before launching the new process.
func (m *ServicesManager) CancelATSStreams() {
	m.atsStore.CancelStreams()
}

// GetLLMRouter returns the LLM router for provider registration, or why the
// node runs without one.
func (m *ServicesManager) GetLLMRouter() (*services.LLMServer, error) {
	return m.llm.routes()
}

// GetEmbeddingRouter returns the embedding router for backend registration.
// Returns nil if the embedding service is not running.
func (m *ServicesManager) GetEmbeddingRouter() *services.EmbeddingServer {
	return m.embeddingRouter
}

// GetVectorSearchRouter returns the vector search router for provider registration.
// Returns nil if the vector search service is not running.
func (m *ServicesManager) GetVectorSearchRouter() *services.VectorSearchServer {
	return m.vectorSearchRouter
}

// Shutdown gracefully stops all service servers
func (m *ServicesManager) Shutdown() {
	m.logger.Debug("Shutting down plugin services")
	for _, server := range m.running {
		server.GracefulStop()
	}
	m.logger.Debug("Plugin services stopped")
}

// stopRunning stops every service that started, for a Start that cannot finish.
func (m *ServicesManager) stopRunning() {
	for _, server := range m.running {
		server.Stop()
	}
}
