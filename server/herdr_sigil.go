package server

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/identity"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/herdr"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] The node's HERDR line says the herdr-core version new sessions start in, as ROOT」
// 「[Opus 5.5] chose it; the newest line is the choice.」
const (
	herdrLineSubject   = "HERDR"
	herdrLinePredicate = "new sessions"
)

// "but make it so we can support multiple versions of it though and that we can roll back easily"
// "i need to not get locked out ever"
// "and for us the be able to chaneg the version while QNTX is still running"
func (s *QNTXServer) herdrSignum() sigil.Signum {
	at := "/api/herdr"
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "herdr",
			Description: "The herdr-core versions this build pins, and the one a new session starts in, chosen while the node runs. ROOT's.",
			Tags:        []string{"herdr", "herdr-core"},
			Sigils: []*protocol.Sigil{
				{
					Name:   "am",
					Does:   "Every herdr-core version this build pins, whether it is on the node, and the one new sessions start in.",
					Answer: "protocol.NodeHerdr",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: at},
				},
				{
					Name: "use",
					Does: "New sessions start in the version named, once its core serves; every session started before goes on where it is. Choosing the version before is the rollback.",
					Takes: []*protocol.Param{
						{Name: "version", Required: true, OneOf: herdrPinnedVersions(), Says: "A herdr-core version this build pins."},
					},
					Answer: "protocol.NodeHerdr",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: at + "/use"},
				},
			},
		},
		Answers: map[string]sigil.Answer{
			"am":  s.herdrAm,
			"use": s.herdrUse,
		},
	}
}

// 「[Opus 5.5] herdrPinnedVersions is every version this build pins, empty where the pins do not read」
// 「[Opus 5.5] (herdr am says why).」
func herdrPinnedVersions() []string {
	pins, err := herdr.Pins()
	if err != nil {
		return nil
	}
	versions := make([]string, 0, len(pins))
	for _, pin := range pins {
		versions = append(versions, pin.Version)
	}
	return versions
}

// 「[Opus 5.5] herdrHolding is what the node holds of herdr-core, or why it holds none.」
func (s *QNTXServer) herdrHolding() (*herdrHeld, string) {
	if s.herdrCore == nil {
		return nil, "this node holds no herdr-core: it runs no Node Agent"
	}
	_, arrived, err := s.herdrCore.Now()
	switch {
	case !arrived:
		return nil, "herdr-core is still being fetched"
	case err != nil:
		return nil, err.Error()
	case s.herdrCore.herdr == nil:
		return nil, "no herdr-core serves this node"
	}
	return s.herdrCore.herdr, ""
}

func (s *QNTXServer) herdrAm(_ context.Context, _ sigil.Sent) (any, *protocol.Refusal) {
	pins, err := herdr.Pins()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: errors.Wrap(err, "the herdr-cores this build pins did not read").Error()}
	}
	h, why := s.herdrHolding()
	am := &protocol.NodeHerdr{Why: why}
	for _, pin := range pins {
		version := &protocol.HerdrVersion{Version: pin.Version, Commit: pin.Commit, ByTheBuild: pin.NewSessions}
		if h != nil {
			if err := h.failed[pin.Version]; err != nil {
				version.Why = err.Error()
			} else {
				version.Fetched = true
			}
			version.Session = h.coreOf(pin.Version).Session
		}
		am.Versions = append(am.Versions, version)
	}
	if h != nil {
		am.NewSessions, am.Serves = h.chosenVersion(), h.serves
	}
	kept, err := s.herdrChosen()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	if kept.version != "" && kept.version == am.NewSessions {
		am.ChosenBy, am.At = kept.by, kept.at.UTC().Format(time.RFC3339)
	}
	return am, nil
}

