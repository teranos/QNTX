package auth

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"

	"github.com/teranos/QNTX/internal/access"
	qntxtest "github.com/teranos/QNTX/internal/testing"
)

// countingTokens is a record that says how often it was read and what was
// written to it, so a test can hold it to never being either.
type countingTokens struct {
	held    []TokenRecord
	records int
	puts    []string
	forgot  []string
}

func (r *countingTokens) Records() ([]TokenRecord, error) {
	r.records++
	return append([]TokenRecord(nil), r.held...), nil
}

func (r *countingTokens) PutRecord(t TokenRecord) error {
	r.puts = append(r.puts, t.ID)
	for at, held := range r.held {
		if held.Hash == t.Hash {
			r.held[at] = t
			return nil
		}
	}
	r.held = append(r.held, t)
	return nil
}

func aToken(hash, label string) IssuedToken {
	return IssuedToken{
		Hash:       hash,
		DID:        "did:key:z" + hash,
		Label:      label,
		MintedBy:   "https://mastodon.example/@tim",
		Level:      LevelAttestor,
		Namespaces: []string{"default"},
		ExpiresAt:  NeverEnds(),
	}
}

// The whole reason a token moves onto the node: its record was rewritten on
// every use, which is one S3 PUT per authenticated request.
func TestRecordingAUseNeverReachesTheRecord(t *testing.T) {
	record := &countingTokens{}
	table, _, err := OpenTokenTable(qntxtest.CreateTestDB(t), record)
	require.NoError(t, err)

	_, err = table.Issue(aToken("abc", "one"))
	require.NoError(t, err)
	require.Len(t, record.puts, 1, "minting has to write the record")

	for range 20 {
		require.NoError(t, table.Touch("abc"))
	}
	assert.Len(t, record.puts, 1, "recording a use wrote the record")
}

// The trap. A token that has been used differs from its object by last_used_at
// alone, and a take-in that compares every field writes every used token back
// at every open — spending on S3 exactly what moving the table stopped
// spending, with every other test still passing.
func TestOpeningDoesNotWriteBackATokenThatWasOnlyUsed(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	record := &countingTokens{}

	first, _, err := OpenTokenTable(db, record)
	require.NoError(t, err)
	_, err = first.Issue(aToken("abc", "one"))
	require.NoError(t, err)
	require.NoError(t, first.Touch("abc"))
	require.NoError(t, first.Flush())
	record.puts = nil

	_, done, err := OpenTokenTable(db, record)
	require.NoError(t, err)
	assert.Empty(t, record.puts, "a token whose only difference is its last use was written back")
	assert.Equal(t, 0, done.WrittenBack)
}

// A gated request resolves a hash. It must not be a read of the record.
func TestTheTokenRecordIsReadOnceOnOpenAndNeverOnARequest(t *testing.T) {
	record := &countingTokens{}
	table, _, err := OpenTokenTable(qntxtest.CreateTestDB(t), record)
	require.NoError(t, err)
	_, err = table.Issue(aToken("abc", "one"))
	require.NoError(t, err)
	assert.Equal(t, 1, record.records)

	for range 20 {
		_, live := table.Lookup("abc")
		assert.True(t, live)
	}
	assert.Equal(t, 1, record.records, "a request read the record")
}

// Moving a client is a change to what it is, so the record carries it too, and
// a table rebuilt from the record after host loss holds the client where it was
// moved to.
func TestAMoveReachesTheTableAndTheRecord(t *testing.T) {
	record := &countingTokens{}
	table, _, err := OpenTokenTable(qntxtest.CreateTestDB(t), record)
	require.NoError(t, err)
	client := aToken("abc", "grok")
	client.Level = LevelOAuth
	id, err := table.Issue(client)
	require.NoError(t, err)

	require.NoError(t, table.SetNamespaces(id, []string{"vakconnectie"}))

	held, live := table.Lookup("abc")
	require.True(t, live)
	assert.Equal(t, []string{"vakconnectie"}, held.Namespaces)
	require.Len(t, record.held, 1)
	assert.Equal(t, []string{"vakconnectie"}, record.held[0].Namespaces, "the record kept the namespace the client was moved away from")
}

