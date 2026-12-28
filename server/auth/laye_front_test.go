package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "AND LAYE OWNS IDENTITY"
// "BUT LAYE DOES NOT REALLY OWN USER, THE QNTX WAY"

// behindLaye is a signing node with laye in front of it: the node's own key,
// and laye's.
func behindLaye(t *testing.T) (h *Handler, sessionDID string, laye ed25519.PrivateKey, layeDID string, nodeDID string) {
	t.Helper()
	h, _, _, sessionDID, _ = signingNode(t)
	_, nodeKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	h.SetNodeKey(nodeKey)
	nodeDID, err = h.ownDID()
	require.NoError(t, err)
	_, laye, err = ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	layeDID = EncodeDIDKey(laye.Public().(ed25519.PublicKey))
	require.NoError(t, h.SetLaye(layeDID))
	return h, sessionDID, laye, layeDID, nodeDID
}

// carriedBy is what laye hands the node for a session it checked: laye's own
// signature, naming the session, for this node alone.
func carriedBy(t *testing.T, key ed25519.PrivateKey, issuer, subject, audience string) string {
	t.Helper()
	jti := make([]byte, assertionIDBytes)
	_, err := rand.Read(jti)
	require.NoError(t, err)
	signed, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, carriedClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: issuer, Subject: subject, Audience: jwt.ClaimStrings{audience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)), ID: hex.EncodeToString(jti),
		},
		// What laye might say of the session is not what the node goes by.
		Level:      string(LevelRoot),
		Namespaces: []string{"everything"},
		Label:      "laye",
	}).SignedString(key)
	require.NoError(t, err)
	return signed
}

func TestLayeCarriesASessionOnTheGrantTheNodeHoldsForIt(t *testing.T) {
	h, session, laye, layeDID, nodeDID := behindLaye(t)
	admitted, ok := presentedSigned(h, carriedBy(t, laye, layeDID, session, nodeDID))
	require.True(t, ok, "a session laye carried was not admitted")
	assert.Equal(t, session, admitted.ActsAs())
	assert.Equal(t, mastodonAccount, admitted.Identity)
	assert.Equal(t, string(LevelAttestor), admitted.LevelName(), "the level is the node's grant's, not laye's word")
	assert.Equal(t, []string{"ground"}, admitted.Namespaces, "the namespaces are the node's grant's, not laye's word")
}

// "laye owns identity, laye owns login, laye owns A2A"
//
// 「[Fable 5.2] A key laye carries that the node holds a grant for is admitted on that grant,」
// 「[Fable 5.2] and the node keeps the id laye holds for the grant's person all the same: on」
// 「[Fable 5.2] q, 2026-11-30, a key with a grant of q's own was carried and nothing was kept.」
func TestLayeCarryingASessionOnTheNodesGrantKeepsLayesUser(t *testing.T) {
	h, session, laye, layeDID, nodeDID := behindLaye(t)
	require.NoError(t, h.users.Put(User{
		ID: "this-nodes-own-id", Level: LevelRoot,
		Accounts: []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}},
	}))
	asked := 0
	h.SetLayeUserOf(func(route string) (string, []string, bool, error) {
		asked++
		return "the-user-laye-keeps", []string{route}, route == mastodonAccount, nil
	})

	admitted, ok := presentedSigned(h, carriedBy(t, laye, layeDID, session, nodeDID))
	require.True(t, ok, "a session laye carried was not admitted")
	assert.Equal(t, string(LevelAttestor), admitted.LevelName(), "the level is the node's grant's, not laye's word")

	here, found, err := h.users.ByRoute(mastodonAccount)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "the-user-laye-keeps", here.AtIssuer)

	_, ok = presentedSigned(h, carriedBy(t, laye, layeDID, session, nodeDID))
	require.True(t, ok)
	assert.Equal(t, 1, asked, "laye's record was read again for a User that holds its id")
}

