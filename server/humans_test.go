package server

import (
	"context"
	"slices"
	"strings"
	"sync"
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
		// 「[Fable 5.2] A space of any kind in an id: a look keeps its ids with a space between.」
		{"platform": "linkedin", "found": "2-fir\u00a0st==\tJordan Ellis\tDec 10\thello\n"},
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

// 「[Fable 5.2] The store finds a subject whatever its case (migration 050), and LinkedIn's id」
// 「[Fable 5.2] of a conversation is base64: two that differ in case alone are two conversations,」
// 「[Fable 5.2] of two humans.」
func TestConversationsThatDifferInCaseAloneAreTwo(t *testing.T) {
	s := rootKnowingServer(t)
	ctx := aPersonAsking()

	answer, refusal := s.humansLooked(ctx, sigil.Sent{"platform": "linkedin",
		"found": "2-AbCd==\tJordan Ellis\tDec 10\tJordan: hello\n2-aBcD==\tRiley Okafor\t10:42\tRiley: the deck\n"})
	require.Nil(t, refusal, refusal.GetSays())
	unread := lookedAt(t, answer, "linkedin").GetUnread()
	require.Len(t, unread, 2)
	jordan, riley := unread[0], unread[1]
	assert.Equal(t, "Jordan Ellis", jordan.GetName())
	assert.Equal(t, "Jordan: hello", jordan.GetLast())
	assert.Equal(t, "Riley Okafor", riley.GetName(), "a conversation was answered with another's line")
	assert.Equal(t, "Riley: the deck", riley.GetLast())
	assert.NotEqual(t, jordan.GetHuman(), riley.GetHuman(), "two conversations that differ in case are one human's")

	// 「[Fable 5.2] The next look meets a third, and knows the first.」
	answer, refusal = s.humansLooked(ctx, sigil.Sent{"platform": "linkedin",
		"found": "2-ABCD==\tSam Whitlock\t09:15\tSam: hi\n2-AbCd==\tJordan Ellis\tDec 11\tJordan: again\n"})
	require.Nil(t, refusal, refusal.GetSays())
	unread = lookedAt(t, answer, "linkedin").GetUnread()
	require.Len(t, unread, 2)
	assert.Equal(t, "Sam Whitlock", unread[0].GetName())
	assert.NotContains(t, []string{jordan.GetHuman(), riley.GetHuman()}, unread[0].GetHuman(), "a new conversation was given a human of another")
	assert.Equal(t, jordan.GetHuman(), unread[1].GetHuman())
	assert.Equal(t, "Jordan: again", unread[1].GetLast())
	assert.Len(t, humansHeld(t, s, ctx, predicateHuman), 3)
}

// 「[Fable 5.2] Two looks at once that meet a conversation for the first time make one human of it.」
func TestLooksAtOnceMakeOneHumanOfAConversation(t *testing.T) {
	s := rootKnowingServer(t)
	ctx := aPersonAsking()

	var looks sync.WaitGroup
	refused := make([]*protocol.Refusal, 8)
	for i := range refused {
		looks.Add(1)
		go func() {
			defer looks.Done()
			_, refused[i] = s.humansLooked(ctx, sigil.Sent{"platform": "linkedin", "found": "2-first==\tJordan Ellis\tDec 10\thello\n"})
		}()
	}
	looks.Wait()
	for _, refusal := range refused {
		require.Nil(t, refusal, refusal.GetSays())
	}
	assert.Len(t, humansHeld(t, s, ctx, predicateHuman), 1, "a conversation met by looks at once is of more than one human")
}

// "also everyone the export names"
//
// 「[Opus 5.5] A human a source names is made once, and known by their address after.」
func TestAHumanASourceNamesIsMadeOnceAndKnownByTheirAddress(t *testing.T) {
	s := rootKnowingServer(t)
	ctx := aPersonAsking()
	address := "https://www.linkedin.com/in/jordan-ellis-000"

	answer, refusal := s.humansMet(ctx, sigil.Sent{"platform": "linkedin", "name": "Jordan Ellis", "address": address})
	require.Nil(t, refusal, refusal.GetSays())
	first := answer.(*protocol.HumanMet)
	assert.True(t, first.GetMade(), "a human nobody knew is made")
	assert.True(t, strings.HasPrefix(first.GetHuman(), "HU-"), "a human is known by an HU id: %s", first.GetHuman())

	answer, refusal = s.humansMet(ctx, sigil.Sent{"platform": "linkedin", "name": "J. Ellis", "address": address})
	require.Nil(t, refusal, refusal.GetSays())
	again := answer.(*protocol.HumanMet)
	assert.False(t, again.GetMade(), "a human known by their address is made a second time")
	assert.Equal(t, first.GetHuman(), again.GetHuman())

	assert.Len(t, humansHeld(t, s, ctx, predicateHuman), 1, "one person met twice is two humans")
	assert.Len(t, humansHeld(t, s, ctx, "linkedin:address"), 1, "an address known is kept a second time")
}

// "the people a live look meets"
//
// 「[Opus 5.5] A conversation a look met is the same human when the export names it, and the」
// 「[Opus 5.5] address the export sends is kept as theirs.」
func TestTheHumanALookMetIsTheOneTheExportNamesByTheConversation(t *testing.T) {
	s := rootKnowingServer(t)
	ctx := aPersonAsking()

	answer, refusal := s.humansLooked(ctx, sigil.Sent{"platform": "linkedin", "found": "2-first==\tJordan Ellis\tDec 10\tJordan: are you there tomorrow?\n"})
	require.Nil(t, refusal, refusal.GetSays())
	looked := lookedAt(t, answer, "linkedin").GetUnread()[0].GetHuman()

	address := "https://www.linkedin.com/in/jordan-ellis-000"
	answer, refusal = s.humansMet(ctx, sigil.Sent{"platform": "linkedin", "name": "Jordan Ellis", "conversation": "2-first==", "address": address})
	require.Nil(t, refusal, refusal.GetSays())
	met := answer.(*protocol.HumanMet)
	assert.False(t, met.GetMade())
	assert.Equal(t, looked, met.GetHuman())

	answer, refusal = s.humansMet(ctx, sigil.Sent{"platform": "linkedin", "name": "Jordan Ellis", "address": address})
	require.Nil(t, refusal, refusal.GetSays())
	assert.Equal(t, looked, answer.(*protocol.HumanMet).GetHuman(), "the address the export sent is not kept as theirs")
	assert.Len(t, humansHeld(t, s, ctx, predicateHuman), 1)
}

// 「[Opus 5.5] A meeting that is not one makes no human, and who is not admitted meets nobody.」
func TestAMeetingThatIsNotOneMakesNoHuman(t *testing.T) {
	s := rootKnowingServer(t)
	ctx := aPersonAsking()

	for _, sent := range []sigil.Sent{
		{"platform": "LinkedIn", "name": "Jordan Ellis"},
		{"platform": "linkedin", "name": " "},
		{"platform": "linkedin", "name": "Jordan Ellis", "address": "https://www.linkedin.com/in/jordan ellis"},
		{"platform": "linkedin", "name": "Jordan Ellis", "conversation": "2-fi\trst=="},
	} {
		_, refusal := s.humansMet(ctx, sent)
		require.NotNil(t, refusal, "%v is met", sent)
		assert.Equal(t, sigil.Invalid, refusal.GetWhy())
	}
	assert.Empty(t, humansHeld(t, s, ctx, predicateHuman))

	_, refusal := s.humansMet(context.Background(), sigil.Sent{"platform": "linkedin", "name": "Jordan Ellis"})
	require.NotNil(t, refusal, "who is not admitted met a human")
}
