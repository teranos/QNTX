package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
)

// 「[Fable 5.2] aPersonAsking is a person asking by the key of their machine.」
func aPersonAsking() context.Context {
	person := auth.Admitted(auth.LevelRoot)
	person.Identity = "did:key:z6Mkperson"
	return auth.WithAdmission(context.Background(), person)
}

func humansHeld(t *testing.T, s *QNTXServer, ctx context.Context, predicate string) []*types.As {
	t.Helper()
	_, _, store, refusal := s.humansAsking(ctx)
	require.Nil(t, refusal, refusal.GetSays())
	read, err := store.GetAttestations(everyTime(ats.AttestationFilter{Predicates: []string{predicate}}))
	require.NoError(t, err)
	// 「[Fable 5.2] The store of a test matches a predicate by what it holds within it」
	// 「[Fable 5.2] (internal/testing), and the node's by the whole of it: human is within」
	// 「[Fable 5.2] humans:looked.」
	var held []*types.As
	for _, as := range read {
		if slices.Contains(as.Predicates, predicate) {
			held = append(held, as)
		}
	}
	return held
}

func lookedAt(t *testing.T, answer any, platform string) *protocol.HumansLooked {
	t.Helper()
	for _, one := range answer.(*protocol.HumansUnread).GetLooked() {
		if one.GetPlatform() == platform {
			return one
		}
	}
	require.Fail(t, "no look at "+platform+" is answered")
	return nil
}

// "unread messages from my network."
//
// "and not every Human is a User"
func TestALookSaysWhoWroteAndIsUnread(t *testing.T) {
	s := rootKnowingServer(t)
	ctx := aPersonAsking()

	answer, refusal := s.humansUnread(ctx, sigil.Sent{})
	require.Nil(t, refusal, refusal.GetSays())
	assert.Empty(t, answer.(*protocol.HumansUnread).GetLooked(), "no look was told of, and something is answered")

	answer, refusal = s.humansLooked(ctx, sigil.Sent{"platform": "linkedin",
		"found": "2-first==\tJordan Ellis\tDec 10\tJordan: are you there tomorrow?\n2-second==\tRiley Okafor\t10:42\tRiley: sent you the deck\n"})
	require.Nil(t, refusal, refusal.GetSays())
	first := lookedAt(t, answer, "linkedin")
	require.Len(t, first.GetUnread(), 2)
	jordan, riley := first.GetUnread()[0], first.GetUnread()[1]
	assert.Equal(t, "Jordan Ellis", jordan.GetName())
	assert.Equal(t, "2-first==", jordan.GetConversation())
	assert.Equal(t, "Dec 10", jordan.GetWhen())
	assert.Equal(t, "Jordan: are you there tomorrow?", jordan.GetLast())
	assert.True(t, strings.HasPrefix(jordan.GetHuman(), "HU-"), "a human is named as a User is, under its own prefix: %s", jordan.GetHuman())
	assert.NotEqual(t, jordan.GetHuman(), riley.GetHuman(), "two who wrote are one human")

	humans := humansHeld(t, s, ctx, predicateHuman)
	require.Len(t, humans, 2, "a human is one line")
	for _, as := range humans {
		assert.Equal(t, []string{"did:key:z6Mkperson"}, as.Contexts, "a human is known by who asks")
		assert.Equal(t, []string{"did:key:z6Mkperson"}, as.Actors)
	}

	// 「[Fable 5.2] The next look knows a conversation's human, and makes one for the new.」
	answer, refusal = s.humansLooked(ctx, sigil.Sent{"platform": "linkedin",
		"found": "2-first==\tJordan Ellis\tDec 11\tJordan: never mind\n2-third==\tSam Whitlock\t09:15\tSam: hello\n"})
	require.Nil(t, refusal, refusal.GetSays())
	second := lookedAt(t, answer, "linkedin")
	require.Len(t, second.GetUnread(), 2, "what the look did not name is unread no more")
	assert.Equal(t, jordan.GetHuman(), second.GetUnread()[0].GetHuman(), "the same conversation is another human at the next look")
	assert.Equal(t, "Jordan: never mind", second.GetUnread()[0].GetLast())
	assert.Equal(t, "Sam Whitlock", second.GetUnread()[1].GetName())
	assert.Len(t, humansHeld(t, s, ctx, predicateHuman), 3, "a human known was made again")

	// 「[Fable 5.2] What is asked is what the last look said.」
	answer, refusal = s.humansUnread(ctx, sigil.Sent{})
	require.Nil(t, refusal, refusal.GetSays())
	assert.Len(t, lookedAt(t, answer, "linkedin").GetUnread(), 2)

	// 「[Fable 5.2] A look that found none is a look.」
	answer, refusal = s.humansLooked(ctx, sigil.Sent{"platform": "linkedin", "found": ""})
	require.Nil(t, refusal, refusal.GetSays())
	assert.Empty(t, lookedAt(t, answer, "linkedin").GetUnread())
	assert.Len(t, humansHeld(t, s, ctx, predicateHumansLooked), 3)
	assert.Len(t, humansHeld(t, s, ctx, predicateHuman), 3, "nobody is forgotten when nothing is unread")
}

// "its also about the other platforms i was keeping track of"
func TestEachPlatformHasItsOwnLastLook(t *testing.T) {
	s := rootKnowingServer(t)
	ctx := aPersonAsking()

	_, refusal := s.humansLooked(ctx, sigil.Sent{"platform": "linkedin", "found": "2-first==\tJordan Ellis\tDec 10\thello\n"})
	require.Nil(t, refusal, refusal.GetSays())
	answer, refusal := s.humansLooked(ctx, sigil.Sent{"platform": "telegram", "found": ""})
	require.Nil(t, refusal, refusal.GetSays())

	require.Len(t, answer.(*protocol.HumansUnread).GetLooked(), 2)
	assert.Len(t, lookedAt(t, answer, "linkedin").GetUnread(), 1, "a look at one platform spoke for another")
	assert.Empty(t, lookedAt(t, answer, "telegram").GetUnread())
}

func TestALookThatIsNotOneWritesNothing(t *testing.T) {
	s := rootKnowingServer(t)
	ctx := aPersonAsking()

	for _, sent := range []sigil.Sent{
		{"platform": "LinkedIn", "found": ""},
		{"platform": "", "found": ""},
		{"platform": "linkedin", "found": "2-first==\tJordan Ellis\tDec 10\n"},
		{"platform": "linkedin", "found": "\tJordan Ellis\tDec 10\thello\n"},
		{"platform": "linkedin", "found": "2-first==\t\tDec 10\thello\n"},
		{"platform": "linkedin", "found": "2-first==\tJordan Ellis\tDec 10\thello\n2-first==\tJordan Ellis\tDec 10\thello\n"},
	} {
		_, refusal := s.humansLooked(ctx, sent)
		require.NotNil(t, refusal, "%v was taken as a look", sent)
		assert.Equal(t, sigil.Invalid, refusal.GetWhy(), refusal.GetSays())
	}
	assert.Empty(t, humansHeld(t, s, ctx, predicateHuman))
	assert.Empty(t, humansHeld(t, s, ctx, predicateHumansLooked))
}

func TestWhoIsNotAdmittedKnowsNoHumans(t *testing.T) {
	s := rootKnowingServer(t)
	_, refusal := s.humansUnread(context.Background(), sigil.Sent{})
	require.NotNil(t, refusal)
	assert.Equal(t, sigil.Failed, refusal.GetWhy())
}