// ROOT's client is ROOT's in the table and in the record. Dropped on write, its
// token was a connector's, and /mcp refused it.
func TestROOTsClientIsROOTsInTheTableAndTheRecord(t *testing.T) {
	record := &countingTokens{}
	table, _, err := OpenTokenTable(qntxtest.CreateTestDB(t), record)
	require.NoError(t, err)

	_, _, err = table.Create(NewToken{
		Label: "chatgpt", MintedBy: "https://mastodon.example/@tim", Level: LevelOAuth,
		ReturnAddress: "https://chatgpt.com/connector/oauth/abc", ExpiresAt: NeverEnds(), Root: true,
	})
	require.NoError(t, err)

	listed, err := table.List()
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.True(t, listed[0].Root, "the table dropped ROOT's client")
	require.Len(t, record.held, 1)
	assert.True(t, record.held[0].Root, "the record dropped ROOT's client")
}

// A token the record holds and the table lacks is what rebuilds the table
// after host loss.
func TestOpeningTakesInTheTokensTheRecordHoldsAndTheTableLacks(t *testing.T) {
	never := access.NeverExpires
	record := &countingTokens{held: []TokenRecord{{
		ID: "T-1", Hash: "abc", Label: "one", DID: "did:key:zabc",
		Level: string(LevelAttestor), Namespaces: []string{"default"}, CreatedAt: 1, ExpiresAt: &never,
	}}}
	table, done, err := OpenTokenTable(qntxtest.CreateTestDB(t), record)
	require.NoError(t, err)
	assert.Equal(t, 1, done.TakenIn)

	_, live := table.Lookup("abc")
	assert.True(t, live, "a token taken in from the record does not authorize")
}

// A token minted before a token had to say when it ends meant never: migration
// 076 writes that down, and the token keeps working.
func TestATokenFromBeforeExpiriesWereSaidNeverEnds(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	_, err := db.Exec(`INSERT INTO access_tokens (hash, id, record) VALUES (?, ?, ?)`, "old",
		"T-OLD", `{"id":"T-OLD","hash":"old","label":"old","level":"ATTESTOR","namespaces":["default"],"created_at":1}`)
	require.NoError(t, err)
	written, err := os.ReadFile("../../internal/db/sqlite/migrations/076_a_token_says_when_it_ends.sql")
	require.NoError(t, err)
	_, err = db.Exec(string(written))
	require.NoError(t, err)

	table, _, err := OpenTokenTable(db, nil)
	require.NoError(t, err)
	_, live := table.Lookup("old")
	assert.True(t, live, "a token from before expiries were said stopped working")
}

func (r *countingTokens) Forget(hash string) error {
	r.forgot = append(r.forgot, hash)
	for at, held := range r.held {
		if held.Hash == hash {
			r.held = append(r.held[:at], r.held[at+1:]...)
			return nil
		}
	}
	return nil
}

// strictTokens is a record that takes a list only as a list, as the one behind
// the table on parquet does: null where a sequence belongs is refused there.
type strictTokens struct {
	countingTokens
	refuse bool
}

func (r *strictTokens) PutRecord(t TokenRecord) error {
	if r.refuse {
		return errors.New("the record is not answering")
	}
	if t.Namespaces == nil || t.ScopeRead == nil || t.ScopeWrite == nil {
		return errors.Newf("invalid type: null, expected a sequence (access token %s)", t.Label)
	}
	return r.countingTokens.PutRecord(t)
}

// A token issued with no namespaces named acts in every one the node serves,
// and that is an empty list in the record, never a missing one. The ROOT
// agent's token is issued this way (ADR-048).
func TestATokenIssuedWithNoNamespacesReachesTheRecordWhole(t *testing.T) {
	record := &strictTokens{}
	table, _, err := OpenTokenTable(qntxtest.CreateTestDB(t), record)
	require.NoError(t, err)

	everywhere := aToken("abc", "root-agent")
	everywhere.Namespaces = nil
	_, err = table.Issue(everywhere)
	require.NoError(t, err)

	require.Len(t, record.held, 1)
	assert.Equal(t, []string{}, record.held[0].Namespaces)
}