func TestLayeCarryingASessionTheNodeHoldsNoGrantForIsRefused(t *testing.T) {
	h, _, laye, layeDID, nodeDID := behindLaye(t)
	_, stranger, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	strangerDID := EncodeDIDKey(stranger.Public().(ed25519.PublicKey))
	_, ok := presentedSigned(h, carriedBy(t, laye, layeDID, strangerDID, nodeDID))
	assert.False(t, ok, "laye carried a key the node grants nothing, and it was admitted")
}

func TestAKeyThatIsNotLayeCarriesNobody(t *testing.T) {
	h, session, _, _, nodeDID := behindLaye(t)
	_, other, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	otherDID := EncodeDIDKey(other.Public().(ed25519.PublicKey))
	_, ok := presentedSigned(h, carriedBy(t, other, otherDID, session, nodeDID))
	assert.False(t, ok, "a key that is not laye carried a session in")
}

func TestLayeCarriesOnlyToThisNode(t *testing.T) {
	h, session, laye, layeDID, _ := behindLaye(t)
	_, ok := presentedSigned(h, carriedBy(t, laye, layeDID, session, signedNodeOrigin))
	assert.False(t, ok, "laye's signature for another audience was admitted")
}

func TestLayeCarriesEachRequestOnce(t *testing.T) {
	h, session, laye, layeDID, nodeDID := behindLaye(t)
	signed := carriedBy(t, laye, layeDID, session, nodeDID)
	_, first := presentedSigned(h, signed)
	require.True(t, first)
	_, again := presentedSigned(h, signed)
	assert.False(t, again, "laye's signature for one request was admitted twice")
}

func TestLayeIsNamedByADIDKey(t *testing.T) {
	h := &Handler{}
	assert.Error(t, h.SetLaye("https://laye.example"))
	assert.NoError(t, h.SetLaye(""), "no laye in front is a node standing on its own")
}

// "BUT LAYE DOES NOT REALLY OWN USER, THE QNTX WAY"
func TestANodeLoggingInAtLayeHoldsItsOwnRoles(t *testing.T) {
	h, _, _, _, _ := behindLaye(t)
	require.NoError(t, h.SetPrimary("https://laye.example"))
	_, fromThePrimary := h.LinesFromThePrimary()
	assert.False(t, fromThePrimary, "a node with laye in front read who holds which role from laye")
}

