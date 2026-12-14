package server

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/identity"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

// "i want to kind of like, have QNTX be my contact manager as well in a sense"
//
// "I think a Human is a User but not every User is a Human"
// "and not every Human is a User"
// "so the Human abstraction does in fact need to live in QNTX, and so does the AI Agent"
//
// "in truth its not really about linkedIn right,"
// "its also about the other platforms i was keeping track of"
//
// 「[Fable 5.2] A human is known where the person asking stands, under the name a platform」
// 「[Fable 5.2] showed: as <human> is human of <who asks>. A conversation on a platform is」
// 「[Fable 5.2] theirs: as <platform>:conversation:<id> is <platform>:conversation of」
// 「[Fable 5.2] <human>. Nothing here makes a human a User.」
//
// "unread messages from my network."
//
// "and live data that could be responded to faster and maintain that kind of
// 「[Fable 5.2] live data corrections to differing information."」
//
// 「[Fable 5.2] A look at a platform says, whole, what it found unread: as <platform> is」
// 「[Fable 5.2] humans:looked of <who asks>, and for each conversation as」
// 「[Fable 5.2] <platform>:conversation:<id> is <platform>:unread of <human>, as raven's」
// 「[Fable 5.2] telegram:received and inbox's mail:received are a platform's own. What the」
// 「[Fable 5.2] last look did not name is unread no more.」

const (
	humansPath = "/api/humans"
	// 「[Fable 5.2] as <human> is human of <who asks>, with the name a platform showed.」
	predicateHuman = "human"
	// 「[Fable 5.2] as <platform> is humans:looked of <who asks>, with what it found unread.」
	predicateHumansLooked = "humans:looked"
	// 「[Fable 5.2] What the node writes as itself is by this source, as its other lines are.」
	humansSource = "qntx"
)

func (s *QNTXServer) humansSignum() sigil.Signum {
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "humans",
			Description: "The humans the person asking knows: who wrote to them on a platform and is unread.",
			Tags:        []string{"humans", "contacts", "messages"},
			Oasf:        []string{"business_professional/sales/crm_management"},
			Sigils: []*protocol.Sigil{
				{
					Name:   "unread",
					Does:   "Who wrote the person asking and is unread, by the last look at each platform: the human, the conversation, when, and the last line said.",
					Answer: "protocol.HumansUnread",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: humansPath + "/unread"},
				},
				{
					Name: "looked",
					Does: "Says what a look at a platform found unread, whole: each conversation lands on the human who wrote, one known by the conversation or made under the name shown. What the look does not name is unread no more.",
					Takes: []*protocol.Param{
						{Name: "platform", Required: true, Says: "The platform looked at, in lowercase letters: linkedin."},
						{Name: "found", Says: "What the look found unread, a line a conversation: the platform's id of it, who wrote, when, and the last line said, a tab between the four. Empty is a look that found none."},
					},
					Answer: "protocol.HumansUnread",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: humansPath + "/looked"},
				},
				{
					Name: "met",
					Does: "The human a source names: one the node knows by the address or the conversation sent, or one made now under the name sent. The address and the conversation are kept as theirs.",
					Takes: []*protocol.Param{
						{Name: "platform", Required: true, Says: "Where the source knows them, in lowercase letters: linkedin."},
						{Name: "name", Required: true, Says: "Their name, as the source shows it."},
						{Name: "address", Says: "Where the platform reaches them: a LinkedIn profile URL."},
						{Name: "conversation", Says: "A conversation of theirs, by the platform's own id."},
					},
					Answer: "protocol.HumanMet",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: humansPath + "/met"},
				},
			},
		},
		Answers: map[string]sigil.Answer{
			"unread": s.humansUnread,
			"looked": s.humansLooked,
			"met":    s.humansMet,
		},
	}
}

// 「[Fable 5.2] humansAsking is who asks: who a human is of, who writes, and the store of」
// 「[Opus 5.5] where they stand.」
func (s *QNTXServer) humansAsking(ctx context.Context) (of, by string, store ats.AttestationStore, refusal *protocol.Refusal) {
	admitted, gated := auth.AdmissionFrom(ctx)
	if !gated {
		return "", "", nil, &protocol.Refusal{Why: sigil.Failed, Says: "this sigil was asked without a gate"}
	}
	u, err := s.universeFor(admitted, gated)
	if err != nil {
		return "", "", nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: err.Error()}
	}
	// 「[Fable 5.2] A person holds several routes (ADR-031): the User is who, and the route」
	// 「[Fable 5.2] only where the node keeps no Users.」
	of = admitted.UserID
	if of == "" {
		of = admitted.Identity
	}
	if of == "" {
		return "", "", nil, &protocol.Refusal{Why: sigil.NotAllowed, Says: "the node does not say who asks, and a human is known by somebody"}
	}
	by = admitted.ActsAs()
	if by == "" {
		by = admitted.Identity
	}
	if by == "" {
		by = of
	}
	return of, by, u.Store(), nil
}