// A token whose record write failed is in the table alone, and the next open
// writes it to the record: the table is the truth.
func TestOpeningWritesBackATokenTheRecordLacks(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	record := &strictTokens{refuse: true}
	first, _, err := OpenTokenTable(db, record)
	require.NoError(t, err)
	_, err = first.Issue(aToken("abc", "one"))
	require.Error(t, err)
	require.Empty(t, record.held)

	record.refuse = false
	_, done, err := OpenTokenTable(db, record)
	require.NoError(t, err)
	assert.Equal(t, 1, done.WrittenBack)
	require.Len(t, record.held, 1)
	assert.Equal(t, "abc", record.held[0].Hash)
}

// The record is opened without reading what the table holds as expired, so
// its lacking one is no disagreement: nothing is written back, and the table
// still lists it.
func TestAnExpiredTokenTheRecordWasNotReadForIsNotWrittenBack(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	first, _, err := OpenTokenTable(db, nil)
	require.NoError(t, err)
	spent := aToken("spent", "carried")
	ended := time.Now().Add(-time.Minute)
	spent.ExpiresAt = &ended
	_, err = first.Issue(spent)
	require.NoError(t, err)
	_, err = first.Issue(aToken("live", "kept"))
	require.NoError(t, err)

	skipped, err := ExpiredTokenHashes(db, time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, []string{"spent"}, skipped)

	record := &countingTokens{}
	reopened, done, err := OpenTokenTable(db, record)
	require.NoError(t, err)
	assert.Equal(t, 1, done.WrittenBack)
	require.Len(t, record.held, 1)
	assert.Equal(t, "live", record.held[0].Hash)

	listed, err := reopened.List()
	require.NoError(t, err)
	assert.Len(t, listed, 2, "an expired token left the table's list")
}

// "we need to keep users in mem"
//
// The gate reads a token and records its use on every request. Neither may
// wait on the operational db: that is where one namespace's flood of requests
// queued every other namespace's behind it.
func TestAGatedRequestNeverAsksTheOperationalDb(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	table, _, err := OpenTokenTable(db, nil)
	require.NoError(t, err)
	_, err = table.Issue(aToken("abc", "one"))
	require.NoError(t, err)

	require.NoError(t, db.Close())

	_, live := table.Lookup("abc")
	assert.True(t, live, "a token was not found once the operational db stopped answering")
	assert.NoError(t, table.Touch("abc"))
}

// A use is kept in memory and written on Flush, and until then the token says
// it was used all the same.
func TestLastUsedReachesTheTableOnFlush(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	table, _, err := OpenTokenTable(db, nil)
	require.NoError(t, err)
	_, err = table.Issue(aToken("abc", "one"))
	require.NoError(t, err)

	require.NoError(t, table.Touch("abc"))
	listed, err := table.List()
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.NotNil(t, listed[0].LastUsedAt, "a use not yet written is not shown")

	reopened, _, err := OpenTokenTable(db, nil)
	require.NoError(t, err)
	written, err := reopened.List()
	require.NoError(t, err)
	assert.Nil(t, written[0].LastUsedAt, "a use reached the table before Flush")

	require.NoError(t, table.Flush())
	reopened, _, err = OpenTokenTable(db, nil)
	require.NoError(t, err)
	written, err = reopened.List()
	require.NoError(t, err)
	assert.Equal(t, listed[0].LastUsedAt, written[0].LastUsedAt)
}

// A flush the table refuses loses nothing: the use stays for the next.
func TestALastUsedTheTableRefusedIsKept(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	table, _, err := OpenTokenTable(db, nil)
	require.NoError(t, err)
	_, err = table.Issue(aToken("abc", "one"))
	require.NoError(t, err)
	require.NoError(t, table.Touch("abc"))

	require.NoError(t, db.Close())
	assert.Error(t, table.Flush())

	listed, err := table.List()
	require.NoError(t, err)
	assert.NotNil(t, listed[0].LastUsedAt, "a use the table refused was dropped")
}

