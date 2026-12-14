package grpc

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/internal/named"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"go.uber.org/zap/zaptest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// startATSStoreServer starts an ATSStoreService gRPC server for testing
func startATSStoreServer(t *testing.T, store ats.AttestationStore, authToken string) (string, func()) {
	t.Helper()
	logger := zaptest.NewLogger(t).Sugar()
	server := services.NewATSStoreServer(store, authToken, "did:key:znode", logger)

	listener, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)

	grpcServer := grpc.NewServer(grpc.MaxRecvMsgSize(atsStoreCallMost))
	protocol.RegisterATSStoreServiceServer(grpcServer, server)

	go func() {
		grpcServer.Serve(listener)
	}()

	time.Sleep(50 * time.Millisecond)

	cleanup := func() {
		grpcServer.Stop()
		listener.Close()
	}

	return listener.Addr().String(), cleanup
}

func TestRemoteATSStore_CreateAttestation(t *testing.T) {
	store, _ := qntxtest.CreateTestStore(t)
	logger := zaptest.NewLogger(t).Sugar()

	authToken := "test-token"
	addr, cleanup := startATSStoreServer(t, store, authToken)
	defer cleanup()

	ctx := context.Background()
	client, err := NewRemoteATSStore(ctx, addr, authToken, logger)
	require.NoError(t, err)
	defer client.Close()

	// Create an attestation
	attestation := &types.As{
		ID:         "test-id-123",
		Subjects:   []string{"alice"},
		Predicates: []string{"knows"},
		Contexts:   []string{"TEST"},
		Actors:     []string{"test@user"},
		Timestamp:  time.Now(),
		Source:     "test",
		Attributes: map[string]any{"key": "value"},
		CreatedAt:  time.Now(),
	}

	err = client.CreateAttestation(attestation)
	require.NoError(t, err)

	// Verify it exists
	exists := client.AttestationExists("test-id-123")
	assert.True(t, exists)
}

// "nil is nil": a plugin's command names the version it is stamped with, its
// own or the registry's; one naming neither is not sent.
func TestRemoteATSStore_ACommandNamesItsVersion(t *testing.T) {
	store, _ := qntxtest.CreateTestStore(t)
	addr, cleanup := startATSStoreServer(t, store, "test-token")
	defer cleanup()
	client, err := NewRemoteATSStore(context.Background(), addr, "test-token", zaptest.NewLogger(t).Sugar())
	require.NoError(t, err)
	defer client.Close()

	version, err := named.TextOf("version", "1.2.3")
	require.NoError(t, err)
	as, err := client.GenerateAndCreateAttestation(context.Background(), &types.AsCommand{
		Subjects: []string{"alice"}, By: types.ActorsNamed{Actors: named.ItemOf("test@user")}, When: types.Now{}, Source: "test",
		SourceVersion: types.VersionNamed{Version: version},
	})
	require.NoError(t, err)
	assert.Equal(t, "1.2.3", as.Attributes["source_version"])

	_, err = client.GenerateAndCreateAttestation(context.Background(), &types.AsCommand{
		Subjects: []string{"alice"}, By: types.ActorsNamed{Actors: named.ItemOf("test@user")}, When: types.Now{}, Source: "test",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "names no version")
}

func TestATSStoreServer_GenerateAndCreate_NilCommand(t *testing.T) {
	store, _ := qntxtest.CreateTestStore(t)

	authToken := "test-token"
	addr, cleanup := startATSStoreServer(t, store, authToken)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer conn.Close()

	client := protocol.NewATSStoreServiceClient(conn)

	// Send request with nil command — must return error, not panic/hang
	resp, err := client.GenerateAndCreateAttestation(ctx, &protocol.GenerateAttestationRequest{
		AuthToken: authToken,
		Command:   nil,
	})
	require.NoError(t, err, "RPC should not return transport error")
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Error, "source of the command")
}

func TestATSStoreServer_GenerateAndCreate_ValidCommand(t *testing.T) {
	store, _ := qntxtest.CreateTestStore(t)

	authToken := "test-token"
	addr, cleanup := startATSStoreServer(t, store, authToken)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer conn.Close()

	client := protocol.NewATSStoreServiceClient(conn)

	resp, err := client.GenerateAndCreateAttestation(ctx, &protocol.GenerateAttestationRequest{
		AuthToken: authToken,
		Command: &protocol.AttestationCommand{
			Subjects:   []string{"test-subject"},
			Predicates: []string{"test-predicate"},
			Contexts:   []string{"test-context"},
			By:         &protocol.AttestationCommand_ActorsNamed{ActorsNamed: &protocol.ActorNames{Names: []string{"test-actor"}}},
			When:       &protocol.AttestationCommand_Now{Now: true},
			Source:     "test",
			Version:    &protocol.AttestationCommand_SourceVersion{SourceVersion: "1.0.0"},
		},
	})
	require.NoError(t, err, "RPC should not return transport error")
	require.True(t, resp.Success, "expected success, got error: %s", resp.Error)
	require.NotNil(t, resp.Attestation)
	assert.NotEmpty(t, resp.Attestation.Id)
}

