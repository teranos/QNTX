package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/internal/secretref"
	"github.com/teranos/QNTX/internal/slug"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

// Namespaces is the signum of the namespaces a node keeps (ADR-026, ADR-039):
// listing them, making one, switching one on or off, ending one, and emptying
// default.

func (s *QNTXServer) namespacesSignum() sigil.Signum {
	name := &protocol.Param{Name: "name", Required: true, Says: governance.Say("namespace-handlers-name")}
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "namespaces",
			Description: governance.Say("namespaces"),
			Tags:        []string{"namespaces", "tenancy", "ownership"},
			Oasf:        []string{"cybersecurity/identity_access_management/identity_administration"},
			Sigils: []*protocol.Sigil{
				{
					Name:   "list",
					Does:   governance.Say("namespaces-list"),
					Answer: "protocol.NamespacesList",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: "/api/namespaces"},
				},
				{
					Name:   "create",
					Does:   governance.Say("namespaces-create"),
					Takes:  []*protocol.Param{{Name: "name", Required: true, Says: governance.Say("namespaces-create-name")}},
					Answer: "protocol.Namespace",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: "/api/namespaces"},
				},
				{
					Name: "store",
					Does: governance.Say("namespaces-store"),
					Takes: []*protocol.Param{
						name,
						{Name: "kind", Required: true, Says: governance.Say("namespaces-store-kind"), OneOf: []string{
							string(storage.RecordSQLite), string(storage.RecordParquet), string(storage.RecordPostgres), string(storage.RecordAzureSQL), string(storage.RecordFirestore),
						}},
						{Name: "url", Says: governance.Say("namespaces-store-url")},
						{Name: "project", Says: governance.Say("namespaces-store-project")},
					},
					Answer: "protocol.NamespaceActedOn",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: "/api/namespaces/{name}/store"},
				},
				{
					Name:   "disable",
					Does:   governance.Say("namespaces-disable"),
					Takes:  []*protocol.Param{name},
					Answer: "protocol.NamespaceActedOn",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: "/api/namespaces/{name}/disable"},
				},
				{
					Name:   "enable",
					Does:   governance.Say("namespaces-enable"),
					Takes:  []*protocol.Param{name},
					Answer: "protocol.NamespaceActedOn",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: "/api/namespaces/{name}/enable"},
				},
				{
					Name:   "delete",
					Does:   governance.Say("namespaces-delete"),
					Takes:  []*protocol.Param{name},
					Answer: "protocol.NamespaceActedOn",
					Http:   &protocol.Endpoint{Method: http.MethodDelete, Path: "/api/namespaces/{name}"},
				},
				{
					Name:   "nuke",
					Does:   governance.Say("namespaces-nuke"),
					Answer: "protocol.NamespaceActedOn",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: "/api/namespaces/default/nuke"},
				},
			},
		},
		Answers: map[string]sigil.Answer{
			"list":   s.namespacesList,
			"create": s.namespacesCreate,
			"disable": func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
				return s.namespacesSwitch(ctx, sent["name"], false)
			},
			"enable": func(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
				return s.namespacesSwitch(ctx, sent["name"], true)
			},
			"store":  s.namespacesStore,
			"delete": s.namespacesDelete,
			"nuke":   s.namespacesNuke,
		},
	}
}

func (s *QNTXServer) namespacesList(ctx context.Context, _ sigil.Sent) (any, *protocol.Refusal) {
	namespaces, refusal := s.superNamespaces(ctx)
	if refusal != nil {
		return nil, refusal
	}
	found, err := namespaces.List()
	if err != nil {
		s.logger.Errorw("failed to list namespaces", "error", err)
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: errors.Wrap(err, "failed to list namespaces").Error()}
	}
	answer := &protocol.NamespacesList{Namespaces: make([]*protocol.Namespace, 0, len(found)), Count: uint32(len(found))}
	for _, ns := range found {
		answer.Namespaces = append(answer.Namespaces, namespaceMessage(ns))
	}
	return answer, nil
}

// namespaceMessage is a namespace as it is answered. One nobody wrote a
// 「[Opus 5.6] ns.toml for has no definition, and none is said; one whose ns.toml did not」
// 「[Opus 5.6] read says why.」
func namespaceMessage(ns storage.Namespace) *protocol.Namespace {
	answered := &protocol.Namespace{Name: ns.Name, Kinds: ns.Kinds}
	if ns.Unread != nil {
		answered.Unread = ns.Unread.Error()
	}
	if definition := ns.Definition; definition != nil {
		answered.Definition = &protocol.NamespaceDefinition{
			Owner:     definition.Owner,
			Enabled:   definition.Enabled,
			CreatedAt: definition.CreatedAt,
			Record:    &protocol.NamespaceRecord{Kind: string(definition.Record.Kind), Url: definition.Record.URL, Project: definition.Record.Project},
		}
	}
	return answered
}