// "AND LAYE OWNS IDENTITY"
// A key the node holds no grant for, which laye's record says is a person's,
// is that person, at the level the node gives them.
func TestLayeCarriesAKeyItsRecordSaysIsAPersons(t *testing.T) {
	h, _, laye, layeDID, nodeDID := behindLaye(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	keyDID := EncodeDIDKey(key.Public().(ed25519.PublicKey))
	h.SetLayeSays(func(did string) (string, bool, error) {
		return mastodonAccount, did == keyDID, nil
	})
	admitted, ok := presentedSigned(h, carriedBy(t, laye, layeDID, keyDID, nodeDID))
	require.True(t, ok, "a key laye's record names a person for was not admitted")
	// As a device sign-in is (device.go): its own client, admitted as the person.
	assert.Equal(t, keyDID, admitted.TokenDID)
	assert.Equal(t, mastodonAccount, admitted.Identity)
	assert.Equal(t, string(LevelRoot), admitted.LevelName(), "the level is the node's for the person, not laye's word")
}

// "say it wants to request a grant, like k does"
// "why would i not be able to see q grant requests here on the ag on this machine from q?"
//
// 「[Fable 5.2] A key laye carried that laye's record names nobody for is refused, and is」
// 「[Fable 5.2] told once as a key to admit. One laye's record names a person for is not told.」
func TestAKeyLayeCarriedThatIsNobodysIsToldOnceAsAKeyToAdmit(t *testing.T) {
	h, _, laye, layeDID, nodeDID := behindLaye(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	keyDID := EncodeDIDKey(key.Public().(ed25519.PublicKey))
	_, known, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	knownDID := EncodeDIDKey(known.Public().(ed25519.PublicKey))
	h.SetLayeSays(func(did string) (string, bool, error) {
		return mastodonAccount, did == knownDID, nil
	})
	var told []string
	h.SetUnknownKey(func(did, label string) { told = append(told, did, label) })

	_, ok := presentedSigned(h, carriedBy(t, laye, layeDID, keyDID, nodeDID))
	assert.False(t, ok, "a key laye holds nobody for was admitted")
	_, ok = presentedSigned(h, carriedBy(t, laye, layeDID, keyDID, nodeDID))
	assert.False(t, ok)
	_, ok = presentedSigned(h, carriedBy(t, laye, layeDID, knownDID, nodeDID))
	require.True(t, ok)

	require.Equal(t, []string{keyDID, ""}, told, "the key was told twice, not at all, or a person's key was told")
}

// "why can nameless entities come onto my ag and grab my attention?"
//
// 「[Opus 5.6] A session laye let in by the word of a key it knows no person of is refused, and nobody is asked」
// 「[Opus 5.6] to make it ROOT.」
func TestASessionLetInByAKeyOfNobodyAsksNoRoot(t *testing.T) {
	h, _, laye, layeDID, nodeDID := behindLaye(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	keyDID := EncodeDIDKey(key.Public().(ed25519.PublicKey))
	h.SetLayeSays(func(string) (string, bool, error) { return "", false, ErrLetInByNobody })
	var told []string
	h.SetUnknownKey(func(did, label string) { told = append(told, did, label) })

	_, ok := presentedSigned(h, carriedBy(t, laye, layeDID, keyDID, nodeDID))
	assert.False(t, ok, "a session of nobody's was admitted")
	assert.Empty(t, told, "ROOT was asked to admit a session")
}

// "laye owns identity, laye owns login, laye owns A2A"
//
// 「[Fable 5.2] A key laye carries is a person's by laye's record, and laye's record also」
// 「[Fable 5.2] says whose User that person is. The node keeps that id on its own User for」
// 「[Fable 5.2] them, so it holds the same human by laye's id without anybody logging in.」
func TestANodeKeepsTheUserLayesRecordNamesForAKeyItCarries(t *testing.T) {
	h, _, laye, layeDID, nodeDID := behindLaye(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	keyDID := EncodeDIDKey(key.Public().(ed25519.PublicKey))
	require.NoError(t, h.users.Put(User{
		ID: "this-nodes-own-id", Level: LevelRoot,
		Accounts: []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}},
	}))
	h.SetLayeSays(func(did string) (string, bool, error) {
		return mastodonAccount, did == keyDID, nil
	})
	h.SetLayeUserOf(func(route string) (string, []string, bool, error) {
		return "the-user-laye-keeps", []string{route}, route == mastodonAccount, nil
	})

	admitted, ok := presentedSigned(h, carriedBy(t, laye, layeDID, keyDID, nodeDID))
	require.True(t, ok, "a key laye's record names a person for was not admitted")
	assert.Equal(t, "this-nodes-own-id", admitted.UserID, "what the node admits them as is its own User")

	here, found, err := h.users.ByRoute(mastodonAccount)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "the-user-laye-keeps", here.AtIssuer)
}

// "and in the future, when you try to login with a root_identity atproto, you get access to the user it belongs to, root in our case"
//
// 「[Fable 5.2] laye names a key's person by one route, and this node knows that human by」
// 「[Fable 5.2] another. laye's User holds both, so the node's User reached by the other is」
// 「[Fable 5.2] theirs: the key is admitted as that User, and the node keeps laye's id on it.」
func TestANodeFindsItsUserByAnotherRouteOfTheHumanLayeKeeps(t *testing.T) {
	h, _, laye, layeDID, nodeDID := behindLaye(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	keyDID := EncodeDIDKey(key.Public().(ed25519.PublicKey))
	const another = "google:1"
	h.SetIdentities([]string{mastodonAccount, another}, nil)
	require.NoError(t, h.users.Put(User{
		ID: "this-nodes-own-id", Level: LevelRoot,
		Accounts: []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}},
	}))
	h.SetLayeSays(func(did string) (string, bool, error) {
		return another, did == keyDID, nil
	})
	h.SetLayeUserOf(func(route string) (string, []string, bool, error) {
		return "the-user-laye-keeps", []string{another, mastodonAccount}, route == another, nil
	})

	admitted, ok := presentedSigned(h, carriedBy(t, laye, layeDID, keyDID, nodeDID))
	require.True(t, ok, "a key laye's record names a person for was not admitted")
	assert.Equal(t, another, admitted.Identity, "the route laye named stays what admitted them")
	assert.Equal(t, "this-nodes-own-id", admitted.UserID, "the node's own User for the human")

	here, found, err := h.users.ByRoute(mastodonAccount)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "the-user-laye-keeps", here.AtIssuer)
}