func TestRemoteATSStore_CreateAttestation_InvalidToken(t *testing.T) {
	store, _ := qntxtest.CreateTestStore(t)
	logger := zaptest.NewLogger(t).Sugar()

	authToken := "correct-token"
	addr, cleanup := startATSStoreServer(t, store, authToken)
	defer cleanup()

	ctx := context.Background()
	client, err := NewRemoteATSStore(ctx, addr, "wrong-token", logger)
	require.NoError(t, err)
	defer client.Close()

	attestation := &types.As{
		ID:         "test-id-456",
		Subjects:   []string{"bob"},
		Predicates: []string{"likes"},
		Contexts:   []string{"TEST"},
		Actors:     []string{"test@user"},
		Timestamp:  time.Now(),
		Source:     "test",
		CreatedAt:  time.Now(),
	}

	err = client.CreateAttestation(attestation)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid authentication token")
}

// 「[Opus 5.5] A plugin sends many commands in one call; the node names and writes each, and」
// 「[Opus 5.5] says how many it wrote. A wrong token writes none.」
func TestRemoteATSStore_BatchGenerateAndCreateAttestations(t *testing.T) {
	store, _ := qntxtest.CreateTestStore(t)
	logger := zaptest.NewLogger(t).Sugar()
	addr, cleanup := startATSStoreServer(t, store, "test-token")
	defer cleanup()
	ctx := context.Background()

	version, err := named.TextOf("version", "0.1.0")
	require.NoError(t, err)
	var cmds []*types.AsCommand
	for _, row := range []string{"1", "2", "3"} {
		cmds = append(cmds, &types.AsCommand{
			Subjects:      []string{"linkedin:Connections.csv"},
			Predicates:    []string{"linkedin:row"},
			Contexts:      []string{"linkedin:export:pond"},
			Attributes:    map[string]any{"row": row},
			When:          types.Now{},
			By:            types.ByNode{},
			Source:        "ix-linkedin",
			SourceVersion: types.VersionNamed{Version: version},
		})
	}

	wrong, err := NewRemoteATSStore(ctx, addr, "wrong-token", logger)
	require.NoError(t, err)
	defer wrong.Close()
	created, err := wrong.BatchGenerateAndCreateAttestations(ctx, cmds)
	require.Error(t, err)
	assert.Equal(t, 0, created)

	client, err := NewRemoteATSStore(ctx, addr, "test-token", logger)
	require.NoError(t, err)
	defer client.Close()
	created, err = client.BatchGenerateAndCreateAttestations(ctx, cmds)
	require.NoError(t, err)
	assert.Equal(t, 3, created)

	held, err := client.GetAttestations(ats.AttestationFilter{Predicates: []string{"linkedin:row"}, TimeStart: types.Unbounded(), TimeEnd: types.Unbounded()})
	require.NoError(t, err)
	require.Len(t, held, 3)
	rows := map[any]bool{}
	for _, as := range held {
		assert.NotEmpty(t, as.ID)
		rows[as.Attributes["row"]] = true
	}
	assert.Equal(t, map[any]bool{"1": true, "2": true, "3": true}, rows)

	created, err = client.BatchGenerateAndCreateAttestations(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, 0, created)
}

// 「[Opus 5.5] A batch larger than one call to the node holds is sent as several calls, each taken in whole.」
func TestRemoteATSStore_ABatchOverOneCallIsSentAsSeveral(t *testing.T) {
	store, _ := qntxtest.CreateTestStore(t)
	logger := zaptest.NewLogger(t).Sugar()
	addr, cleanup := startATSStoreServer(t, store, "test-token")
	defer cleanup()
	ctx := context.Background()

	version, err := named.TextOf("version", "0.1.0")
	require.NoError(t, err)
	row := func(n string, raw int) *types.AsCommand {
		return &types.AsCommand{
			Subjects:      []string{"linkedin:messages.csv"},
			Predicates:    []string{"linkedin:row"},
			Contexts:      []string{"linkedin:export:pond"},
			Attributes:    map[string]any{"row": n, "raw": strings.Repeat("a", raw)},
			When:          types.Now{},
			By:            types.ByNode{},
			Source:        "ix-linkedin",
			SourceVersion: types.VersionNamed{Version: version},
		}
	}

	client, err := NewRemoteATSStore(ctx, addr, "test-token", logger)
	require.NoError(t, err)
	defer client.Close()

	var cmds []*types.AsCommand
	for _, n := range []string{"1", "2", "3", "4", "5", "6"} {
		cmds = append(cmds, row(n, 1<<20))
	}
	created, err := client.BatchGenerateAndCreateAttestations(ctx, cmds)
	require.NoError(t, err)
	assert.Equal(t, 6, created)

	created, err = client.BatchGenerateAndCreateAttestations(ctx, []*types.AsCommand{row("7", 1), row("8", atsStoreCallMost)})
	require.Error(t, err)
	assert.Equal(t, 0, created)

	held, err := store.GetAttestations(ats.AttestationFilter{Predicates: []string{"linkedin:row"}, TimeStart: types.Unbounded(), TimeEnd: types.Unbounded()})
	require.NoError(t, err)
	rows := map[any]bool{}
	for _, as := range held {
		rows[as.Attributes["row"]] = true
	}
	assert.Equal(t, map[any]bool{"1": true, "2": true, "3": true, "4": true, "5": true, "6": true}, rows)

	// 「[Opus 5.5] What was written in several calls is read back in one answer, over 4 MiB.」
	read, err := client.GetAttestations(ats.AttestationFilter{Predicates: []string{"linkedin:row"}, TimeStart: types.Unbounded(), TimeEnd: types.Unbounded()})
	require.NoError(t, err)
	assert.Len(t, read, 6)
}
