package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// 「[Opus 5.6] postbox is a mail transport that keeps what it is handed, and refuses while refuses says so.」
type postbox struct {
	mails   []services.OutgoingMail
	refuses error
}

func (p *postbox) Send(_ context.Context, m services.OutgoingMail) (string, error) {
	if p.refuses != nil {
		return "", p.refuses
	}
	p.mails = append(p.mails, m)
	return "a-message", nil
}

func (p *postbox) subjects() []string {
	said := []string{}
	for _, m := range p.mails {
		said = append(said, m.To+": "+m.Subject)
	}
	return said
}

// 「[Opus 5.6] mailingAboutLogins is a node holding garden and orchard, whose gardener and ROOT have an address.」
func mailingAboutLogins(t *testing.T) (*QNTXServer, *postbox, gardens) {
	t.Helper()
	s, _, in := runningNamespaceAgents(t)
	_, db := createTestStore(t)
	users, _, err := auth.OpenUserTable(db, nil)
	require.NoError(t, err)
	require.NoError(t, users.Put(auth.User{ID: "USroot", Level: auth.LevelRoot, EmailAddresses: []string{"ada@example.com"}}))
	require.NoError(t, users.Put(auth.User{ID: "USgardener", DisplayName: "Tim", Level: auth.LevelUser, EmailAddresses: []string{"tim@example.com"},
		Accounts: []auth.UserAccount{{CanonicalID: gardener}}}))
	s.authHandler, err = auth.New(nil, "localhost", nil, 8770, 8820, 24, zap.NewNop().Sugar(),
		func(next http.HandlerFunc) http.HandlerFunc { return next },
		in.tokens, users, false, []string{"https://example.org/root"}, nil)
	require.NoError(t, err)
	box := &postbox{}
	mail := services.NewMailServer("token", zap.NewNop().Sugar())
	mail.Wire(services.MailWiring{From: services.MailFrom("Garden <spike@example.com>"), Transport: services.Having[services.MailTransport](box),
		Recipients: services.Having[services.MailRecipients](s.mailRecipient), Records: s.mailRecords, Actor: services.MailActor("did:key:z6Mkgardennode")})
	s.nodeMailer = mail
	return s, box, in
}

// 「[Opus 5.6] loggedIn is namespace logged in to Claude for a year at that moment, by who.」
func loggedIn(t *testing.T, s *QNTXServer, in gardens, namespace, who string, at time.Time) {
	t.Helper()
	sealed, err := s.sealKey(namespace, standInToken+at.Format(time.RFC3339))
	require.NoError(t, err)
	loggedInOn(t, in, namespace, who, sealed, at)
}

// 「[Opus 5.6] loggedInOn is the line of a login that holds sealed.」
func loggedInOn(t *testing.T, in gardens, namespace, who, sealed string, at time.Time) {
	t.Helper()
	require.NoError(t, in.store[strings.ToLower(namespace)].CreateAttestation(&types.As{ID: "AS-" + namespace + at.Format("20060102150405"),
		Subjects: []string{keyLineSubject}, Predicates: []string{claudeKeyName}, Contexts: []string{namespace}, Actors: []string{who},
		Timestamp: at, CreatedAt: at, Source: "keys", Attributes: map[string]any{keySealed: sealed}}))
}

var loggedInAt = time.Date(2026, 12, 22, 22, 16, 25, 0, time.UTC)

// "and send an email alert on each day before it, 4 times."
func TestALoginThatEndsIsMailedOnEachOfItsLastFourDays(t *testing.T) {
	s, box, in := mailingAboutLogins(t)
	loggedIn(t, s, in, "garden", gardener, loggedInAt)

	// 「[Opus 5.6] Asked every hour, from ten days before it ends to two days after.」
	ends := loggedInAt.Add(yearLoginLasts)
	for at := ends.Add(-10 * 24 * time.Hour); at.Before(ends.Add(48 * time.Hour)); at = at.Add(time.Hour) {
		require.NoError(t, s.mailYearLogins(context.Background(), at))
	}
	assert.Equal(t, []string{
		"tim@example.com: garden's Claude login ends in 4 days, on 22 December 2027",
		"tim@example.com: garden's Claude login ends in 3 days, on 22 December 2027",
		"tim@example.com: garden's Claude login ends in 2 days, on 22 December 2027",
		"tim@example.com: garden's Claude login ends within a day, on 22 December 2027",
	}, box.subjects())
	assert.Contains(t, box.mails[0].Bodies.First().Content, "Log in again with agents login")
}

// "if its not set again"
func TestALoginSetAgainIsMailedAboutNoMore(t *testing.T) {
	s, box, in := mailingAboutLogins(t)
	loggedIn(t, s, in, "garden", gardener, loggedInAt)
	ends := loggedInAt.Add(yearLoginLasts)
	require.NoError(t, s.mailYearLogins(context.Background(), ends.Add(-90*time.Hour)))
	require.Len(t, box.mails, 1)

	loggedIn(t, s, in, "garden", gardener, ends.Add(-80*time.Hour))
	for left := 79; left > 0; left-- {
		require.NoError(t, s.mailYearLogins(context.Background(), ends.Add(-time.Duration(left)*time.Hour)))
	}
	assert.Len(t, box.mails, 1)
}

