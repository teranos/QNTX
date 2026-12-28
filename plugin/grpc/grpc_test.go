package grpc

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/teranos/QNTX/ats/types"
	qntxtest "github.com/teranos/QNTX/internal/testing"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/ats"
	pluginpkg "github.com/teranos/QNTX/plugin"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest"
	"go.uber.org/zap/zaptest/observer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// =============================================================================
// Test Fixtures
// =============================================================================

// mockPlugin is a configurable mock for testing
type mockPlugin struct {
	name           string
	initCalled     bool
	shutdownCalled bool
	initError      error
	shutdownError  error
	healthStatus   pluginpkg.HealthStatus
	httpHandlers   map[string]http.HandlerFunc
}

func newMockPlugin() *mockPlugin {
	return newMockPluginWithName("mock")
}

func newMockPluginWithName(name string) *mockPlugin {
	return &mockPlugin{
		name: name,
		healthStatus: pluginpkg.HealthStatus{
			Healthy: true,
			Message: "Mock plugin healthy",
			Details: map[string]any{
				"test": "value",
			},
		},
		httpHandlers: make(map[string]http.HandlerFunc),
	}
}

func (p *mockPlugin) Metadata() pluginpkg.Metadata {
	return pluginpkg.Metadata{
		Name:        p.name,
		Version:     "1.0.0",
		QNTXVersion: ">= 0.1.0",
		Description: "Mock plugin for testing",
		Author:      "Test",
		License:     "MIT",
	}
}

func (p *mockPlugin) Initialize(ctx context.Context, services pluginpkg.ServiceRegistry) error {
	p.initCalled = true
	return p.initError
}

func (p *mockPlugin) Shutdown(ctx context.Context) error {
	p.shutdownCalled = true
	return p.shutdownError
}

func (p *mockPlugin) RegisterHTTP(mux *http.ServeMux) error {
	for path, handler := range p.httpHandlers {
		mux.HandleFunc(path, handler)
	}
	// Default handler - paths are stripped by proxy (e.g., /test not /api/mock/test)
	mux.HandleFunc("/test", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("hello from mock"))
	})
	return nil
}

func (p *mockPlugin) RegisterWebSocket() (map[string]pluginpkg.WebSocketHandler, error) {
	return nil, nil
}

func (p *mockPlugin) Health(ctx context.Context) pluginpkg.HealthStatus {
	return p.healthStatus
}

// mockServiceRegistry for testing. Like the node's, it has a database, which
// is where a plugin's watchers are written.
type mockServiceRegistry struct {
	logger *zap.SugaredLogger
	db     *sql.DB
}

func newMockServices(t *testing.T, logger *zap.SugaredLogger) *mockServiceRegistry {
	return &mockServiceRegistry{logger: logger, db: qntxtest.CreateTestDB(t)}
}

func (m *mockServiceRegistry) Database() *sql.DB                           { return m.db }
func (m *mockServiceRegistry) Logger(domain string) *zap.SugaredLogger     { return m.logger }
func (m *mockServiceRegistry) Config(domain string) pluginpkg.Config       { return &mockConfig{} }
func (m *mockServiceRegistry) ATSStore() ats.AttestationStore              { return nil }
func (m *mockServiceRegistry) Queue() pluginpkg.QueueService               { return nil }
func (m *mockServiceRegistry) Schedule() pluginpkg.ScheduleService         { return nil }
func (m *mockServiceRegistry) FileService() pluginpkg.FileService          { return nil }
func (m *mockServiceRegistry) LLM() pluginpkg.LLMService                   { return nil }
func (m *mockServiceRegistry) VectorSearch() pluginpkg.VectorSearchService { return nil }
func (m *mockServiceRegistry) Search() pluginpkg.SearchService             { return nil }

// notServed is a service a test's node runs without.
var notServed = NotRunning(errors.New("this test runs no such service"))

type mockConfig struct{}

// ServiceEndpoints hands a node running none of the services it boots without.
func (c *mockConfig) ServiceEndpoints() (ServiceEndpoints, error) {
	return ServiceEndpoints{
		LLM: notServed, Embedding: notServed, VectorSearch: notServed,
		Search: notServed, Fetch: notServed, Mail: notServed, GitHub: notServed, Sigil: notServed,
	}, nil
}