// 「[Fable 5.2] aPlatform is a platform's name: lowercase letters, as a predicate starts.」
func aPlatform(name string) bool {
	if name == "" || len(name) > 32 {
		return false
	}
	for _, c := range name {
		if c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

// 「[Fable 5.2] foundUnread is one conversation a look found unread.」
type foundUnread struct {
	conversation, who, when, last string
}

// 「[Fable 5.2] foundOf reads what a look found: a line a conversation, a tab between its」
// 「[Fable 5.2] id, who wrote, when, and the last line said.」
func foundOf(found string) ([]foundUnread, error) {
	var all []foundUnread
	named := map[string]bool{}
	for at, line := range strings.Split(found, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) != 4 {
			return nil, errors.Newf("line %d of found holds %d parts with a tab between, and a conversation is four: its id, who wrote, when, and the last line said", at+1, len(parts))
		}
		one := foundUnread{strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), strings.TrimSpace(parts[2]), strings.TrimSpace(parts[3])}
		switch {
		case one.conversation == "" || strings.ContainsFunc(one.conversation, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }):
			return nil, errors.Newf("line %d of found names no conversation: %s", at+1, strconv.Quote(parts[0]))
		case one.who == "":
			return nil, errors.Newf("line %d of found says nobody wrote in %s", at+1, one.conversation)
		case named[one.conversation]:
			return nil, errors.Newf("line %d of found names %s a second time", at+1, one.conversation)
		}
		named[one.conversation] = true
		all = append(all, one)
	}
	return all, nil
}

// 「[Fable 5.2] everyTime is a filter's time range that names no side.」
func everyTime(f ats.AttestationFilter) ats.AttestationFilter {
	f.TimeStart, f.TimeEnd, f.Limit = types.Unbounded(), types.Unbounded(), ats.EveryRow
	return f
}

// 「[Fable 5.2] ofSubject is the lines of exactly this subject. The store finds a subject」
// 「[Fable 5.2] whatever its case (migration 050), and a platform's id of a conversation is of one」
// 「[Fable 5.2] case: LinkedIn's is base64.」
func ofSubject(lines []*types.As, subject string) []*types.As {
	var exact []*types.As
	for _, as := range lines {
		if slices.Contains(as.Subjects, subject) {
			exact = append(exact, as)
		}
	}
	return exact
}

func latestOf(lines []*types.As) *types.As {
	if len(lines) == 0 {
		return nil
	}
	return slices.MaxFunc(lines, func(a, b *types.As) int { return a.Timestamp.Compare(b.Timestamp) })
}

func humanSaid(as *types.As, key string) string {
	if said, ok := as.Attributes[key].(string); ok {
		return said
	}
	return ""
}

// 「[Fable 5.2] humansWrite writes one line where the person asking stands, by them.」
func humansWrite(store ats.AttestationStore, by string, at time.Time, subject, predicate, of string, attributes map[string]any) (*types.As, error) {
	id, err := identity.GenerateASUID("AS", subject, predicate, of)
	if err != nil {
		return nil, errors.Wrapf(err, "no id was made for as %s is %s of %s", subject, predicate, of)
	}
	as := &types.As{
		ID: id, Subjects: []string{subject}, Predicates: []string{predicate}, Contexts: []string{of},
		Actors: []string{by}, Timestamp: at, Source: humansSource, Attributes: attributes, CreatedAt: at,
	}
	if err := store.CreateAttestation(as); err != nil {
		return nil, errors.Wrapf(err, "as %s is %s of %s was not written", subject, predicate, of)
	}
	return as, nil
}

// 「[Fable 5.2] humanOfConversation is the human a conversation is of, and "" when the node」
// 「[Fable 5.2] knows it of nobody yet.」
func humanOfConversation(store ats.AttestationStore, platform, conversation string) (string, error) {
	subject := platform + ":conversation:" + conversation
	held, err := store.GetAttestations(everyTime(ats.AttestationFilter{
		Subjects: []string{subject}, Predicates: []string{platform + ":conversation"}}))
	if err != nil {
		return "", errors.Wrapf(err, "whose %s conversation %s is did not read", platform, conversation)
	}
	if latest := latestOf(ofSubject(held, subject)); latest != nil && len(latest.Contexts) > 0 {
		return latest.Contexts[0], nil
	}
	return "", nil
}