// 「[Opus 5.6] A mail that did not go is an error, and goes the next time the logins are looked at.」
func TestAMailOfALoginThatDidNotGoIsTriedAgain(t *testing.T) {
	s, box, in := mailingAboutLogins(t)
	loggedIn(t, s, in, "garden", gardener, loggedInAt)
	at := loggedInAt.Add(yearLoginLasts - 90*time.Hour)

	box.refuses = errors.New("the post is closed")
	assert.ErrorContains(t, s.mailYearLogins(context.Background(), at), "the login of garden ends")
	box.refuses = nil
	require.NoError(t, s.mailYearLogins(context.Background(), at.Add(time.Hour)))
	assert.Len(t, box.mails, 1)
}

// 「[Opus 5.6] A login by somebody this node has no address of is ROOT's to hear of.」
func TestALoginByNobodyKnownIsMailedToRoot(t *testing.T) {
	s, box, in := mailingAboutLogins(t)
	loggedIn(t, s, in, "orchard", "https://example.org/gone", loggedInAt)
	require.NoError(t, s.mailYearLogins(context.Background(), loggedInAt.Add(yearLoginLasts-time.Hour)))
	assert.Equal(t, []string{"ada@example.com: orchard's Claude login ends within a day, on 22 December 2027"}, box.subjects())
	assert.Contains(t, box.mails[0].Bodies.First().Content, "Log in again in Usage")
}

// "so you can see how your 1y logins are on different namespaces and if action is needed."
func TestUsageSaysEachLoginAndWhichNeedsSomebody(t *testing.T) {
	s, _, in := mailingAboutLogins(t)
	said := func(at time.Time) []yearLogin {
		logins, err := s.yearLogins(at)
		require.NoError(t, err)
		for i := range logins {
			logins[i].ends, logins[i].by = time.Time{}, nil
		}
		return logins
	}
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	assert.Empty(t, said(loggedInAt), "an agent nobody logged in for a year has no login to say")

	loggedIn(t, s, in, "orchard", gardener, loggedInAt)
	loggedIn(t, s, in, "garden", "https://example.org/gone", loggedInAt.Add(time.Hour))
	assert.Equal(t, []yearLogin{{Namespace: "orchard", Ends: "2027-12-22T22:16:25Z", By: "Tim", Mail: "tim@example.com"},
		{Namespace: "garden", Ends: "2027-12-22T23:16:25Z", By: "https://example.org/gone"}}, said(loggedInAt))

	ends := loggedInAt.Add(yearLoginLasts)
	assert.False(t, said(ends.Add(-97 * time.Hour))[0].Act)
	assert.True(t, said(ends.Add(-96 * time.Hour))[0].Act)
	assert.True(t, said(ends.Add(time.Hour))[0].Act, "one that ended needs somebody still")
}

// 「[Opus 5.6] Once its year is over the token is no login: the agent says it is not signed in, and can be signed in.」
func TestALoginThatEndedIsNoLogin(t *testing.T) {
	s, _, in := mailingAboutLogins(t)
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	signedIn := func() bool {
		am, refused := rootAsksAm(s, "am", sigil.Sent{"namespace": "garden", "harness": "claude"})
		require.Nil(t, refused)
		return am.GetAgent().GetSignedIn()
	}
	loggedIn(t, s, in, "garden", gardener, time.Now().Add(-yearLoginLasts-time.Hour))
	assert.False(t, signedIn())
	loggedIn(t, s, in, "garden", gardener, time.Now().Add(-yearLoginLasts+time.Hour))
	assert.True(t, signedIn())
}

// 「[Opus 5.6] Clean logged in on 2026-12-22 and was asked for as clean after a restart: it said it was not signed in.」
func TestALoginIsItsNamespacesHoweverTheNameIsWritten(t *testing.T) {
	s, _, in := mailingAboutLogins(t)
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	loggedIn(t, s, in, "Garden", gardener, time.Now())
	am, refused := rootAsksAm(s, "am", sigil.Sent{"namespace": "garden", "harness": "claude"})
	require.Nil(t, refused)
	assert.Empty(t, am.GetAgent().GetNotReady())
	assert.True(t, am.GetAgent().GetSignedIn())
}

// 「[Opus 5.6] A login that does not open is no sign-out: the agent says why it is not known.」
func TestALoginThatDoesNotOpenIsSaid(t *testing.T) {
	s, _, in := mailingAboutLogins(t)
	_, refused := rootAsksAm(s, "set", sonnetGarden)
	require.Nil(t, refused)
	sealed, err := s.sealKey("orchard", standInToken)
	require.NoError(t, err)
	loggedInOn(t, in, "garden", gardener, sealed, time.Now())
	am, refused := rootAsksAm(s, "am", sigil.Sent{"namespace": "garden", "harness": "claude"})
	require.Nil(t, refused)
	assert.Contains(t, am.GetAgent().GetNotReady(), "opens under neither this node's key")
}
