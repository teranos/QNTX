package auth

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// memUsers is the UserStore contract with nothing behind it. The parquet
// implementation is tested in crates/ats-duckdb; what is tested here is who
// gets minted and when, which is policy rather than storage.
type memUsers struct {
	held []User
}

func (m *memUsers) ByRoute(route string) (User, bool, error) {
	u, found := reachedBy(m.held, route)
	return u, found, nil
}

func (m *memUsers) List() ([]User, error) { return m.held, nil }

func (m *memUsers) Put(u User) error {
	for i, held := range m.held {
		if held.ID == u.ID {
			m.held[i] = u
			return nil
		}
	}
	m.held = append(m.held, u)
	return nil
}

// A store that answers nothing but failure, for the paths that have to decide
// what to do when they cannot read.
type brokenUsers struct{}

func (brokenUsers) ByRoute(string) (User, bool, error) {
	return User{}, false, errors.New("the store is not answering")
}
func (brokenUsers) List() ([]User, error) { return nil, errors.New("the store is not answering") }
func (brokenUsers) Put(User) error        { return errors.New("the store is not answering") }

// A store that reads fine and refuses every write, which is the shape of the
// failure that admitted someone as nobody.
type unwritableUsers struct{ memUsers }

func (*unwritableUsers) Put(User) error { return errors.New("the store will not take a write") }

func handlerWithUsers(t *testing.T) (*Handler, *memUsers) {
	t.Helper()
	store := &memUsers{}
	return &Handler{users: store, logger: zap.NewNop().Sugar()}, store
}

// The binding an account route arrives with. Only the fields a User reads.
func accountBinding(provider, canonicalID, handle string) *SignedBinding {
	b := &SignedBinding{}
	b.Claim.Provider = provider
	b.Claim.CanonicalID = canonicalID
	b.Claim.Handle = &handle
	return b
}

func mastodonBinding(handle string) *SignedBinding {
	return accountBinding("mastodon", mastodonAccount, handle)
}

// Proving a listed identity has three ends, and only three: a ROOT User exists
// and you log into it, none exists and you claim it, or nothing you hold is
// listed and you get no account at all.

// The middle one is decided by reading the store. A read that failed used to
// answer "empty", which is the first case wearing the second's clothes — it
// offers a claim on a node that already has an owner.
func TestAFailedReadIsNotAnUnclaimedNode(t *testing.T) {
	h := &Handler{users: brokenUsers{}, logger: zap.NewNop().Sugar()}

	_, err := h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), "did:key:zBrowser")

	require.Error(t, err, "a store that cannot be read must not read as a node nobody owns")
	assert.Contains(t, err.Error(), mastodonAccount)
}

// And a store that reads but cannot be written has claimed nothing, so the
// admission it was part of is not one.
func TestAClaimThatCannotBeWrittenIsNotAClaim(t *testing.T) {
	h := &Handler{users: &unwritableUsers{}, logger: zap.NewNop().Sugar()}

	_, err := h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), "did:key:zBrowser")

	require.Error(t, err, "a ROOT User that was never written cannot be logged in as")
}

// Losing a way to reach someone is not losing them. A User that already exists
// still admits, even when this browser's key cannot be recorded beside it.
func TestAnExistingUserAdmitsWhenTheKeyCannotBeWritten(t *testing.T) {
	store := &unwritableUsers{}
	store.held = append(store.held, User{
		ID:       "US-USER-ALREADY",
		Level:    LevelRoot,
		Accounts: []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}},
	})
	h := &Handler{users: store, logger: zap.NewNop().Sugar()}

	u, err := h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), "did:key:zBrowser")

	require.NoError(t, err)
	assert.Equal(t, "US-USER-ALREADY", u.ID)
}

// A store of its own, so the race being tested is the handler's rather than
// the fake's. The pause is the network round trip a real store makes.
type slowUsers struct {
	mu   sync.Mutex
	held []User
}

func (s *slowUsers) ByRoute(route string) (User, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.held {
		if u.Reaches(route) {
			return u, true, nil
		}
	}
	return User{}, false, nil
}