func (s *QNTXServer) namespacesCreate(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	namespaces, refusal := s.superNamespaces(ctx)
	if refusal != nil {
		return nil, refusal
	}
	// Required, so refused before this is asked when it is not sent.
	name := sent["name"]

	// An identity owns a namespace, so a request nobody was admitted for has
	// nobody to own what it would create.
	asked := askedBy(ctx)
	if asked == "" {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("this-request-carries-no-identity-so-there")}
	}

	// Who asked is the owner. It does not come from the request, because a
	// request naming its own owner names somebody else's.
	// "what I want is for a Namespace to begin life dbless and enable either
	// SQLite or parquet or Supabase later on"
	definition := storage.NamespaceDefinition{
		Owner:     asked,
		Enabled:   true,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		Record:    storage.NamespaceRecord{Kind: storage.RecordNone},
	}
	if err := namespaces.Create(name, definition); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "name", Says: err.Error()}
	}

	s.logger.Infow("namespace created", "namespace", name, "by", definition.Owner)
	return namespaceMessage(storage.Namespace{Name: name, Definition: &definition, Kinds: []string{}}), nil
}

// namespacesSwitch puts one in or out of service. The store refuses system and
// default, because a disabled system is a node that cannot read who anybody is.
//
// The door held from before the switch would keep serving what was just
// switched off. Dropped either way: re-enabling reopens it on the next call.
func (s *QNTXServer) namespacesSwitch(ctx context.Context, name string, enabled bool) (any, *protocol.Refusal) {
	if refusal := s.notStandingIn(ctx, name); refusal != nil {
		return nil, refusal
	}
	return s.actOn(ctx, name, func(namespaces storage.Namespaces) error {
		return namespaces.SetEnabled(name, enabled)
	}, "namespace switched", "enabled", enabled)
}

// namespacesStore gives a namespace its storage, once, from none. A postgres
// record names its connection string by reference: the string carries the
// password, and ns.toml is read by whoever reads the location.
//
// A door held from before had no storage to open. Dropped, so the next call
// opens the namespace on what it was just given.
func (s *QNTXServer) namespacesStore(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	// Required, so refused before this is asked when they are not sent.
	name := sent["name"]
	kind := storage.RecordKind(sent["kind"])
	url, named := sent["url"]
	if named && kind != storage.RecordPostgres && kind != storage.RecordAzureSQL {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "url", Says: governance.Say("only-a-record-elsewhere-names-a-url", "kind", string(kind))}
	}
	project, named := sent["project"]
	if named && kind != storage.RecordFirestore {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "project", Says: governance.Say("only-a-firestore-record-names-a-project", "kind", string(kind))}
	}

	given := storage.NamespaceRecord{Kind: kind}
	switch kind {
	case storage.RecordSQLite, storage.RecordParquet:
	case storage.RecordPostgres:
		if !strings.HasPrefix(url, secretref.SchemeSSM) && !strings.HasPrefix(url, secretref.SchemeEnv) {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "url",
				Says: governance.Say("a-postgres-record-names-its-connection-string", "scheme-ssm", secretref.SchemeSSM, "scheme-env", secretref.SchemeEnv)}
		}
		if err := secretref.Validate(url); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "url", Says: err.Error()}
		}
		given.URL = url
	case storage.RecordAzureSQL:
		if _, _, err := storage.AzureSQLAt(url); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "url", Says: governance.Say("an-azure-sql-record-names-its-database")}
		}
		given.URL = url
	case storage.RecordFirestore:
		if project == "" {
			return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "project", Says: governance.Say("a-firestore-record-names-its-project")}
		}
		given.Project = project
	case storage.RecordNone:
		// OneOf refuses it before this is asked: a namespace begins with none,
		// and giving it none gives it nothing.
		return nil, &protocol.Refusal{Why: sigil.NotOneOf, Param: "kind", Says: governance.Say("a-namespace-begins-with-none-giving-it")}
	}

	return s.actOn(ctx, name, func(namespaces storage.Namespaces) error {
		return namespaces.SetRecord(name, given)
	}, "namespace given storage", "kind", string(kind))
}

// actOn is what switching a namespace and giving it storage share: asked of a
// node that keeps namespaces, and the door held from before dropped once the
// store has done it.
func (s *QNTXServer) actOn(ctx context.Context, name string, act func(storage.Namespaces) error, did string, what string, was any) (any, *protocol.Refusal) {
	namespaces, refusal := s.superNamespaces(ctx)
	if refusal != nil {
		return nil, refusal
	}
	if err := act(namespaces); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "name", Says: err.Error()}
	}
	s.held.Forget(name)
	s.logger.Infow(did, "namespace", name, what, was, "by", askedBy(ctx))
	return &protocol.NamespaceActedOn{Name: name}, nil
}

