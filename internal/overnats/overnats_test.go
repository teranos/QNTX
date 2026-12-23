package overnats

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"net/http"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/teranos/QNTX/internal/access"
)

func aKey(seed byte) (string, ed25519.PrivateKey) {
	key := ed25519.NewKeyFromSeed(append(make([]byte, ed25519.SeedSize-1), seed))
	return access.EncodeDIDKey(key.Public().(ed25519.PublicKey)), key
}

// 「[Opus 5.6] onNATS is a NATS server that lets in these keys alone, and where it is.」
func onNATS(t *testing.T, keys ...ed25519.PrivateKey) string {
	t.Helper()
	opts := &natsserver.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true}
	for _, key := range keys {
		named, err := nkeys.Encode(nkeys.PrefixByteUser, key.Public().(ed25519.PublicKey))
		require.NoError(t, err)
		// 「[Opus 5.6] As the nats.conf of k lets its node in.」
		under := &natsserver.SubjectPermission{Allow: []string{"qntx.>"}}
		opts.Nkeys = append(opts.Nkeys, &natsserver.NkeyUser{Nkey: string(named),
			Permissions: &natsserver.Permissions{Publish: under, Subscribe: under}})
	}
	server, err := natsserver.NewServer(opts)
	require.NoError(t, err)
	go server.Start()
	t.Cleanup(server.Shutdown)
	require.True(t, server.ReadyForConnections(5*time.Second))
	return server.ClientURL()
}

func linked(t *testing.T, url, did string, key ed25519.PrivateKey) *Link {
	t.Helper()
	link, err := Open(url, did, key, zap.NewNop().Sugar())
	require.NoError(t, err)
	t.Cleanup(link.Close)
	require.NoError(t, link.conn.FlushTimeout(5*time.Second), "the node was not let in with its own key")
	return link
}

// "everything QNTX does that NATS could do instead"
//
// "should be done by NATS, and not QNTX"
//
// 「[Opus 5.6] A node asked over NATS answers what it answers over HTTP: the status, and the whole of a」
// 「[Opus 5.6] body no one message holds. What was signed arrives as it was signed.」
func TestANodeIsAskedOverNATS(t *testing.T) {
	qDID, qKey := aKey(1)
	kDID, kKey := aKey(2)
	url := onNATS(t, qKey, kKey)
	q, k := linked(t, url, qDID, qKey), linked(t, url, kDID, kKey)

	large := bytes.Repeat([]byte("a note, "), 400_000)
	require.NoError(t, k.Serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Signed by q" {
			http.Error(w, "nobody", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/large":
			_, _ = w.Write(large)
		case "/nothing":
			w.WriteHeader(http.StatusNoContent)
		case "/breaks":
			panic("on purpose")
		case "/breaks-late":
			_, _ = w.Write(large)
			panic("on purpose")
		default:
			_, _ = w.Write([]byte(r.URL.Query().Get("path")))
		}
	})))
	require.NoError(t, k.conn.FlushTimeout(5*time.Second))
	ctx, done := context.WithTimeout(context.Background(), 20*time.Second)
	defer done()

	got, err := q.Ask(ctx, kDID, "/api/vault/note?path=Choices%20notebook", "Signed by q", 1<<20)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, got.Status)
	assert.Equal(t, "Choices notebook", string(got.Body))

	got, err = q.Ask(ctx, kDID, "/large", "Signed by q", 1<<30)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(large, got.Body), "%d bytes came of %d", len(got.Body), len(large))

	got, err = q.Ask(ctx, kDID, "/large", "Signed by q", 10)
	require.NoError(t, err)
	assert.Len(t, got.Body, 11, "an answer past the most is told by one byte more")

	for path, status := range map[string]int{"/nothing": http.StatusNoContent, "/breaks": http.StatusInternalServerError} {
		got, err = q.Ask(ctx, kDID, path, "Signed by q", 1<<20)
		require.NoError(t, err, path)
		assert.Equal(t, status, got.Status, path)
	}
	_, err = q.Ask(ctx, kDID, "/breaks-late", "Signed by q", 1<<30)
	require.ErrorContains(t, err, "it broke as it was answered", "half an answer reads as a whole one")
	// 「[Opus 5.6] A path that is no path, with nowhere to answer it, leaves the node answering.」
	require.NoError(t, q.conn.PublishMsg(&nats.Msg{Subject: asked + keyOf(kDID), Header: nats.Header{pathHeader: {"%zz"}}}))
	got, err = q.Ask(ctx, kDID, "%zz", "Signed by q", 1<<20)
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, got.Status)

	got, err = q.Ask(ctx, kDID, "/", "forged", 1<<20)
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, got.Status)
}

