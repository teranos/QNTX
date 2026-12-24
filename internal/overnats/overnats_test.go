package overnats

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/micro"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/access"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func aKey(seed byte) (string, ed25519.PrivateKey) {
	key := ed25519.NewKeyFromSeed(append(make([]byte, ed25519.SeedSize-1), seed))
	return access.EncodeDIDKey(key.Public().(ed25519.PublicKey)), key
}

// 「[Opus 5.6] onNATS is a NATS server that lets in these keys alone, and where it is.」
func onNATS(t *testing.T, keys ...ed25519.PrivateKey) string {
	t.Helper()
	server, err := natsserver.NewServer(lettingIn(t, keys...))
	require.NoError(t, err)
	go server.Start()
	t.Cleanup(server.Shutdown)
	require.True(t, server.ReadyForConnections(5*time.Second))
	return server.ClientURL()
}

func lettingIn(t *testing.T, keys ...ed25519.PrivateKey) *natsserver.Options {
	t.Helper()
	opts := &natsserver.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true}
	for _, key := range keys {
		named, err := nkeys.Encode(nkeys.PrefixByteUser, key.Public().(ed25519.PublicKey))
		require.NoError(t, err)
		// 「[Opus 5.6] As the nats.conf of k lets its node in.」
		opts.Nkeys = append(opts.Nkeys, &natsserver.NkeyUser{Nkey: string(named), Permissions: &natsserver.Permissions{
			Publish:   &natsserver.SubjectPermission{Allow: []string{"qntx.>"}},
			Subscribe: &natsserver.SubjectPermission{Allow: []string{"qntx.>", "$SRV.>"}},
			Response:  &natsserver.ResponsePermission{MaxMsgs: 1, Expires: time.Minute},
		}})
	}
	opts.Users = []*natsserver.User{{Username: "tool", Password: "tool"}}
	return opts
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
	require.NoError(t, k.Serve("v0.57.0-12-gabc", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	require.NoError(t, k.Serve("v0.57.0-12-gabc", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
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

// 「[Opus 5.6] An answer written part by part stops being sent once its asker left, and whoever writes it」
// 「[Opus 5.6] is told, so a long read is not made to its end for nobody.」
func TestAnAnswerIsSentNoFurtherOnceItsAskerLeft(t *testing.T) {
	qDID, qKey := aKey(1)
	kDID, kKey := aKey(2)
	url := onNATS(t, qKey, kKey)
	q, k := linked(t, url, qDID, qKey), linked(t, url, kDID, kKey)
	begun, told := make(chan struct{}), make(chan error, 1)
	require.NoError(t, k.Serve("v0.57.0-12-gabc", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		part := make([]byte, partBytes)
		_, _ = w.Write(part)
		close(begun)
		<-r.Context().Done()
		_, err := w.Write(part)
		told <- err
	})))
	require.NoError(t, k.conn.FlushTimeout(5*time.Second))
	ctx, leave := context.WithCancel(context.Background())
	go func() { <-begun; leave() }()
	_, err := q.Ask(ctx, kDID, "/api/transcripts", "Signed by q", 64<<20)
	require.Error(t, err)
	select {
	case err := <-told:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("whoever wrote the answer was never told its asker left")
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

// 「[Opus 5.6] A password in the address is refused, and is not in what is said of it.」
func TestAnAddressWithAPasswordIsRefusedWithoutSayingIt(t *testing.T) {
	did, key := aKey(1)
	for _, url := range []string{"nats://heron:pondwater@127.0.0.1:4222", "nats://pondwater@127.0.0.1:4222"} {
		_, err := Open(url, did, key, zap.NewNop().Sugar())
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "pondwater")
	}
}

// 「[Opus 5.6] A node its NATS does not let in says why, once, and is on it as soon as it is let in.」
func TestANodeNATSTurnsAwaySaysSoOnceAndGoesOnTrying(t *testing.T) {
	_, known := aKey(1)
	did, key := aKey(2)
	server, err := natsserver.NewServer(lettingIn(t, known))
	require.NoError(t, err)
	go server.Start()
	t.Cleanup(server.Shutdown)
	require.True(t, server.ReadyForConnections(5*time.Second))

	heard, said := observer.New(zap.InfoLevel)
	link, err := Open(server.ClientURL(), did, key, zap.New(heard).Sugar())
	require.NoError(t, err, "a node starts without its NATS")
	t.Cleanup(link.Close)
	away := func() []observer.LoggedEntry {
		return said.FilterMessage("The node is not on NATS, and goes on trying").All()
	}
	require.Eventually(t, func() bool { return len(away()) == 1 }, 10*time.Second, 20*time.Millisecond)
	assert.Contains(t, fmt.Sprint(away()[0].ContextMap()["error"]), "Authorization Violation")

	// 「[Opus 5.6] More tries than nats.go gives a refused key by itself.」
	require.Eventually(t, func() bool {
		seen, err := server.Varz(nil)
		return err == nil && seen.TotalConnections >= 4
	}, 30*time.Second, 50*time.Millisecond)
	assert.Len(t, away(), 1, "the same refusal is said once")

	now := lettingIn(t, known, key)
	now.Port = server.Addr().(*net.TCPAddr).Port
	require.NoError(t, server.ReloadOptions(now))
	require.Eventually(t, link.conn.IsConnected, 30*time.Second, 50*time.Millisecond, "a node let in later is on NATS without starting again")
}

// 「[Opus 5.6] A node that leaves stops what takes too long before its stores close.」
func TestANodeThatLeavesStopsWhatTakesTooLong(t *testing.T) {
	within := closeWithin
	closeWithin = 100 * time.Millisecond
	t.Cleanup(func() { closeWithin = within })
	qDID, qKey := aKey(1)
	kDID, kKey := aKey(2)
	url := onNATS(t, qKey, kKey)
	q, k := linked(t, url, qDID, qKey), linked(t, url, kDID, kKey)
	reading, stopped := make(chan struct{}), make(chan struct{})
	require.NoError(t, k.Serve("dev", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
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

// "i just want to be a compliant NATS consumer"
//
// 「[Opus 5.6] As a service of NATS leaves: what it was asked before is answered whole.」
func TestANodeThatLeavesAnswersWhatItWasAsked(t *testing.T) {
	qDID, qKey := aKey(1)
	kDID, kKey := aKey(2)
	url := onNATS(t, qKey, kKey)
	q, k := linked(t, url, qDID, qKey), linked(t, url, kDID, kKey)
	reading, on := make(chan struct{}), make(chan struct{})
	require.NoError(t, k.Serve("", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(reading)
		<-on
		_, _ = w.Write([]byte("whole"))
	})))
	require.NoError(t, k.conn.FlushTimeout(5*time.Second))
	ctx, leave := context.WithTimeout(context.Background(), time.Minute)
	defer leave()
	type asked struct {
		got Answer
		err error
	}
	came := make(chan asked, 1)
	go func() {
		got, err := q.Ask(ctx, kDID, "/", "Signed by q", 1<<20)
		came <- asked{got, err}
	}()
	<-reading
	left := make(chan struct{})
	go func() { k.Close(); close(left) }()
	time.Sleep(50 * time.Millisecond)
	close(on)
	answer := <-came
	require.NoError(t, answer.err)
	assert.Equal(t, "whole", string(answer.got.Body))
	<-left
	_, err := q.Ask(ctx, kDID, "/", "Signed by q", 1<<20)
	require.ErrorIs(t, err, ErrNowhere, "a node that left is asked another way")
}

// 「[Opus 5.6] Whatever a node was built from, NATS takes its version, and the node starts.」
func TestEveryBuildHasAVersionNATSTakes(t *testing.T) {
	for built, said := range map[string]string{
		"v0.57.0": "0.57.0", "v0.57.0-2107-g75b96c0cb": "0.57.0-2107-g75b96c0cb",
		"v1.2.3-rc_1": "1.2.3-rc-1", "v1.2.3-01": "1.2.3-build-01", "v1.2.3-": "1.2.3-build-", "dev": "0.0.0-build-dev", "": "0.0.0-build-", "0123456": "0.0.0-build-0123456", "75b96c0+dirty": "0.0.0-build-75b96c0-dirty", "v01.2.3": "0.0.0-build-01-2-3",
	} {
		assert.Equal(t, said, semver(built))
		_, kKey := aKey(2)
		kDID, _ := aKey(2)
		k := linked(t, onNATS(t, kKey), kDID, kKey)
		require.NoError(t, k.Serve(built, http.NotFoundHandler()), built)
	}
}

// 「[Opus 5.6] Any tool of NATS finds the node as a service, and reads there what it answered and what」
// 「[Opus 5.6] failed. What it refuses is an error to that tool too, in the headers NATS has for one.」
func TestANodeIsAServiceAnyToolOfNATSReads(t *testing.T) {
	kDID, kKey := aKey(2)
	url := onNATS(t, kKey)
	k := linked(t, url, kDID, kKey)
	require.NoError(t, k.Serve("v0.57.0-12-gabc", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/breaks":
			panic("on purpose")
		case "/refused":
			http.Error(w, "nobody", http.StatusUnauthorized)
		default:
			_, _ = w.Write([]byte("here"))
		}
	})))
	require.NoError(t, k.conn.FlushTimeout(5*time.Second))
	tool, err := nats.Connect(url, nats.UserInfo("tool", "tool"))
	require.NoError(t, err)
	t.Cleanup(tool.Close)

	var said micro.Info
	found, err := tool.Request("$SRV.INFO.qntx", nil, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(found.Data, &said))
	assert.Equal(t, "0.57.0-12-gabc", said.Version)
	assert.Equal(t, kDID, said.Metadata["did"])
	require.Len(t, said.Endpoints, 1)

	codes := map[string]string{"/": "", "/refused": "401", "/breaks": "500"}
	for path, code := range codes {
		// 「[Opus 5.6] A node's answers go under qntx alone, which is all its NATS lets it say.」
		reply := answered + "tool"
		sub, err := tool.SubscribeSync(reply)
		require.NoError(t, err)
		require.NoError(t, tool.PublishMsg(&nats.Msg{Subject: said.Endpoints[0].Subject, Reply: reply, Header: nats.Header{pathHeader: {path}}}))
		answer, err := sub.NextMsg(5 * time.Second)
		require.NoError(t, err, path)
		assert.Equal(t, code, answer.Header.Get(micro.ErrorCodeHeader), path)
		assert.Equal(t, code != "", answer.Header.Get(micro.ErrorHeader) != "", path)
		require.NoError(t, sub.Unsubscribe())
	}

	// 「[Opus 5.6] NATS counts a request once the node took it, and the node once it answered it.」
	var own Stats
	require.Eventually(t, func() bool {
		found, err := tool.Request("$SRV.STATS.qntx", nil, 5*time.Second)
		if err != nil {
			return false
		}
		var counted micro.Stats
		if json.Unmarshal(found.Data, &counted) != nil || len(counted.Endpoints) != 1 {
			return false
		}
		return json.Unmarshal(counted.Endpoints[0].Data, &own) == nil &&
			counted.Endpoints[0].NumRequests == len(codes) && own.Ended == len(codes)
	}, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, 1, own.Errors, "a refusal is no error of the node, and one that broke is")
	assert.Zero(t, own.Now)
	assert.Positive(t, own.Took)
}

// 「[Opus 5.6] No more than partsAhead go before the asker says it has them, so a long answer never lies」
// 「[Opus 5.6] waiting in the connection others are on.」
func TestALongAnswerWaitsForItsAsker(t *testing.T) {
	kDID, kKey := aKey(2)
	url := onNATS(t, kKey)
	k := linked(t, url, kDID, kKey)
	require.NoError(t, k.Serve("dev", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, 3*partsAhead*partBytes))
	})))
	require.NoError(t, k.conn.FlushTimeout(5*time.Second))
	tool, err := nats.Connect(url, nats.UserInfo("tool", "tool"))
	require.NoError(t, err)
	t.Cleanup(tool.Close)
	sub, err := tool.SubscribeSync(answered + "tool")
	require.NoError(t, err)
	require.NoError(t, tool.PublishMsg(&nats.Msg{Subject: asked + keyOf(kDID), Reply: answered + "tool", Header: nats.Header{pathHeader: {"/"}}}))
	var part *nats.Msg
	for range partsAhead {
		part, err = sub.NextMsg(5 * time.Second)
		require.NoError(t, err)
	}
	require.NotEmpty(t, part.Reply, "it does not ask whether to go on")
	_, err = sub.NextMsg(200 * time.Millisecond)
	require.ErrorIs(t, err, nats.ErrTimeout, "it went on unasked")
	require.NoError(t, part.Respond(nil))
	_, err = sub.NextMsg(5 * time.Second)
	require.NoError(t, err)
}

