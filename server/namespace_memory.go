package server

import (
	"maps"
	"net/http"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/storage"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/server/auth"
	serverembeddings "github.com/teranos/QNTX/server/embeddings"
	"github.com/teranos/QNTX/server/namespaces"
	errors "github.com/teranos/sacred-error"
)

// "a namespace remembers by meaning, in Qdrant."
//
// 「[Fable 5.2] memory is what one namespace remembers by meaning with: its embeddings, the」
// 「[Fable 5.2] index their vectors are kept in, and what embeds an attestation made there.」
type memory struct {
	namespace string
	store     *storage.EmbeddingStore
	rich      *storage.RichStore
	index     *routedIndex
	// 「[Fable 5.2] observer embeds what is attested here; nil until an embedding provider」
	// 「[Fable 5.2] has registered.」
	observer *serverembeddings.EmbeddingObserver
}

// 「[Fable 5.2] memoryIn is the memory of the namespace named, nil when that namespace has」
// 「[Fable 5.2] not started one.」
func (s *QNTXServer) memoryIn(namespace string) *memory {
	s.memoriesMu.Lock()
	defer s.memoriesMu.Unlock()
	return s.memories[namespace]
}

// 「[Fable 5.2] allMemories is every started namespace's memory, by namespace.」
func (s *QNTXServer) allMemories() map[string]*memory {
	s.memoriesMu.Lock()
	defer s.memoriesMu.Unlock()
	return maps.Clone(s.memories)
}

// 「[Fable 5.2] memorySubsystem is the step a namespace runs when it starts: what is」
// 「[Fable 5.2] attested in it is embedded into it, and found by meaning in it.」
type memorySubsystem struct{}

func (memorySubsystem) Name() string { return "memory" }

func (memorySubsystem) Start(u *namespaces.Universe) error {
	s := GetDefaultServer()
	if s == nil || u == nil {
		return nil
	}
	// 「[Fable 5.2] The default's memory is made at boot by the embedding subsystem.」
	if u.Name() == s.held.ServedUniverse().Name() {
		return nil
	}
	return s.rememberIn(u)
}

// 「[Fable 5.2] embeddingsFor is the embeddings and attestations of the namespace a request」
// 「[Fable 5.2] is asked in.」
func (s *QNTXServer) embeddingsFor(r *http.Request) (*storage.EmbeddingStore, ats.AttestationStore, error) {
	admitted, gated := auth.AdmissionFrom(r.Context())
	u, err := s.universeFor(admitted, gated)
	if err != nil {
		return nil, nil, err
	}
	if u.Embeddings() == nil {
		return nil, nil, errors.Newf("%s has no embeddings of its own to be searched by meaning", u.Name())
	}
	return u.Embeddings(), u.Store(), nil
}

// 「[Fable 5.2] rememberIn hands one namespace's embeddings an index named for it, and」
// 「[Fable 5.2] embeds what is attested there from now on.」
func (s *QNTXServer) rememberIn(u *namespaces.Universe) error {
	name := u.Name()
	if u.Embeddings() == nil {
		return errors.Newf("%s has no embeddings of its own to remember by meaning with", name)
	}
	here := &memory{
		namespace: name,
		store:     u.Embeddings(),
		rich:      u.Rich(),
		index:     &routedIndex{s: s, namespace: name},
	}
	here.store.SetIndex(here.index)

	// 「[Fable 5.2] Switched off and on again, a namespace gets a new memory and the」
	// 「[Fable 5.2] observer before stops hearing it.」
	s.memoriesMu.Lock()
	before := s.memories[name]
	if s.memories == nil {
		s.memories = map[string]*memory{}
	}
	s.memories[name] = here
	s.memoriesMu.Unlock()
	if before != nil && before.observer != nil {
		storage.UnregisterObserver(name, before.observer)
	}

	if s.embeddingService != nil {
		s.embedIn(here)
	}
	// 「[Fable 5.2] What this namespace kept while no index took it is offered to the」
	// 「[Fable 5.2] provider there is, off the caller's time.」
	s.indexKeptIn(here)
	return nil
}

// 「[Fable 5.2] embedIn makes what is attested in one namespace be embedded into it, by the」
// 「[Fable 5.2] embedding provider there is now.」
func (s *QNTXServer) embedIn(here *memory) {
	if here.observer != nil {
		storage.UnregisterObserver(here.namespace, here.observer)
	}
	served := here.namespace == s.held.ServedUniverse().Name()
	// 「[Fable 5.2] Projections are drawn on the default's canvas, from the default's embeddings.」
	var project func(embeddingID string, embedding []float32)
	if served {
		project = s.projectToCanvas
	}
	observer := serverembeddings.NewEmbeddingObserver(
		s.embeddingService,
		here.store,
		here.rich,
		s.logger.Named("auto-embed").With("namespace", here.namespace),
		float32(appcfg.GetFloat64("embeddings.cluster_threshold")),
		project,
		serverembeddings.ModelNamesFromPaths(appcfg.GetStringSlice("cyrnel.models")),
	)
	// 「[Fable 5.2] The namespace's own watchers match on what was embedded here.」
	engine := s.engineIn(here.namespace)
	if served {
		engine = s.watcherEngine
	}
	if engine != nil {
		observer.SetOnEmbedded(engine.OnAttestationEmbedded)
	}
	if engine != nil && !served {
		engine.SetEmbeddingService(&watcherEmbeddingAdapter{svc: s.embeddingService})
		engine.SetEmbeddingSearcher(&watcherSearchAdapter{store: here.store})
		if err := engine.ReloadWatchers(); err != nil {
			s.logger.Errorw("Embedding watchers are not live; they will not fire until the namespace starts again",
				"namespace", here.namespace, "error", err)
		}
	}
	if served {
		s.embeddingClusterInvalidator = observer.InvalidateClusterCache
	}
	here.observer = observer
	storage.RegisterObserver(here.namespace, observer)
}

// 「[Fable 5.2] indexKeptIn offers one namespace's kept embeddings to the vector search」
// 「[Fable 5.2] provider, off the caller's time.」
func (s *QNTXServer) indexKeptIn(here *memory) {
	if router, _, refused := s.vectorRouter(); refused != nil || router == nil {
		return
	}
	go func() {
		kept, err := here.store.IndexKept()
		if err != nil {
			s.logger.Errorw("Kept embeddings were not all indexed by the vector search provider",
				"namespace", here.namespace, "indexed", kept, "error", err)
			return
		}
		s.logger.Infow("Kept embeddings indexed by the vector search provider", "namespace", here.namespace, "indexed", kept)
	}()
}