func (c *mockConfig) GetString(key string) string        { return "" }
func (c *mockConfig) GetInt(key string) int              { return 0 }
func (c *mockConfig) GetBool(key string) bool            { return false }
func (c *mockConfig) GetStringSlice(key string) []string { return nil }
func (c *mockConfig) Get(key string) any                 { return nil }
func (c *mockConfig) Set(key string, value any)          {}
func (c *mockConfig) GetKeys() []string                  { return []string{} }

// startTestServer starts a gRPC server for testing and returns its address
func startTestServer(t *testing.T, plugin pluginpkg.DomainPlugin) (string, func()) {
	t.Helper()
	logger := zaptest.NewLogger(t).Sugar()
	server := NewPluginServer(plugin, logger)

	listener, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)

	grpcServer := grpc.NewServer()
	protocol.RegisterDomainPluginServiceServer(grpcServer, server)

	go func() {
		grpcServer.Serve(listener)
	}()

	// Wait for server to be ready
	time.Sleep(50 * time.Millisecond)

	cleanup := func() {
		grpcServer.Stop()
		listener.Close()
	}

	return listener.Addr().String(), cleanup
}

// =============================================================================
// PluginServer Unit Tests
// =============================================================================

func TestPluginServer_Metadata(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	plugin := newMockPlugin()
	server := NewPluginServer(plugin, logger)

	resp, err := server.Metadata(context.Background(), &protocol.Empty{})
	require.NoError(t, err)

	assert.Equal(t, "mock", resp.Name)
	assert.Equal(t, "1.0.0", resp.Version)
	assert.Equal(t, ">= 0.1.0", resp.QntxVersion)
	assert.Equal(t, "Mock plugin for testing", resp.Description)
	assert.Equal(t, "Test", resp.Author)
	assert.Equal(t, "MIT", resp.License)
}

func TestPluginServer_Health(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	plugin := newMockPlugin()
	server := NewPluginServer(plugin, logger)

	resp, err := server.Health(context.Background(), &protocol.Empty{})
	require.NoError(t, err)

	assert.True(t, resp.Healthy)
	assert.Equal(t, "Mock plugin healthy", resp.Message)
	assert.Equal(t, "value", resp.Details["test"])
}

func TestPluginServer_Health_Unhealthy(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	plugin := newMockPlugin()
	plugin.healthStatus = pluginpkg.HealthStatus{
		Healthy: false,
		Message: "Plugin is unhealthy",
		Details: map[string]any{
			"error": "connection failed",
		},
	}
	server := NewPluginServer(plugin, logger)

	resp, err := server.Health(context.Background(), &protocol.Empty{})
	require.NoError(t, err)

	assert.False(t, resp.Healthy)
	assert.Equal(t, "Plugin is unhealthy", resp.Message)
	assert.Equal(t, "connection failed", resp.Details["error"])
}

func TestPluginServer_Initialize(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	plugin := newMockPlugin()
	server := NewPluginServer(plugin, logger)

	req := &protocol.InitializeRequest{
		Config: map[string]string{
			"key": "value",
		},
	}

	_, err := server.Initialize(context.Background(), req)
	require.NoError(t, err)
	assert.True(t, plugin.initCalled)
}

func TestPluginServer_Initialize_Error(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	plugin := newMockPlugin()
	plugin.initError = errors.New("initialization failed")
	server := NewPluginServer(plugin, logger)

	req := &protocol.InitializeRequest{}
	_, err := server.Initialize(context.Background(), req)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "initialization failed")
}

func TestPluginServer_Shutdown(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	plugin := newMockPlugin()
	server := NewPluginServer(plugin, logger)

	_, err := server.Shutdown(context.Background(), &protocol.Empty{})
	require.NoError(t, err)
	assert.True(t, plugin.shutdownCalled)
}

