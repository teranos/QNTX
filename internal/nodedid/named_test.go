package nodedid

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/access"
	qntxtest "github.com/teranos/QNTX/internal/testing"
)

// 「[Opus 5.5] held is an identity store that keeps what it is given in memory.」
type held struct{ id *Identity }

func (h *held) Load() (*Identity, error) {
	if h.id == nil {
		return nil, ErrNoIdentity
	}
	copied := *h.id
	return &copied, nil
}

func (h *held) Save(id *Identity) error {
	copied := *id
	h.id = &copied
	return nil
}

// 「[Opus 5.5] The three starts ADR-026 and ADR-061 say: a new node, a node made before」
// 「[Opus 5.5] names were kept, and a node whose am.toml names it otherwise. One process」
// 「[Opus 5.5] names its default once, so each start is told apart by what it keeps.」
func TestANodeIsNamedOnceAndSoIsItsDefault(t *testing.T) {
	t.Run("a new node names its default after itself", func(t *testing.T) {
		store := &held{}
		id, err := Named(store, "T")
		require.NoError(t, err)
		require.Equal(t, "T", store.id.Name)
		require.Equal(t, "default-t", store.id.DefaultNamespace)
		require.Equal(t, "default-t", id.DefaultNamespace)
		require.Equal(t, "default-t", access.NamespaceDefault())

		again, err := Named(store, "T")
		require.NoError(t, err)
		require.Equal(t, id.DID, again.DID)
	})

	t.Run("a node made before keeps the name its default was given", func(t *testing.T) {
		made, err := generate()
		require.NoError(t, err)
		store := &held{id: made}
		_, err = Named(store, "K")
		// 「[Opus 5.5] This process named its default default-t above, and a default is」
		// 「[Opus 5.5] named once: what K keeps is what is asked of here.」
		require.Error(t, err)
		require.Equal(t, "K", store.id.Name)
		require.Equal(t, access.NamespaceDefaultOfOld, store.id.DefaultNamespace)
	})

	t.Run("a node named once does not start under another name", func(t *testing.T) {
		store := &held{id: &Identity{DID: "did:key:zT", Name: "T", DefaultNamespace: "default-t"}}
		_, err := Named(store, "R")
		require.ErrorContains(t, err, `this node was named "T", and am.toml names it "R"`)
		require.Equal(t, "T", store.id.Name)
	})

	t.Run("a node named nothing does not start", func(t *testing.T) {
		_, err := Named(&held{}, "")
		require.Error(t, err)
	})
}

// 「[Opus 5.5] What a sqlite node keeps of its names comes back as it was written, and a」
// 「[Opus 5.5] row made before names were kept is given them without its key changing.」
func TestTheSqliteStoreKeepsTheNames(t *testing.T) {
	db := qntxtest.CreateTestDB(t)
	store := StoreOf(db)

	made, err := generate()
	require.NoError(t, err)
	require.NoError(t, store.Save(made))

	loaded, err := store.Load()
	require.NoError(t, err)
	require.Empty(t, loaded.Name)
	require.Empty(t, loaded.DefaultNamespace)

	loaded.Name, loaded.DefaultNamespace = "K", access.NamespaceDefaultOfOld
	require.NoError(t, store.Save(loaded))

	again, err := store.Load()
	require.NoError(t, err)
	require.Equal(t, made.DID, again.DID)
	require.Equal(t, made.PrivateKey, again.PrivateKey)
	require.Equal(t, "K", again.Name)
	require.Equal(t, access.NamespaceDefaultOfOld, again.DefaultNamespace)
}