func (s *slowUsers) List() ([]User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	time.Sleep(time.Millisecond)
	return append([]User(nil), s.held...), nil
}

func (s *slowUsers) Put(u User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, held := range s.held {
		if held.ID == u.ID {
			s.held[i] = u
			return nil
		}
	}
	s.held = append(s.held, u)
	return nil
}

// A node with two ROOT Users has no owner. Read-then-write with a round trip in
// between is where that happens, so the mint is serialised.
func TestTwoRoutesAtOnceMintOneRoot(t *testing.T) {
	store := &slowUsers{}
	h := &Handler{users: store, logger: zap.NewNop().Sugar()}

	routes := []string{mastodonAccount, atprotoAccount, "did:key:zThird", "did:key:zFourth"}
	var wg sync.WaitGroup
	for _, route := range routes {
		wg.Add(1)
		go func(route string) {
			defer wg.Done()
			_, _ = h.joinUser(route, nil, "did:key:zBrowser")
		}(route)
	}
	wg.Wait()

	held, err := store.List()
	require.NoError(t, err)
	assert.Len(t, held, 1, "each route minted its own ROOT User")
}

// Proving a listed route is what creates the first User, and the first User is
// always the ROOT User. There is no separate act.
func TestTheFirstProvenRouteMintsRoot(t *testing.T) {
	h, store := handlerWithUsers(t)

	h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), "did:key:zBrowserOne")

	u, found, err := store.ByRoute(mastodonAccount)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, LevelRoot, u.Level)
	assert.Empty(t, u.CreatedBy, "ROOT names the node that admitted it, and that is not built yet")
	require.Len(t, u.Accounts, 1)
	assert.Equal(t, "mastodon", u.Accounts[0].Provider)
	assert.Equal(t, "@tim@mastodon.example", u.Accounts[0].Handle)
}

// A User is not the browser it logged in from. laye mints a key per browser and
// a phone is a browser, so every session a person opens is one more key on the
// same record rather than one more person.
func TestEveryBrowserJoinsTheSameUser(t *testing.T) {
	h, store := handlerWithUsers(t)

	sessions := []string{
		"did:key:zLaptopFirefox",
		"did:key:zLaptopChrome",
		"did:key:zPhone",
		"did:key:zSecondPhone",
		"did:key:zTablet",
	}
	for _, did := range sessions {
		h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), did)
	}

	require.Len(t, store.held, 1, "the same route reached five times is one User")

	dids := []string{}
	for _, k := range store.held[0].Keys {
		assert.Equal(t, OriginBrowser, k.Origin)
		dids = append(dids, k.DID)
	}
	assert.ElementsMatch(t, sessions, dids)
}

// A browser that logs in again is not a third key.
func TestTheSameBrowserIsNotRecordedTwice(t *testing.T) {
	h, store := handlerWithUsers(t)

	h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), "did:key:zBrowserOne")
	h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), "did:key:zBrowserOne")

	require.Len(t, store.held, 1)
	assert.Len(t, store.held[0].Keys, 1)
}

// A did:key entry needs no binding, and the key that proved itself is the
// route. It is written down as a key rather than as an account.
func TestADidKeyRouteIsRecordedAsAKey(t *testing.T) {
	h, store := handlerWithUsers(t)
	const route = "did:key:zStandsAlone"

	h.joinUser(route, nil, route)

	u, found, err := store.ByRoute(route)
	require.NoError(t, err)
	require.True(t, found)
	assert.Empty(t, u.Accounts)
	require.Len(t, u.Keys, 1, "the route is the key, not a second entry")
	assert.Equal(t, route, u.Keys[0].DID)
}