// 「[Opus 5.5] A token is found by its DID without listing every token: an agent's token」
// 「[Opus 5.5] asks after the token it runs under on every request.」
func TestATokenIsFoundByItsDID(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	table, _, err := OpenTokenTable(db, nil)
	require.NoError(t, err)
	id, err := table.Issue(aToken("abc", "one"))
	require.NoError(t, err)
	_, err = table.Issue(aToken("def", "two"))
	require.NoError(t, err)

	found, held := table.ByDID("did:key:zabc")
	require.True(t, held)
	assert.Equal(t, id, found.ID)
	assert.Equal(t, "one", found.Label)
	_, held = table.ByDID("did:key:znobody")
	assert.False(t, held)

	// 「[Opus 5.5] Revoked is still found, and says so: whether it is live is the caller's.」
	require.NoError(t, table.Revoke(id))
	found, held = table.ByDID("did:key:zabc")
	require.True(t, held)
	assert.NotNil(t, found.RevokedAt)

	// 「[Opus 5.5] A table opened again knows its tokens by DID as well.」
	reopened, _, err := OpenTokenTable(db, nil)
	require.NoError(t, err)
	found, held = reopened.ByDID("did:key:zdef")
	require.True(t, held)
	assert.Equal(t, "two", found.Label)
}

// q starved on this: every request signed by a session's key asked for the
// list, and the list parsed every token's record again. 89% of the node's CPU.
func TestTheTableIsParsedOnceUntilATokenChanges(t *testing.T) {
	table, _, err := OpenTokenTable(qntxtest.CreateTestDB(t), &countingTokens{})
	require.NoError(t, err)
	for _, hash := range []string{"abc", "def", "ghi"} {
		_, err = table.Issue(aToken(hash, "token "+hash))
		require.NoError(t, err)
	}

	// The tokens were made in one second, so their order is their ids': each is found by its label.
	labeled := func(listed []TokenInfo, label string) *TokenInfo {
		for at := range listed {
			if listed[at].Label == label {
				return &listed[at]
			}
		}
		require.Fail(t, "no token is labeled "+label)
		return nil
	}

	for range 50 {
		listed, err := table.List()
		require.NoError(t, err)
		require.Len(t, listed, 3)
	}
	assert.Equal(t, 1, table.parses, "a request parsed the table again")

	// A token that changes is read anew, once.
	listed, err := table.List()
	require.NoError(t, err)
	require.NoError(t, table.Revoke(labeled(listed, "token abc").ID))
	for range 10 {
		listed, err = table.List()
		require.NoError(t, err)
	}
	assert.NotNil(t, labeled(listed, "token abc").RevokedAt, "the list did not see the token revoked")
	assert.Equal(t, 2, table.parses)

	// A use is seen without reading anything again.
	require.NoError(t, table.Touch("def"))
	listed, err = table.List()
	require.NoError(t, err)
	assert.NotNil(t, labeled(listed, "token def").LastUsedAt, "the list did not see the token used")
	assert.Equal(t, 2, table.parses)

	// What a caller does to what it was handed is not in the next list.
	mine := labeled(listed, "token def")
	mine.Namespaces[0] = "elsewhere"
	mine.Label = "scribbled on"
	again, err := table.List()
	require.NoError(t, err)
	assert.Equal(t, "default", labeled(again, "token def").Namespaces[0])
}

// 「[Fable 5.2] countedLists is the table, saying how often it was listed.」
type countedLists struct {
	*TokenTable
	lists int
}

func (l *countedLists) List() ([]TokenInfo, error) {
	l.lists++
	return l.TokenTable.List()
}