func (s *QNTXServer) herdrUse(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	version := strings.TrimSpace(sent["version"])
	if version == "" {
		return nil, &protocol.Refusal{Why: sigil.Missing, Param: "version", Says: "new sessions start in the herdr-core version named, and none was"}
	}
	if pinned := herdrPinnedVersions(); !slices.Contains(pinned, version) {
		return nil, &protocol.Refusal{Why: sigil.NotOneOf, Param: "version", Says: version + " is not a herdr-core this build pins: " + strings.Join(pinned, ", ")}
	}
	h, why := s.herdrHolding()
	if h == nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: why}
	}
	by := "root"
	if admitted, ok := auth.AdmissionFrom(ctx); ok && admitted.Identity != "" {
		by = admitted.Identity
	}
	s.herdrChoosing.Lock()
	defer s.herdrChoosing.Unlock()
	// 「[Opus 5.5] A version whose core does not serve is refused, and new sessions stay where they」
	// 「[Opus 5.5] started.」
	if err := h.choose(ctx, version); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Param: "version", Says: errors.Wrapf(err, "new sessions still start in %s", h.chosenVersion()).Error()}
	}
	if refused := s.keepHerdrLine(by, version); refused != nil {
		return nil, refused
	}
	s.logger.Infow("new sessions start in this herdr-core", "version", version, "session", h.newSessions().Session, "by", by)
	return s.herdrAm(ctx, sent)
}

// 「[Opus 5.5] herdrKept is the newest HERDR line: the version, who chose it and when.」
type herdrKept struct {
	version, by string
	at          time.Time
}

// 「[Opus 5.5] herdrChosen is the version ROOT chose for new sessions, as the newest HERDR line」
// 「[Opus 5.5] keeps it; empty where ROOT chose none.」
func (s *QNTXServer) herdrChosen() (herdrKept, error) {
	reading, err := s.held.Read(auth.NamespaceSystem)
	if err != nil {
		return herdrKept{}, errors.Wrapf(err, "failed to read the node's %s lines", herdrLineSubject)
	}
	found, err := reading.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Subjects: []string{herdrLineSubject}, Limit: ats.EveryRow})
	if err != nil {
		return herdrKept{}, errors.Wrapf(err, "failed to read the node's %s lines", herdrLineSubject)
	}
	if len(found) == 0 {
		return herdrKept{}, nil
	}
	newest := slices.MaxFunc(found, func(a, b *types.As) int { return a.Timestamp.Compare(b.Timestamp) })
	version, _ := newest.Attributes["version"].(string)
	if version == "" {
		return herdrKept{}, errors.Newf("the node's %s line %s names no version", herdrLineSubject, newest.ID)
	}
	kept := herdrKept{version: version, at: newest.Timestamp}
	if len(newest.Actors) > 0 {
		kept.by = newest.Actors[0]
	}
	return kept, nil
}

// 「[Opus 5.5] keepHerdrLine writes the version new sessions start in as the node's newest HERDR line.」
func (s *QNTXServer) keepHerdrLine(by, version string) *protocol.Refusal {
	store, err := s.held.WriteWhatTheNodeKnowsOfItself()
	if err != nil {
		return &protocol.Refusal{Why: sigil.Failed, Says: errors.Wrapf(err, "no store to keep the node's %s line in", herdrLineSubject).Error()}
	}
	id, err := identity.GenerateASUIDWithRetry("AS", herdrLineSubject, herdrLinePredicate, auth.NamespaceSystem, store.AttestationExists)
	if err != nil {
		return &protocol.Refusal{Why: sigil.Failed, Says: errors.Wrapf(err, "failed to name the node's %s line", herdrLineSubject).Error()}
	}
	now := time.Now()
	if err := store.CreateAttestation(&types.As{
		ID: id, Subjects: []string{herdrLineSubject}, Predicates: []string{herdrLinePredicate}, Contexts: []string{auth.NamespaceSystem},
		Actors: []string{by}, Timestamp: now, CreatedAt: now, Source: "herdr", Attributes: map[string]any{"version": version},
	}); err != nil {
		return &protocol.Refusal{Why: sigil.Failed, Says: errors.Wrapf(err, "the node's %s line %s was not kept", herdrLineSubject, id).Error()}
	}
	return nil
}
