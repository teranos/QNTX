//go:build cgo && rustetcd

package server

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/server/auth"
)

// "More PERF please. biggest PERF opportunities"

// seedPrefix makes prefix hold whole, in the etcd at endpoint.
func seedPrefix(t *testing.T, endpoint, prefix string, whole map[string][]byte) {
	t.Helper()
	keys, err := etcdcgo.OpenKeys(endpoint, prefix)
	require.NoError(t, err)
	defer keys.Close()
	require.NoError(t, keys.Set(whole, etcdcgo.UntilTakenOut))
}

// Whose a session's key is costs the keys it names: what else /keys/ and
// /admitted/ hold is not read. On q every request a session signed read both
// whole, and a request took five seconds.
func TestWhoseAKeyIsReadsTheKeysItNamesAndNotTheirPrefix(t *testing.T) {
	endpoint := os.Getenv("QNTX_ETCD_ENDPOINT")
	require.NotEmpty(t, endpoint, "QNTX_ETCD_ENDPOINT names no etcd; run under scripts/with-etcd.sh")
	t.Setenv("HOME", t.TempDir())
	appcfg.Reset()
	t.Cleanup(appcfg.Reset)

	run := fmt.Sprintf("%d_%d", os.Getpid(), time.Now().UnixNano())
	keysAt, admittedAt := "/keys_"+run+"/", "/admitted_"+run+"/"
	keys := map[string][]byte{"did:key:z6Mkperson": []byte(`{"person":"github:1"}`)}
	admitted := map[string][]byte{
		"did:key:z6Mksession":   []byte(`{"by":"did:key:z6Mkperson"}`),
		"did:key:z6Mkelsewhere": []byte(`{"by":"did:key:z6Mknobodyknows"}`),
	}
	for i := range 2000 {
		keys[fmt.Sprintf("did:key:z6Mkother%d", i)] = []byte(`{"person":"github:2"}`)
		admitted[fmt.Sprintf("did:key:z6Mkothersession%d", i)] = []byte(fmt.Sprintf(`{"by":"did:key:z6Mkother%d"}`, i))
	}
	seedPrefix(t, endpoint, keysAt, keys)
	seedPrefix(t, endpoint, admittedAt, admitted)

	keysHeld := &etcdPrefix{endpoint: endpoint, prefix: keysAt}
	says := layeSaysFrom(keysHeld, &etcdPrefix{endpoint: endpoint, prefix: admittedAt})

	// A key laye holds nothing of is nobody's; asking opens both prefixes.
	_, found, err := says("did:key:z6Mknobody")
	require.NoError(t, err)
	assert.False(t, found, "a key laye holds nothing of was somebody's")

	// 「[Opus 5.6] A session's key let in by a key nobody is known of is no stranger, and is told apart from one.」
	_, found, err = says("did:key:z6Mkelsewhere")
	require.ErrorIs(t, err, auth.ErrLetInByNobody)
	assert.False(t, found)

	asked := time.Now()
	person, found, err := says("did:key:z6Mksession")
	took := time.Since(asked)
	require.NoError(t, err)
	require.True(t, found, "a session's key a person's key admitted was nobody's")
	assert.Equal(t, "github:1", person)

	person, found, err = says("did:key:z6Mkperson")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "github:1", person)

	// The whole of /keys/, as each such request read it twice before.
	asked = time.Now()
	held, err := keysHeld.held()
	whole := time.Since(asked)
	require.NoError(t, err)
	require.Len(t, held, 2001)
	t.Logf("whose a session's key is: %s; the whole of /keys/ (%d keys): %s", took, len(held), whole)
	assert.Less(t, took*10, whole, "whose a key is took %s, and reading every key under /keys/ %s", took, whole)
}