func TestPluginServer_Shutdown_Error(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	plugin := newMockPlugin()
	plugin.shutdownError = errors.New("shutdown failed")
	server := NewPluginServer(plugin, logger)

	_, err := server.Shutdown(context.Background(), &protocol.Empty{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "shutdown failed")
}

func TestPluginServer_HandleHTTP(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	plugin := newMockPlugin()
	server := NewPluginServer(plugin, logger)

	// Initialize to register HTTP handlers
	server.Initialize(context.Background(), &protocol.InitializeRequest{})

	// Test HTTP request - path is already stripped by proxy
	req := &protocol.HTTPRequest{
		Method: "GET",
		Path:   "/test",
		Headers: []*protocol.HTTPHeader{
			{Name: "Content-Type", Values: []string{"application/json"}},
		},
	}

	resp, err := server.HandleHTTP(context.Background(), req)
	require.NoError(t, err)

	assert.Equal(t, int32(200), resp.StatusCode)
	assert.Equal(t, "hello from mock", string(resp.Body))
}

func TestPluginServer_HandleHTTP_POST(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	plugin := newMockPlugin()
	plugin.httpHandlers["/echo"] = func(w http.ResponseWriter, r *http.Request) {
		body := make([]byte, r.ContentLength)
		r.Body.Read(body)
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	}
	server := NewPluginServer(plugin, logger)

	server.Initialize(context.Background(), &protocol.InitializeRequest{})

	req := &protocol.HTTPRequest{
		Method: "POST",
		Path:   "/echo",
		Headers: []*protocol.HTTPHeader{
			{Name: "Content-Type", Values: []string{"application/json"}},
		},
		Body: []byte(`{"message":"hello"}`),
	}

	resp, err := server.HandleHTTP(context.Background(), req)
	require.NoError(t, err)

	assert.Equal(t, int32(200), resp.StatusCode)
	assert.Equal(t, `{"message":"hello"}`, string(resp.Body))
}

func TestPluginServer_HandleHTTP_NotFound(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	plugin := newMockPlugin()
	server := NewPluginServer(plugin, logger)

	server.Initialize(context.Background(), &protocol.InitializeRequest{})

	req := &protocol.HTTPRequest{
		Method: "GET",
		Path:   "/nonexistent",
	}

	resp, err := server.HandleHTTP(context.Background(), req)
	require.NoError(t, err)

	assert.Equal(t, int32(404), resp.StatusCode)
}

// =============================================================================
// ExternalDomainProxy Unit Tests
// =============================================================================

func TestExternalDomainProxy_Metadata(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	plugin := newMockPlugin()
	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	logger := zaptest.NewLogger(t).Sugar()
	proxy, err := NewExternalDomainProxy(addr, logger)
	require.NoError(t, err)
	defer proxy.Close()

	meta := proxy.Metadata()
	assert.Equal(t, "mock", meta.Name)
	assert.Equal(t, "1.0.0", meta.Version)
	assert.Equal(t, ">= 0.1.0", meta.QNTXVersion)
}

func TestExternalDomainProxy_Health(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	plugin := newMockPlugin()
	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	logger := zaptest.NewLogger(t).Sugar()
	proxy, err := NewExternalDomainProxy(addr, logger)
	require.NoError(t, err)
	defer proxy.Close()

	health := proxy.Health(context.Background())
	assert.True(t, health.Healthy)
	assert.Equal(t, "Mock plugin healthy", health.Message)
}

func TestExternalDomainProxy_Health_Unhealthy(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	plugin := newMockPlugin()
	plugin.healthStatus = pluginpkg.HealthStatus{
		Healthy: false,
		Message: "Database connection failed",
	}
	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	logger := zaptest.NewLogger(t).Sugar()
	proxy, err := NewExternalDomainProxy(addr, logger)
	require.NoError(t, err)
	defer proxy.Close()

	health := proxy.Health(context.Background())
	assert.False(t, health.Healthy)
	assert.Equal(t, "Database connection failed", health.Message)
}

func TestExternalDomainProxy_Initialize(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	plugin := newMockPlugin()
	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	logger := zaptest.NewLogger(t).Sugar()
	proxy, err := NewExternalDomainProxy(addr, logger)
	require.NoError(t, err)
	defer proxy.Close()

	services := newMockServices(t, logger)
	err = proxy.Initialize(context.Background(), services)
	require.NoError(t, err)
}

func TestExternalDomainProxy_Shutdown(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	plugin := newMockPlugin()
	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	logger := zaptest.NewLogger(t).Sugar()
	proxy, err := NewExternalDomainProxy(addr, logger)
	require.NoError(t, err)

	err = proxy.Shutdown(context.Background())
	require.NoError(t, err)
}

func TestExternalDomainProxy_RegisterHTTP(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	plugin := newMockPlugin()
	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	logger := zaptest.NewLogger(t).Sugar()
	proxy, err := NewExternalDomainProxy(addr, logger)
	require.NoError(t, err)
	defer proxy.Close()

	// Initialize first to set up HTTP handlers on the server side
	services := newMockServices(t, logger)
	err = proxy.Initialize(context.Background(), services)
	require.NoError(t, err)

	mux := http.NewServeMux()
	err = proxy.RegisterHTTP(mux)
	require.NoError(t, err)

	// Test that the handler is registered - use a path the mock plugin handles
	req := httptest.NewRequest("GET", "/api/mock/test", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	// Handler should exist and return 200 with content from mock
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "hello from mock", w.Body.String())
}

func TestExternalDomainProxy_ImplementsDomainPlugin(t *testing.T) {
	// Compile-time check that ExternalDomainProxy implements DomainPlugin
	var _ pluginpkg.DomainPlugin = (*ExternalDomainProxy)(nil)
}

// =============================================================================
// RemoteServiceRegistry Unit Tests
// =============================================================================

func TestRemoteServiceRegistry_Database(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	registry, err := NewRemoteServiceRegistry(context.Background(), "", "", "", "", notServed, notServed, notServed, "", nil, logger, newMockPlugin())
	require.NoError(t, err)

	// Should return nil and log warning
	db := registry.Database()
	assert.Nil(t, db)
}

func TestRemoteServiceRegistry_ATSStore(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	registry, err := NewRemoteServiceRegistry(context.Background(), "", "", "", "", notServed, notServed, notServed, "", nil, logger, newMockPlugin())
	require.NoError(t, err)

	// A registry handed no endpoint still hands a store; what it refuses is
	// each call, which cannot reach the node.
	store := registry.ATSStore()
	require.NotNil(t, store)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err = store.GenerateAndCreateAttestation(ctx, &types.AsCommand{Subjects: []string{"s"}, By: types.ByNode{}, When: types.Now{}})
	assert.Error(t, err)
}

func TestRemoteServiceRegistry_Queue(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	registry, err := NewRemoteServiceRegistry(context.Background(), "", "", "", "", notServed, notServed, notServed, "", nil, logger, newMockPlugin())
	require.NoError(t, err)

	// A registry handed no endpoint still hands a queue, whose calls fail.
	queue := registry.Queue()
	require.NotNil(t, queue)
}

func TestRemoteServiceRegistry_Logger(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	registry, err := NewRemoteServiceRegistry(context.Background(), "", "", "", "", notServed, notServed, notServed, "", nil, logger, newMockPlugin())
	require.NoError(t, err)

	pluginLogger := registry.Logger("test")
	assert.NotNil(t, pluginLogger)
}

func TestRemoteServiceRegistry_Config(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	config := map[string]string{
		"key1":    "value1",
		"enabled": "true",
		"count":   "42",
	}
	registry, err := NewRemoteServiceRegistry(context.Background(), "", "", "", "", notServed, notServed, notServed, "", config, logger, newMockPlugin())
	require.NoError(t, err)

	cfg := registry.Config("test")
	assert.Equal(t, "value1", cfg.GetString("key1"))
	assert.True(t, cfg.GetBool("enabled"))
	assert.Empty(t, cfg.GetString("nonexistent"))
}

func TestRemoteConfig_GetBool(t *testing.T) {
	tests := []struct {
		value    string
		expected bool
	}{
		{"true", true},
		{"1", true},
		{"yes", true}, // Now permissive - accepts yes as true
		{"false", false},
		{"0", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			cfg := newRemoteConfig("test", map[string]string{"key": tt.value})
			assert.Equal(t, tt.expected, cfg.GetBool("key"))
		})
	}
}