// 「[Opus 5.5] humanOfAddress is the human a platform's address is of, as」
// 「[Opus 5.5] <platform>:address:<address> is <platform>:address of <human>, and "" when the」
// 「[Opus 5.5] node knows it of nobody yet.」
func humanOfAddress(store ats.AttestationStore, platform, address string) (string, error) {
	subject := platform + ":address:" + address
	held, err := store.GetAttestations(everyTime(ats.AttestationFilter{
		Subjects: []string{subject}, Predicates: []string{platform + ":address"}}))
	if err != nil {
		return "", errors.Wrapf(err, "whose %s address %s is did not read", platform, address)
	}
	if latest := latestOf(ofSubject(held, subject)); latest != nil && len(latest.Contexts) > 0 {
		return latest.Contexts[0], nil
	}
	return "", nil
}

// 「[Opus 5.5] aWord is one an address or a conversation can be: something, with no space or」
// 「[Opus 5.5] control in it.」
func aWord(said string) bool {
	return said != "" && !strings.ContainsFunc(said, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) })
}

// "Who should become a Human?"
// "the people a live look meets"
// "also everyone the export names"
//
// 「[Opus 5.5] humansMet answers the human a source names: known by the address, then by the」
// 「[Opus 5.5] conversation, else made now under the name. What was sent that the node did not」
// 「[Opus 5.5] know of them is kept as theirs.」
func (s *QNTXServer) humansMet(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	of, by, store, refusal := s.humansAsking(ctx)
	if refusal != nil {
		return nil, refusal
	}
	platform, name := strings.TrimSpace(sent["platform"]), strings.TrimSpace(sent["name"])
	address, conversation := strings.TrimSpace(sent["address"]), strings.TrimSpace(sent["conversation"])
	switch {
	case !aPlatform(platform):
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "platform", Says: strconv.Quote(sent["platform"]) + " is no platform: lowercase letters, as linkedin"}
	case name == "":
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "name", Says: "a human is met under a name"}
	case address != "" && !aWord(address):
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "address", Says: strconv.Quote(address) + " holds a space or a control"}
	case conversation != "" && !aWord(conversation):
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "conversation", Says: strconv.Quote(conversation) + " holds a space or a control"}
	}
	failed := func(err error) (any, *protocol.Refusal) {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}

	// 「[Opus 5.5] One human for one person: a look and a source meeting them at once make one.」
	s.humansLooking.Lock()
	defer s.humansLooking.Unlock()

	byAddress, byConversation := "", ""
	var err error
	if address != "" {
		if byAddress, err = humanOfAddress(store, platform, address); err != nil {
			return failed(err)
		}
	}
	if conversation != "" {
		if byConversation, err = humanOfConversation(store, platform, conversation); err != nil {
			return failed(err)
		}
	}
	human, made, now := byAddress, false, time.Now()
	if human == "" {
		human = byConversation
	}
	if human == "" {
		// "and not every Human is a User"
		if human, err = identity.GenerateHumanID(name); err != nil {
			return failed(errors.Wrapf(err, "no id was made for %s met on %s", name, platform))
		}
		if _, err := humansWrite(store, by, now, human, predicateHuman, of, map[string]any{"name": name, "platform": platform}); err != nil {
			return failed(err)
		}
		made = true
	}
	if address != "" && byAddress != human {
		if _, err := humansWrite(store, by, now, platform+":address:"+address, platform+":address", human, map[string]any{"name": name}); err != nil {
			return failed(err)
		}
	}
	if conversation != "" && byConversation != human {
		if _, err := humansWrite(store, by, now, platform+":conversation:"+conversation, platform+":conversation", human, map[string]any{"name": name}); err != nil {
			return failed(err)
		}
	}
	if made {
		s.logger.Infow("A human was met and made", "platform", platform, "human", human, "of", of, "by", by)
	}
	return &protocol.HumanMet{Human: human, Name: name, Made: made}, nil
}