// 「[Fable 5.2] A client is asked for on every request a key signs, a session's own key」
// 「[Fable 5.2] among them: it is found by its DID, and the table is not listed for either.」
// 「[Fable 5.2] Listed for each, it was what q spent its CPU on.」
func TestAClientIsFoundByItsDIDAndTheTableIsNotListed(t *testing.T) {
	table, _, err := OpenTokenTable(qntxtest.CreateTestDB(t), &countingTokens{})
	require.NoError(t, err)
	_, _, err = table.Create(NewToken{
		Label: "app", MintedBy: mastodonAccount, Level: LevelOAuth,
		Namespaces: []string{NamespaceDefault()}, ReturnAddress: appReturn, ExpiresAt: NeverEnds(),
	})
	require.NoError(t, err)
	for _, hash := range []string{"abc", "def"} {
		_, err = table.Issue(aToken(hash, "token "+hash))
		require.NoError(t, err)
	}
	all, err := table.List()
	require.NoError(t, err)
	var app TokenInfo
	for _, one := range all {
		if one.Label == "app" {
			app = one
		}
	}
	require.NotEmpty(t, app.DID)
	parsedSoFar := table.parses

	h := handlerWithDoors(t)
	asked := &countedLists{TokenTable: table}
	h.tokens = asked
	for range 50 {
		// 「[Fable 5.2] A session's own key, which names a token and no client: the case every signed request is.」
		_, found := h.clientByDID("did:key:zabc")
		require.False(t, found, "a token that is no client's was taken for a client")
		client, found := h.clientByDID(app.DID)
		require.True(t, found, "the client its DID names was not found")
		assert.Equal(t, "app", client.Label)
		assert.Equal(t, appReturn, client.ReturnAddress)
		by, known := h.MintedBy(app.DID)
		require.True(t, known)
		assert.Equal(t, mastodonAccount, by)
	}
	assert.Equal(t, parsedSoFar, table.parses, "finding a client by its DID parsed the table")
	assert.Zero(t, asked.lists, "finding a client by its DID listed the table")

	// 「[Fable 5.2] A DID no token holds names no client, and one whose token is no client's names none either.」
	_, found := h.clientByDID("did:key:z6Mknobody")
	assert.False(t, found)

	// 「[Fable 5.2] A client revoked is no door.」
	require.NoError(t, table.Revoke(app.ID))
	_, found = h.clientByDID(app.DID)
	assert.False(t, found, "a revoked client still answers")
}

// "22,110 access tokens for 23 users"
func TestAnExpiredTokenIsForgottenAndALiveOneIsKept(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	record := &countingTokens{}
	table, _, err := OpenTokenTable(db, record)
	require.NoError(t, err)

	gone := aToken("gone", "expired")
	past := time.Now().Add(-time.Hour)
	gone.ExpiresAt = &past
	_, err = table.Issue(gone)
	require.NoError(t, err)
	_, err = table.Issue(aToken("kept", "alive"))
	require.NoError(t, err)

	dropped, err := table.DropExpired(time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, 1, dropped)
	assert.Equal(t, []string{"gone"}, record.forgot)

	_, found, err := table.byHash("gone")
	require.NoError(t, err)
	assert.False(t, found, "the expired token is still held")
	_, found, err = table.byHash("kept")
	require.NoError(t, err)
	assert.True(t, found, "the live token was dropped")

	reopened, took, err := OpenTokenTable(db, record)
	require.NoError(t, err)
	assert.Equal(t, 1, took.Held, "the table still holds the expired token")
	_, found, _ = reopened.byHash("gone")
	assert.False(t, found)
}

// "this kind of lasting never ending administration is causing lots of chaos and distress"
func TestAKeySaidYesToLastsUntilItIsRevoked(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	record := &countingTokens{}
	table, _, err := OpenTokenTable(db, record)
	require.NoError(t, err)

	soon, over := time.Now().Add(72*time.Hour), time.Now().Add(-time.Hour)
	issue := func(hash, did string, until time.Time) string {
		one := aToken(hash, did)
		one.DID, one.ClientDID, one.ExpiresAt = did, did, &until
		id, err := table.Issue(one)
		require.NoError(t, err)
		return id
	}
	issue(signedOnly("did:key:zK"), "did:key:zK", soon)
	issue(signedOnly("did:key:zOver"), "did:key:zOver", over)
	issue("a-bearer", "did:key:zBearer", soon)
	taken := issue(signedOnly("did:key:zTaken"), "did:key:zTaken", soon)
	require.NoError(t, table.Revoke(taken))

	lasting, err := table.KeysLast(time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, 1, lasting)

	reopened, _, err := OpenTokenTable(db, record)
	require.NoError(t, err)
	next := time.Now().Add(365 * 24 * time.Hour).UTC().UnixMilli()
	usable := func(hash string) bool {
		held, found, err := reopened.byHash(hash)
		require.NoError(t, err)
		require.True(t, found)
		return held.Usable(next)
	}
	assert.True(t, usable(signedOnly("did:key:zK")), "a yes ran out by itself")
	assert.False(t, usable(signedOnly("did:key:zOver")))
	assert.False(t, usable("a-bearer"))
	assert.False(t, usable(signedOnly("did:key:zTaken")), "a revoked key is let in again")

	lasting, err = reopened.KeysLast(time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	assert.Zero(t, lasting, "what lasts already is written again")
}