func TestRemoteConfig_Set(t *testing.T) {
	cfg := newRemoteConfig("test", make(map[string]string))
	cfg.Set("key", "value")
	assert.Equal(t, "value", cfg.GetString("key"))
}

// =============================================================================
// Integration Tests
// =============================================================================

func TestPluginClientServer_FullIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	logger := zaptest.NewLogger(t).Sugar()
	plugin := newMockPlugin()
	plugin.httpHandlers["/data"] = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok"}`))
	}

	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	// Connect proxy
	proxy, err := NewExternalDomainProxy(addr, logger)
	require.NoError(t, err)
	defer proxy.Close()

	// Test 1: Metadata
	meta := proxy.Metadata()
	assert.Equal(t, "mock", meta.Name)

	// Test 2: Initialize
	services := newMockServices(t, logger)
	err = proxy.Initialize(context.Background(), services)
	require.NoError(t, err)

	// Test 3: Health
	health := proxy.Health(context.Background())
	assert.True(t, health.Healthy)

	// Test 4: Shutdown
	err = proxy.Shutdown(context.Background())
	require.NoError(t, err)
}

func TestPluginClientServer_HTTPProxying(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	logger := zaptest.NewLogger(t).Sugar()
	plugin := newMockPlugin()
	plugin.httpHandlers["/json"] = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"key":"value"}`))
	}

	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	proxy, err := NewExternalDomainProxy(addr, logger)
	require.NoError(t, err)
	defer proxy.Close()

	// Initialize to set up HTTP handlers
	services := newMockServices(t, logger)
	proxy.Initialize(context.Background(), services)

	// Create test server with proxy handlers
	mux := http.NewServeMux()
	proxy.RegisterHTTP(mux)

	// Make request through proxy
	req := httptest.NewRequest("GET", "/api/mock/json", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, `{"key":"value"}`, w.Body.String())
}

func TestPluginClientServer_MultiplePlugins(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	logger := zaptest.NewLogger(t).Sugar()

	// Start multiple plugin servers
	plugin1 := newMockPlugin()
	plugin2 := newMockPlugin()

	addr1, cleanup1 := startTestServer(t, plugin1)
	defer cleanup1()

	addr2, cleanup2 := startTestServer(t, plugin2)
	defer cleanup2()

	// Connect to both
	proxy1, err := NewExternalDomainProxy(addr1, logger)
	require.NoError(t, err)
	defer proxy1.Close()

	proxy2, err := NewExternalDomainProxy(addr2, logger)
	require.NoError(t, err)
	defer proxy2.Close()

	// Both should work independently
	health1 := proxy1.Health(context.Background())
	health2 := proxy2.Health(context.Background())

	assert.True(t, health1.Healthy)
	assert.True(t, health2.Healthy)
}

// =============================================================================
// PluginManager Tests
// =============================================================================

func TestPluginManager_NewPluginManager(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	manager := NewPluginManager(logger, logger, "")

	assert.NotNil(t, manager)
	assert.Empty(t, manager.GetAllPlugins())
}

func TestPluginManager_LoadPlugins_Disabled(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	manager := NewPluginManager(logger, logger, "")

	configs := []PluginConfig{
		{Name: "disabled", Enabled: false},
	}

	err := manager.LoadPlugins(context.Background(), configs)
	require.NoError(t, err)
	assert.Empty(t, manager.GetAllPlugins())
}

func TestPluginManager_LoadPlugins_InvalidConfig(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	manager := NewPluginManager(logger, logger, "")

	configs := []PluginConfig{
		{Name: "invalid", Enabled: true}, // Neither address nor binary
	}

	// Should not return error - logs warning and continues
	err := manager.LoadPlugins(context.Background(), configs)
	require.NoError(t, err)

	// Plugin should not be loaded
	plugins := manager.GetAllPlugins()
	assert.Len(t, plugins, 0)
}

func TestPluginManager_LoadPlugins_WithAddress(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	logger := zaptest.NewLogger(t).Sugar()

	// Start a plugin server
	plugin := newMockPlugin()
	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	manager := NewPluginManager(logger, logger, "")
	configs := []PluginConfig{
		{Name: "mock", Enabled: true, Source: RunningAt(addr)}, // Use "mock" to match the plugin metadata
	}

	err := manager.LoadPlugins(context.Background(), configs)
	require.NoError(t, err)

	plugins := manager.GetAllPlugins()
	assert.Len(t, plugins, 1)

	// Verify the plugin works
	meta := plugins[0].Metadata()
	assert.Equal(t, "mock", meta.Name)
}

func TestPluginManager_GetPlugin(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	logger := zaptest.NewLogger(t).Sugar()

	plugin := newMockPluginWithName("test")
	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	manager := NewPluginManager(logger, logger, "")
	configs := []PluginConfig{
		{Name: "test", Enabled: true, Source: RunningAt(addr)},
	}
	manager.LoadPlugins(context.Background(), configs)

	// Get existing plugin
	p, ok := manager.GetPlugin("test")
	assert.True(t, ok)
	assert.NotNil(t, p)

	// Get non-existing plugin
	_, ok = manager.GetPlugin("nonexistent")
	assert.False(t, ok)
}

func TestPluginManager_Shutdown(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	logger := zaptest.NewLogger(t).Sugar()

	plugin := newMockPlugin()
	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	manager := NewPluginManager(logger, logger, "")
	configs := []PluginConfig{
		{Name: "test", Enabled: true, Source: RunningAt(addr)},
	}
	manager.LoadPlugins(context.Background(), configs)

	err := manager.Shutdown(context.Background())
	require.NoError(t, err)

	// Plugins should be cleared
	assert.Empty(t, manager.GetAllPlugins())
}

// =============================================================================
// Hot-Swap
// =============================================================================

func TestPluginManager_LoadedPluginNames(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	logger := zaptest.NewLogger(t).Sugar()

	p := newMockPlugin()
	addr, cleanup := startTestServer(t, p)
	defer cleanup()

	manager := NewPluginManager(logger, logger, "")
	configs := []PluginConfig{
		{Name: "mock", Enabled: true, Source: RunningAt(addr)},
	}
	manager.LoadPlugins(context.Background(), configs)

	names := manager.LoadedPluginNames()
	assert.Equal(t, []string{"mock"}, names)
}

func TestPluginManager_DisablePlugin(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	logger := zaptest.NewLogger(t).Sugar()
	registry := pluginpkg.NewRegistry("0.1.0", logger)

	p := newMockPlugin()
	addr, cleanup := startTestServer(t, p)
	defer cleanup()

	manager := NewPluginManager(logger, logger, "")
	configs := []PluginConfig{
		{Name: "mock", Enabled: true, Source: RunningAt(addr)},
	}
	manager.LoadPlugins(context.Background(), configs)

	// Register with domain registry
	loaded, ok := manager.GetPlugin("mock")
	require.True(t, ok)
	require.NoError(t, registry.Register(loaded))
	registry.MarkReady("mock")

	// Stop it
	err := manager.DisablePlugin(context.Background(), "mock", registry)
	require.NoError(t, err)

	// Plugin should be gone from manager
	assert.Empty(t, manager.LoadedPluginNames())
	assert.Empty(t, manager.GetAllPlugins())

	// Plugin should be gone from registry
	_, ok = registry.Get("mock")
	assert.False(t, ok)
}

func TestPluginManager_DisablePlugin_NotLoaded(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	registry := pluginpkg.NewRegistry("0.1.0", logger)
	manager := NewPluginManager(logger, logger, "")

	err := manager.DisablePlugin(context.Background(), "nonexistent", registry)
	assert.Error(t, err)
}

// =============================================================================
// Edge Cases and Error Handling
// =============================================================================

func TestExternalDomainProxy_ContextCancellation(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	plugin := newMockPlugin()
	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	logger := zaptest.NewLogger(t).Sugar()
	proxy, err := NewExternalDomainProxy(addr, logger)
	require.NoError(t, err)
	defer proxy.Close()

	// Test with cancelled context
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	health := proxy.Health(ctx)
	// Should return unhealthy due to context cancellation
	assert.False(t, health.Healthy)
}

func TestPluginServer_ConcurrentRequests(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	plugin := newMockPlugin()
	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	logger := zaptest.NewLogger(t).Sugar()
	proxy, err := NewExternalDomainProxy(addr, logger)
	require.NoError(t, err)
	defer proxy.Close()

	// Make concurrent requests
	done := make(chan bool, 10)
	for i := 0; i < 10; i++ {
		go func() {
			health := proxy.Health(context.Background())
			assert.True(t, health.Healthy)
			done <- true
		}()
	}

	// Wait for all to complete
	for i := 0; i < 10; i++ {
		<-done
	}
}

// A plugin config made naming no source names nothing to run, and loading it is refused.
func TestPluginConfig_NoSourceIsRefused(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	manager := NewPluginManager(logger, logger, "")

	err := manager.loadPlugin(context.Background(), PluginConfig{Name: "test", Enabled: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "neither a binary to launch nor an address")
}

// TestPluginServer_WebSocketStreaming tests WebSocket bidirectional streaming
func TestPluginServer_WebSocketStreaming(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	logger := zaptest.NewLogger(t).Sugar()
	plugin := newMockPlugin()

	addr, cleanup := startTestServer(t, plugin)
	defer cleanup()

	// Create external domain proxy
	proxy, err := NewExternalDomainProxy(addr, logger)
	require.NoError(t, err)
	defer proxy.Close()

	// Initialize plugin
	services := newMockServices(t, logger)
	err = proxy.Initialize(context.Background(), services)
	require.NoError(t, err)

	// Establish gRPC stream directly to test the HandleWebSocket implementation
	stream, err := proxy.client.HandleWebSocket(context.Background())
	require.NoError(t, err)

	// Send CONNECT message
	err = stream.Send(&protocol.WebSocketMessage{
		Type: protocol.WebSocketMessage_CONNECT,
		Data: []byte{},
	})
	require.NoError(t, err)

	// Send test data
	testMessage := []byte("Hello from WebSocket client")
	err = stream.Send(&protocol.WebSocketMessage{
		Type: protocol.WebSocketMessage_DATA,
		Data: testMessage,
	})
	require.NoError(t, err)

	// Receive echoed data (server echoes back)
	msg, err := stream.Recv()
	require.NoError(t, err)
	assert.Equal(t, protocol.WebSocketMessage_DATA, msg.Type)
	assert.Equal(t, testMessage, msg.Data)

	// Send multiple messages to test bidirectional streaming
	for i := 0; i < 5; i++ {
		testMsg := []byte(fmt.Sprintf("Message %d", i))
		err = stream.Send(&protocol.WebSocketMessage{
			Type: protocol.WebSocketMessage_DATA,
			Data: testMsg,
		})
		require.NoError(t, err)

		// Receive echo
		msg, err := stream.Recv()
		require.NoError(t, err)
		assert.Equal(t, protocol.WebSocketMessage_DATA, msg.Type)
		assert.Equal(t, testMsg, msg.Data)
	}

	// Send CLOSE message
	err = stream.Send(&protocol.WebSocketMessage{
		Type: protocol.WebSocketMessage_CLOSE,
		Data: []byte{},
	})
	require.NoError(t, err)

	// Receive CLOSE acknowledgment
	msg, err = stream.Recv()
	require.NoError(t, err)
	assert.Equal(t, protocol.WebSocketMessage_CLOSE, msg.Type)

	// Close the stream
	err = stream.CloseSend()
	require.NoError(t, err)
}

// TestPluginServer_PortAutoIncrement verifies that the server automatically
// increments to the next available port when the requested port is occupied.
func TestPluginServer_PortAutoIncrement(t *testing.T) {
	core, said := observer.New(zapcore.InfoLevel)
	server := NewPluginServer(newMockPlugin(), zap.New(core).Sugar())

	// Find a free port to use as base
	baseListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	baseAddr := baseListener.Addr().String()
	_, basePortStr, err := net.SplitHostPort(baseAddr)
	require.NoError(t, err)
	baseListener.Close()

	// Occupy the base port
	occupiedListener, err := net.Listen("tcp", baseAddr)
	require.NoError(t, err)
	defer occupiedListener.Close()

	t.Logf("Base port %s is occupied, server should auto-increment", basePortStr)

	// Try to start server on the occupied port
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Run server in goroutine
	serverErrChan := make(chan error, 1)
	serverStarted := make(chan string, 1)

	go func() {
		err := server.Serve(ctx, baseAddr)
		serverErrChan <- err
	}()

	// 「[Opus 5.6] The port it came to is read from what it says. The next one up can be taken too, by」
	// 「[Opus 5.6] anything on the machine, and the server then goes on past it (2026-12-24: 40577 and」
	// 「[Opus 5.6] 40578 were, it served at 40579, and this test failed at 40578).」
	const serving = "Starting gRPC plugin server"
	require.Eventually(t, func() bool { return said.FilterMessage(serving).Len() == 1 }, 5*time.Second, 10*time.Millisecond)
	expectedAddr, isAddr := said.FilterMessage(serving).All()[0].ContextMap()["address"].(string)
	require.True(t, isAddr)
	_, cameTo, err := net.SplitHostPort(expectedAddr)
	require.NoError(t, err)
	expectedPort := mustParsePort(t, cameTo)
	require.Greater(t, expectedPort, mustParsePort(t, basePortStr))

	connCtx, connCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer connCancel()
	conn, err := grpc.DialContext(connCtx, expectedAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithBlock())
	require.NoError(t, err, "Server should have bound to port %d", expectedPort)
	defer conn.Close()

	// Verify the server is responding
	client := protocol.NewDomainPluginServiceClient(conn)
	resp, err := client.Metadata(context.Background(), &protocol.Empty{})
	require.NoError(t, err)
	assert.Equal(t, "mock", resp.Name)

	t.Logf("Successfully connected to server on auto-incremented port %d", expectedPort)

	// Send serverStarted notification
	serverStarted <- expectedAddr

	// Cleanup
	cancel()
	select {
	case err := <-serverErrChan:
		// Server error is expected when context is cancelled
		t.Logf("Server stopped: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("Server did not stop after context cancellation")
	}
}

// mustParsePort is a test helper to parse port from string
func mustParsePort(t *testing.T, portStr string) int {
	var port int
	_, err := fmt.Sscanf(portStr, "%d", &port)
	require.NoError(t, err)
	return port
}

func TestRegisterWebSocket_PathFormat(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	// Use a dummy address — we only need Metadata(), not a live connection
	proxy := &ExternalDomainProxy{
		metadata: pluginpkg.Metadata{Name: "pty-element"},
		logger:   logger,
	}

	handlers, err := proxy.RegisterWebSocket()
	require.NoError(t, err)

	// Must use /ws/<name> convention (not /<name>-ws)
	_, ok := handlers["/ws/pty-element"]
	assert.True(t, ok, "RegisterWebSocket must register at /ws/<name>, got keys: %v", mapKeys(handlers))

	// Must NOT use the old format
	_, old := handlers["/pty-element-ws"]
	assert.False(t, old, "RegisterWebSocket must not use old /<name>-ws format")
}

func TestRegisterWebSocketWithConfig_PathFormat(t *testing.T) {
	logger := zaptest.NewLogger(t).Sugar()
	proxy := &ExternalDomainProxy{
		metadata: pluginpkg.Metadata{Name: "test-plugin"},
		logger:   logger,
	}

	handlers, err := proxy.RegisterWebSocketWithConfig(DefaultKeepaliveConfig())
	require.NoError(t, err)

	_, ok := handlers["/ws/test-plugin"]
	assert.True(t, ok, "RegisterWebSocketWithConfig must register at /ws/<name>")
}

func mapKeys(m map[string]pluginpkg.WebSocketHandler) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// =============================================================================
// Browser WebSocket Protocol Tests
// =============================================================================

func TestBrowserWSMessage_UnmarshalFromBrowser(t *testing.T) {
	// Exact JSON the browser sends for terminal input
	browserJSON := `{"type":1,"data":"bHM=","headers":{},"timestamp":0}`

	var msg browserWSMessage
	err := json.Unmarshal([]byte(browserJSON), &msg)
	require.NoError(t, err)

	assert.Equal(t, int32(1), msg.Type) // DATA
	assert.Equal(t, "bHM=", msg.Data)   // base64("ls")
	assert.Equal(t, int64(0), msg.Timestamp)
}

func TestBrowserWSMessage_UnmarshalResize(t *testing.T) {
	// Exact JSON the browser sends for resize (PING with cols/rows)
	browserJSON := `{"type":3,"data":"","headers":{"cols":"97","rows":"33"},"timestamp":0}`

	var msg browserWSMessage
	err := json.Unmarshal([]byte(browserJSON), &msg)
	require.NoError(t, err)

	assert.Equal(t, int32(3), msg.Type) // PING
	assert.Equal(t, "", msg.Data)
	assert.Equal(t, "97", msg.Headers["cols"])
	assert.Equal(t, "33", msg.Headers["rows"])
}

func TestBrowserWSMessage_MarshalForBrowser(t *testing.T) {
	// Outbound message: PTY output as base64
	msg := browserWSMessage{
		Type:      1, // DATA
		Data:      "SGVsbG8gV29ybGQ=",
		Timestamp: 0,
	}

	jsonBytes, err := json.Marshal(msg)
	require.NoError(t, err)

	// Browser must be able to JSON.parse this and find type + data
	var parsed map[string]any
	err = json.Unmarshal(jsonBytes, &parsed)
	require.NoError(t, err)

	assert.Equal(t, float64(1), parsed["type"])
	assert.Equal(t, "SGVsbG8gV29ybGQ=", parsed["data"])
}

func TestBrowserWSMessage_Base64RoundTrip(t *testing.T) {
	input := "echo hello\n"
	encoded := base64.StdEncoding.EncodeToString([]byte(input))

	// Simulate browser → Go (unmarshal + decode)
	browserJSON := fmt.Sprintf(`{"type":1,"data":"%s","headers":{},"timestamp":0}`, encoded)
	var msg browserWSMessage
	require.NoError(t, json.Unmarshal([]byte(browserJSON), &msg))

	decoded, err := base64.StdEncoding.DecodeString(msg.Data)
	require.NoError(t, err)
	assert.Equal(t, input, string(decoded))

	// Simulate Go → browser (encode + marshal)
	outMsg := browserWSMessage{
		Type: 1,
		Data: base64.StdEncoding.EncodeToString(decoded),
	}
	outJSON, err := json.Marshal(outMsg)
	require.NoError(t, err)

	var roundTripped browserWSMessage
	require.NoError(t, json.Unmarshal(outJSON, &roundTripped))
	finalDecoded, err := base64.StdEncoding.DecodeString(roundTripped.Data)
	require.NoError(t, err)
	assert.Equal(t, input, string(finalDecoded))
}