// 「[Fable 5.2] humansLooked takes what a look found, and answers what is unread after it.」
func (s *QNTXServer) humansLooked(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	of, by, store, refusal := s.humansAsking(ctx)
	if refusal != nil {
		return nil, refusal
	}
	platform := strings.TrimSpace(sent["platform"])
	if !aPlatform(platform) {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "platform", Says: strconv.Quote(sent["platform"]) + " is no platform: lowercase letters, as linkedin"}
	}
	found, err := foundOf(sent["found"])
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "found", Says: err.Error()}
	}
	s.humansLooking.Lock()
	defer s.humansLooking.Unlock()
	now := time.Now()
	look, err := identity.GenerateASUID("AS", platform, predicateHumansLooked, of)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: errors.Wrapf(err, "no id was made for the look at %s", platform).Error()}
	}
	conversations := make([]string, 0, len(found))
	for _, one := range found {
		subject := platform + ":conversation:" + one.conversation
		human, err := humanOfConversation(store, platform, one.conversation)
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
		if human == "" {
			// "and not every Human is a User"
			if human, err = identity.GenerateHumanID(one.who); err != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: errors.Wrapf(err, "no id was made for the human who wrote in %s", one.conversation).Error()}
			}
			if _, err := humansWrite(store, by, now, human, predicateHuman, of, map[string]any{"name": one.who, "platform": platform}); err != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
			}
			if _, err := humansWrite(store, by, now, subject, platform+":conversation", human, map[string]any{"name": one.who}); err != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
			}
		}
		if _, err := humansWrite(store, by, now, subject, platform+":unread", human,
			map[string]any{"look": look, "who": one.who, "when": one.when, "last": one.last}); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
		conversations = append(conversations, one.conversation)
	}
	// 「[Fable 5.2] The look is written last and under the id its lines already name: a look」
	// 「[Fable 5.2] that did not get this far is no look, and the one before it stands.」
	looked := &types.As{
		ID: look, Subjects: []string{platform}, Predicates: []string{predicateHumansLooked}, Contexts: []string{of},
		Actors: []string{by}, Timestamp: now, Source: humansSource, CreatedAt: now,
		Attributes: map[string]any{"unread": strconv.Itoa(len(found)), "conversations": strings.Join(conversations, " ")},
	}
	if err := store.CreateAttestation(looked); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: errors.Wrapf(err, "the look at %s was not written", platform).Error()}
	}
	s.logger.Infow("A look at a platform said what it found unread", "platform", platform, "unread", len(found), "of", of, "by", by)
	return humansUnreadOf(store, of)
}

func (s *QNTXServer) humansUnread(ctx context.Context, _ sigil.Sent) (any, *protocol.Refusal) {
	of, _, store, refusal := s.humansAsking(ctx)
	if refusal != nil {
		return nil, refusal
	}
	return humansUnreadOf(store, of)
}

// 「[Fable 5.2] humansUnreadOf is what the last look at each platform found unread.」
func humansUnreadOf(store ats.AttestationStore, of string) (any, *protocol.Refusal) {
	looks, err := store.GetAttestations(everyTime(ats.AttestationFilter{Predicates: []string{predicateHumansLooked}, Contexts: []string{of}}))
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: errors.Wrapf(err, "the looks of %s did not read", of).Error()}
	}
	last := map[string]*types.As{}
	for _, look := range looks {
		if len(look.Subjects) == 0 {
			continue
		}
		platform := look.Subjects[0]
		if held, seen := last[platform]; !seen || look.Timestamp.After(held.Timestamp) {
			last[platform] = look
		}
	}
	answer := &protocol.HumansUnread{Looked: []*protocol.HumansLooked{}}
	for platform, look := range last {
		one := &protocol.HumansLooked{Platform: platform, At: look.Timestamp.UTC().Format(time.RFC3339), Unread: []*protocol.HumanWrote{}}
		// 「[Fable 5.2] A look keeps its conversations with a space between, and no id holds one.」
		for _, conversation := range strings.Split(humanSaid(look, "conversations"), " ") {
			if conversation == "" {
				continue
			}
			subject := platform + ":conversation:" + conversation
			lines, err := store.GetAttestations(everyTime(ats.AttestationFilter{
				Subjects: []string{subject}, Predicates: []string{platform + ":unread"}}))
			if err != nil {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: errors.Wrapf(err, "what the look at %s said of %s did not read", platform, conversation).Error()}
			}
			lines = ofSubject(lines, subject)
			at := slices.IndexFunc(lines, func(as *types.As) bool { return humanSaid(as, "look") == look.ID })
			if at < 0 || len(lines[at].Contexts) == 0 {
				return nil, &protocol.Refusal{Why: sigil.Failed, Says: "the look at " + platform + " names " + conversation + ", and no line of it says who wrote"}
			}
			one.Unread = append(one.Unread, &protocol.HumanWrote{
				Human: lines[at].Contexts[0], Name: humanSaid(lines[at], "who"), Conversation: conversation,
				When: humanSaid(lines[at], "when"), Last: humanSaid(lines[at], "last"),
			})
		}
		answer.Looked = append(answer.Looked, one)
	}
	slices.SortFunc(answer.Looked, func(a, b *protocol.HumansLooked) int { return strings.Compare(a.GetPlatform(), b.GetPlatform()) })
	return answer, nil
}