// 「[Opus 5.6] An asker that is gone in the middle of a long answer holds no place in the node: its」
// 「[Opus 5.6] answer ends, and is an error the node counts.」
func TestAnAskerThatIsGoneHoldsNoPlace(t *testing.T) {
	within := goOnWithin
	goOnWithin = 100 * time.Millisecond
	t.Cleanup(func() { goOnWithin = within })
	kDID, kKey := aKey(2)
	url := onNATS(t, kKey)
	k := linked(t, url, kDID, kKey)
	require.NoError(t, k.Serve("dev", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, 3*partsAhead*partBytes))
	})))
	require.NoError(t, k.conn.FlushTimeout(5*time.Second))
	tool, err := nats.Connect(url, nats.UserInfo("tool", "tool"))
	require.NoError(t, err)
	t.Cleanup(tool.Close)
	sub, err := tool.SubscribeSync(answered + "tool")
	require.NoError(t, err)
	require.NoError(t, tool.PublishMsg(&nats.Msg{Subject: asked + keyOf(kDID), Reply: answered + "tool", Header: nats.Header{pathHeader: {"/"}}}))
	_, err = sub.NextMsg(5 * time.Second)
	require.NoError(t, err)
	require.Eventually(t, func() bool { said := k.Stats(); return said.Ended == 1 && said.Now == 0 && said.Errors == 1 }, 5*time.Second, 5*time.Millisecond)
}

// 「[Opus 5.6] Who asks and who answers are one trace.」
func TestATraceGoesOnAtTheNodeAsked(t *testing.T) {
	before := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(before) })
	qDID, qKey := aKey(1)
	kDID, kKey := aKey(2)
	url := onNATS(t, qKey, kKey)
	q, k := linked(t, url, qDID, qKey), linked(t, url, kDID, kKey)
	heard := make(chan trace.SpanContext, 1)
	require.NoError(t, k.Serve("dev", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		heard <- trace.SpanContextFromContext(otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header)))
	})))
	require.NoError(t, k.conn.FlushTimeout(5*time.Second))
	asking := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}, TraceFlags: trace.FlagsSampled})
	ctx, done := context.WithTimeout(trace.ContextWithSpanContext(context.Background(), asking), 20*time.Second)
	defer done()
	_, err := q.Ask(ctx, kDID, "/", "Signed by q", 1<<20)
	require.NoError(t, err)
	got := <-heard
	assert.Equal(t, asking.TraceID(), got.TraceID())
	assert.Equal(t, asking.SpanID(), got.SpanID())
}