// 「[Opus 5.6] A node that is not on NATS is said to be nowhere at once, not waited for.」
func TestANodeThatIsNowhereIsSaidSoAtOnce(t *testing.T) {
	qDID, qKey := aKey(1)
	kDID, _ := aKey(2)
	q := linked(t, onNATS(t, qKey), qDID, qKey)
	ctx, done := context.WithTimeout(context.Background(), 20*time.Second)
	defer done()
	began := time.Now()
	_, err := q.Ask(ctx, kDID, "/", "Signed by q", 1<<20)
	require.ErrorIs(t, err, ErrNowhere)
	assert.Less(t, time.Since(began), 5*time.Second)
}

// 「[Opus 5.6] When whoever asked leaves, the node asked stops.」
func TestANodeStopsWhenItsAskerLeft(t *testing.T) {
	qDID, qKey := aKey(1)
	kDID, kKey := aKey(2)
	url := onNATS(t, qKey, kKey)
	q, k := linked(t, url, qDID, qKey), linked(t, url, kDID, kKey)
	reading, stopped := make(chan struct{}), make(chan struct{})
	require.NoError(t, k.Serve(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(reading)
		<-r.Context().Done()
		close(stopped)
	})))
	require.NoError(t, k.conn.FlushTimeout(5*time.Second))
	ctx, leave := context.WithTimeout(context.Background(), time.Minute)
	defer leave()
	go func() { <-reading; leave() }()
	_, err := q.Ask(ctx, kDID, "/", "Signed by q", 1<<20)
	require.ErrorIs(t, err, context.Canceled)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the node asked went on for nobody")
	}
}

// 「[Opus 5.6] With its NATS off, a node says so at once and sends nothing, so HTTP can carry it.」
func TestANodeWhoseNATSIsOffAsksNobody(t *testing.T) {
	qDID, qKey := aKey(1)
	kDID, _ := aKey(2)
	q, err := Open("nats://127.0.0.1:1", qDID, qKey, zap.NewNop().Sugar())
	require.NoError(t, err, "a node starts without its NATS")
	t.Cleanup(q.Close)
	ctx, done := context.WithTimeout(context.Background(), 20*time.Second)
	defer done()
	began := time.Now()
	_, err = q.Ask(ctx, kDID, "/", "Signed by q", 1<<20)
	require.ErrorIs(t, err, ErrNowhere)
	assert.Less(t, time.Since(began), 5*time.Second)
}

// 「[Opus 5.6] A node that leaves stops what it was answering before its stores close.」
func TestANodeThatLeavesStopsAnswering(t *testing.T) {
	qDID, qKey := aKey(1)
	kDID, kKey := aKey(2)
	url := onNATS(t, qKey, kKey)
	q, k := linked(t, url, qDID, qKey), linked(t, url, kDID, kKey)
	reading, stopped := make(chan struct{}), make(chan struct{})
	require.NoError(t, k.Serve(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(reading)
		<-r.Context().Done()
		close(stopped)
	})))
	require.NoError(t, k.conn.FlushTimeout(5*time.Second))
	ctx, leave := context.WithTimeout(context.Background(), time.Minute)
	defer leave()
	go func() { _, _ = q.Ask(ctx, kDID, "/", "Signed by q", 1<<20) }()
	<-reading
	k.Close()
	select {
	case <-stopped:
	default:
		t.Fatal("the node left with an answer still being made")
	}
}