// There is one ROOT User, and listing several routes is how that one User is
// reached from more than one place. A person holds accounts at as many
// providers as they like, and every listed route reaches the same record.
func TestEveryListedRouteReachesOneUser(t *testing.T) {
	h, store := handlerWithUsers(t)

	h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), "did:key:zBrowser")
	h.joinUser("did:plc:tim", accountBinding("atproto", "did:plc:tim", "@tim.bsky.social"), "did:key:zBrowser")
	h.joinUser("https://github.com/tim", accountBinding("github", "https://github.com/tim", "@tim"), "did:key:zBrowser")
	h.joinUser("did:key:zTimsOwnKey", nil, "did:key:zBrowser")

	require.Len(t, store.held, 1, "several providers is still one person")
	u := store.held[0]
	assert.Equal(t, LevelRoot, u.Level)

	assert.True(t, u.Reaches(mastodonAccount))
	assert.True(t, u.Reaches("did:plc:tim"))
	assert.True(t, u.Reaches("https://github.com/tim"))
	assert.True(t, u.Reaches("did:key:zTimsOwnKey"), "a key of their own is a route too")
}

// "and i could have my azure as another root identity"
//
// 「[Opus 5.6] An Azure account signed in at q before it was listed and was registered at the door.」
// 「[Opus 5.6] Listed, it was ROOT by level and reached the registration, not the ROOT User.」
func registeredThenListed(t *testing.T) (*Handler, *memUsers, string) {
	t.Helper()
	const account = "azure:tenant:object"
	h, store := handlerWithUsers(t)
	store.held = []User{
		{ID: "US-DOOR", Level: LevelPublicRegistration, Namespace: "default",
			Accounts: []UserAccount{{CanonicalID: account}}},
		{ID: "US-ROOT", Level: LevelRoot,
			Accounts: []UserAccount{{Provider: "google", CanonicalID: "google:1"}}},
	}
	h.SetIdentities([]string{"google:1", account}, nil)
	return h, store, account
}

func TestAnAccountRegisteredAtADoorAndThenListedJoinsROOT(t *testing.T) {
	h, store, account := registeredThenListed(t)

	u, err := h.joinUser(account, accountBinding("azure", account, "tim"), "did:key:zBrowser")

	require.NoError(t, err)
	assert.Equal(t, "US-ROOT", u.ID)
	require.Len(t, store.held, 2, "nobody new is made")
	reached, found, err := store.ByRoute(account)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "US-ROOT", reached.ID)
	assert.True(t, reached.HoldsKey("did:key:zBrowser"))
	assert.Contains(t, h.routesOf(account), "google:1", "ROOT's devices answer for the account")

	again, err := h.joinUser(account, accountBinding("azure", account, "tim"), "did:key:zBrowser")
	require.NoError(t, err)
	assert.Len(t, again.Accounts, 2, "the account is written once")
}

func TestAnAccountRegisteredAtADoorJoinsROOTByThePrimarysWord(t *testing.T) {
	h, _, account := registeredThenListed(t)

	u, err := h.userFromThePrimary(account)

	require.NoError(t, err)
	assert.Equal(t, "US-ROOT", u.ID)
}

func TestAnAccountRegisteredAtADoorAndNotListedStaysAtTheDoor(t *testing.T) {
	h, _, account := registeredThenListed(t)
	h.SetIdentities([]string{"google:1"}, nil)

	u, err := h.userFromThePrimary(account)

	require.NoError(t, err)
	assert.Equal(t, "US-DOOR", u.ID)
}

// Nothing is keyed by provider, so a second account at the same one is a second
// account rather than a replacement. Two instances, one person.
func TestTwoAccountsAtTheSameProviderBothLand(t *testing.T) {
	h, store := handlerWithUsers(t)

	h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), "did:key:zBrowser")
	h.joinUser("https://other.example/@tim",
		accountBinding("mastodon", "https://other.example/@tim", "@tim@other.example"), "did:key:zBrowser")

	require.Len(t, store.held, 1)
	require.Len(t, store.held[0].Accounts, 2)

	handles := []string{}
	for _, a := range store.held[0].Accounts {
		assert.Equal(t, "mastodon", a.Provider)
		handles = append(handles, a.Handle)
	}
	assert.ElementsMatch(t, []string{"@tim@mastodon.example", "@tim@other.example"}, handles)
}