// namespacesDelete ends one, draining what it held into default. The store
// refuses system, default, and a namespace still enabled.
func (s *QNTXServer) namespacesDelete(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	namespaces, refusal := s.superNamespaces(ctx)
	if refusal != nil {
		return nil, refusal
	}
	// Required, so refused before this is asked when it is not sent.
	name := sent["name"]
	if refusal := s.notStandingIn(ctx, name); refusal != nil {
		return nil, refusal
	}
	// "consider it additive when i say that i want the same to apply for namespace deletion as well"
	// "that you need to stand in system for it and you also need to be root for it"
	admitted, gated := auth.AdmissionFrom(ctx)
	if !gated || !admitted.MayEndNamespaces() {
		return nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: governance.Say("ending-a-namespace-is-roots")}
	}
	standing, stands := s.namespaceOf(admitted)
	if !stands {
		return nil, &protocol.Refusal{Why: sigil.NotAllowed,
			Says: governance.Say("ending-a-namespace-is-reached-from-and", "namespace-system", auth.NamespaceSystem)}
	}
	if standing != auth.NamespaceSystem {
		return nil, &protocol.Refusal{Why: sigil.NotAllowed,
			Says: governance.Say("ending-a-namespace-is-reached-from-and-2", "namespace-system", auth.NamespaceSystem, "standing", standing)}
	}

	// The door closes first. Its last flush writes what is still buffered, so
	// the drain below carries those rows too rather than leaving a tick to
	// write them into a prefix that is no longer there.
	s.held.Forget(name)
	if err := namespaces.Delete(name); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "name", Says: err.Error()}
	}
	// "thats an issue, fix now"
	if err := s.held.Ended(name); err != nil {
		s.logger.Errorw("namespace ended, and its landing file was not removed", "namespace", name, "error", err)
		return nil, &protocol.Refusal{Why: sigil.Failed,
			Says: errors.Wrapf(err, "namespace %s ended, and its landing file was not removed", name).Error()}
	}
	s.logger.Infow("namespace deleted", "namespace", name, "by", askedBy(ctx))
	return &protocol.NamespaceActedOn{Name: name}, nil
}

// namespacesNuke empties default without ending it. Everything a delete drains
// lands in default, so it is the one namespace that would otherwise only grow,
// and emptying it is the one place data leaves.
//
// You stand in the node to empty the project, never in the thing you are
// emptying: refused standing anywhere but system. The open door is dropped so
// the next caller opens default and finds it empty.
func (s *QNTXServer) namespacesNuke(ctx context.Context, _ sigil.Sent) (any, *protocol.Refusal) {
	namespaces, refusal := s.superNamespaces(ctx)
	if refusal != nil {
		return nil, refusal
	}
	admitted, gated := auth.AdmissionFrom(ctx)
	if standing, stands := s.namespaceOf(admitted); !gated || !stands || standing != auth.NamespaceSystem {
		return nil, &protocol.Refusal{Why: sigil.NotAllowed,
			Says: governance.Say("nuking-is-reached-from", "namespace-default", auth.NamespaceDefault(), "namespace-system", auth.NamespaceSystem)}
	}
	if err := namespaces.Nuke(); err != nil {
		s.logger.Errorw("default was not nuked", "error", err)
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	// The open door holds a store whose files are gone. The next caller opens
	// default again and finds it empty, which is what it now is.
	s.held.Forget(auth.NamespaceDefault())
	s.logger.Infow("default nuked", "by", askedBy(ctx))
	return &protocol.NamespaceActedOn{Name: auth.NamespaceDefault()}, nil
}

// notStandingIn refuses switching off or ending the namespace the caller
// stands in. The UI says so by refusing the right-click; this is what makes it
// true for a caller that never opened the UI.
func (s *QNTXServer) notStandingIn(ctx context.Context, name string) *protocol.Refusal {
	admitted, gated := auth.AdmissionFrom(ctx)
	if !gated {
		return nil
	}
	if standing, stands := s.namespaceOf(admitted); stands && slug.Of(standing) == slug.Of(name) {
		return &protocol.Refusal{Why: sigil.NotAllowed, Param: "name",
			Says: governance.Say("you-are-standing-in-step-somewhere-else", "standing", standing)}
	}
	return nil
}

// superNamespaces answers both questions a namespace sigil has: does this
// backend keep namespaces at all, and was this call asked through a gate.
func (s *QNTXServer) superNamespaces(ctx context.Context) (storage.Namespaces, *protocol.Refusal) {
	known := s.held.Known()
	if known == nil {
		// Which store is running is the whole of the answer: nothing the caller
		// can send makes this work. See ADR-026 — the reference stays in the
		// source, where somebody can go and read it.
		said := governance.Say("namespaces-exist-only-on-the-parquet-backend")
		if s.store != "" {
			said = governance.Say("namespaces-exist-only-on-the-parquet-backend-2", "store", s.store)
		}
		return nil, &protocol.Refusal{Why: sigil.NotFound, Says: said}
	}

	// Which levels reach this is server/reach's. No caller means the sigil was
	// asked outside the gate, which is a wiring mistake rather than a refusal.
	if _, ok := auth.AdmissionFrom(ctx); !ok {
		return nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: governance.Say("refused")}
	}
	return known, nil
}

// askedBy is the identity a call was admitted as, or empty when it was asked
// outside the gate.
func askedBy(ctx context.Context) string {
	if admitted, ok := auth.AdmissionFrom(ctx); ok {
		return admitted.Identity
	}
	return ""
}