// "its the move of User from QNTX to laye bro, so laye truly owns identity"
//
// 「[Opus 5.5] laye names a key's person by the id it keeps for them. The node admits them」
// 「[Opus 5.5] as its own User that holds the id, at the level its own list gives.」
func TestANodeAdmitsThePersonLayeNamesByItsOwnID(t *testing.T) {
	h, _, laye, layeDID, nodeDID := behindLaye(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	keyDID := EncodeDIDKey(key.Public().(ed25519.PublicKey))
	require.NoError(t, h.users.Put(User{
		ID: "this-nodes-own-id", Level: LevelRoot, AtIssuer: "the-user-laye-keeps",
		Accounts: []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}},
	}))
	h.SetLayeSays(func(did string) (string, bool, error) {
		return "the-user-laye-keeps", did == keyDID, nil
	})

	admitted, ok := presentedSigned(h, carriedBy(t, laye, layeDID, keyDID, nodeDID))
	require.True(t, ok, "a person laye named by its own id was not admitted")
	assert.Equal(t, mastodonAccount, admitted.Identity)
	assert.Equal(t, "this-nodes-own-id", admitted.UserID)
	assert.Equal(t, string(LevelRoot), admitted.LevelName())
}

// 「[Opus 5.5] An id no User here holds is nobody, and so is one two Users hold.」
func TestAnIDLayeNamesThatIsNotOneUsersAdmitsNobody(t *testing.T) {
	for _, holding := range []int{0, 2} {
		h, _, laye, layeDID, nodeDID := behindLaye(t)
		_, key, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		keyDID := EncodeDIDKey(key.Public().(ed25519.PublicKey))
		for i, id := range []string{"one", "other"} {
			user := User{ID: id, Level: LevelRoot}
			if i == 0 {
				user.Accounts = []UserAccount{{Provider: "mastodon", CanonicalID: mastodonAccount}}
			}
			if i < holding {
				user.AtIssuer = "the-user-laye-keeps"
			}
			require.NoError(t, h.users.Put(user))
		}
		h.SetLayeSays(func(string) (string, bool, error) { return "the-user-laye-keeps", true, nil })
		_, ok := presentedSigned(h, carriedBy(t, laye, layeDID, keyDID, nodeDID))
		assert.False(t, ok, "an id %d Users hold admitted somebody", holding)
	}
}

// A person the node no longer lists is nobody, whatever laye's record says.
func TestLayeNamingAPersonTheNodeDoesNotAdmitAdmitsNobody(t *testing.T) {
	h, _, laye, layeDID, nodeDID := behindLaye(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	keyDID := EncodeDIDKey(key.Public().(ed25519.PublicKey))
	h.SetLayeSays(func(string) (string, bool, error) { return "https://mastodon.example/@nobody", true, nil })
	_, ok := presentedSigned(h, carriedBy(t, laye, layeDID, keyDID, nodeDID))
	assert.False(t, ok, "laye named a person this node does not admit, and the key was admitted")
}

// Only laye's carrying reads laye's record: a key signing as itself stands on
// the node's own grant alone.
func TestAKeySigningAsItselfIsNotTakenOnLayesWord(t *testing.T) {
	h, _, _, _, _ := behindLaye(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	keyDID := EncodeDIDKey(key.Public().(ed25519.PublicKey))
	h.SetLayeSays(func(string) (string, bool, error) { return mastodonAccount, true, nil })
	_, ok := presentedSigned(h, carriedBy(t, key, keyDID, keyDID, h.publicOrigin()))
	assert.False(t, ok, "a key was taken on laye's word without laye carrying it")
}