// A key an authenticator derived is a device, not a browser. Both are keys the
// same User holds, and what tells them apart is where they came from.
func TestEnrollingADeviceRecordsItAsADevice(t *testing.T) {
	h, store := handlerWithUsers(t)

	h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), "did:key:zPhoneBrowser")
	h.joinDeviceKey(mastodonAccount, "did:key:zPhoneFinger")

	require.Len(t, store.held, 1)
	origins := map[string]string{}
	for _, k := range store.held[0].Keys {
		origins[k.DID] = k.Origin
	}
	assert.Equal(t, OriginBrowser, origins["did:key:zPhoneBrowser"])
	assert.Equal(t, OriginDevice, origins["did:key:zPhoneFinger"])
}

// The same finger derives the same key, so enrolling again is not a second one.
func TestEnrollingTheSameDeviceTwiceIsOneKey(t *testing.T) {
	h, store := handlerWithUsers(t)

	h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), "did:key:zBrowser")
	h.joinDeviceKey(mastodonAccount, "did:key:zFinger")
	h.joinDeviceKey(mastodonAccount, "did:key:zFinger")

	require.Len(t, store.held, 1)
	assert.Len(t, store.held[0].Keys, 2, "one browser and one device")
}

// Every phone a person enrols is another device key on the one record.
func TestEveryDeviceJoinsTheSameUser(t *testing.T) {
	h, store := handlerWithUsers(t)

	h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), "did:key:zBrowser")
	for _, did := range []string{"did:key:zLaptopTouchID", "did:key:zPhoneFaceID", "did:key:zYubikey"} {
		h.joinDeviceKey(mastodonAccount, did)
	}

	require.Len(t, store.held, 1)
	devices := 0
	for _, k := range store.held[0].Keys {
		if k.Origin == OriginDevice {
			devices++
		}
	}
	assert.Equal(t, 3, devices)
}

// The User is resolved once, when the session is made, so no request after it
// has to scan the store to know who is asking.
func TestASessionCarriesTheUser(t *testing.T) {
	h, store := handlerWithUsers(t)
	h.sessions = newSessionStore(24)

	h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), "did:key:zBrowser")
	require.Len(t, store.held, 1)
	store.held[0].DisplayName = "tim"

	token, err := h.sessions.create(mastodonAccount, h.userFor(mastodonAccount))
	require.NoError(t, err)

	userID, display_name, namespace := h.sessions.userOf(token)
	assert.Equal(t, store.held[0].ID, userID)
	assert.Equal(t, "tim", display_name)
	assert.Empty(t, namespace, "ROOT walked up to no door")
}

// A deployment that keeps no Users still issues sessions. They name a route and
// nobody, which is what the row falls back to drawing.
func TestASessionWithoutAUserStoreNamesNobody(t *testing.T) {
	h := &Handler{users: &memUsers{}, sessions: newSessionStore(24), logger: zap.NewNop().Sugar()}

	token, err := h.sessions.create(mastodonAccount, h.userFor(mastodonAccount))
	require.NoError(t, err)

	userID, display_name, namespace := h.sessions.userOf(token)
	assert.Empty(t, userID)
	assert.Empty(t, display_name)
	assert.Empty(t, namespace)
}

// The ROOT User is root before they say otherwise, so they never have to say
// anything. Nobody else gets a name they did not choose.
func TestRootIsCalledRootUntilItSaysOtherwise(t *testing.T) {
	root := User{Level: LevelRoot}
	assert.Equal(t, RootName, root.Name())

	named := User{Level: LevelRoot, DisplayName: "tim"}
	assert.Equal(t, "tim", named.Name(), "what they set wins over the default")

	attestor := User{Level: LevelAttestor}
	assert.Empty(t, attestor.Name(), "root is not a name anyone else falls back to")
}

// A backend with no User store records nothing. An admission that worked is not
// undone by there being nowhere to write it down.
func TestAdmissionSurvivesHavingNoUserStore(t *testing.T) {
	h := &Handler{users: &memUsers{}, logger: zap.NewNop().Sugar()}

	assert.NotPanics(t, func() {
		h.joinUser(mastodonAccount, mastodonBinding("@tim@mastodon.example"), "did:key:zBrowserOne")
	})
}
