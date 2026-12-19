package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/teranos/QNTX/plugin"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
	googlegrpc "google.golang.org/grpc"
)

// 「[Opus 5.5] busy is a plugin that answers no health check in time.」
type busy struct {
	protocol.DomainPluginServiceClient
	asked int
}

func (b *busy) Health(context.Context, *protocol.Empty, ...googlegrpc.CallOption) (*protocol.HealthResponse, error) {
	b.asked++
	return nil, errors.New("context deadline exceeded")
}

// "like Pulse isnt really plugi start/stop aware"
//
// 「[Opus 5.5] On k the health check ended gaze in the middle of the job Pulse ran it for (2026-12-19).」
func TestAPluginPulseRunsIsNotEndedByAHealthCheck(t *testing.T) {
	for name, pulses := range map[string]bool{"gaze": true, "otaripy": false} {
		registry := plugin.NewRegistry("", zap.NewNop().Sugar())
		registry.PreRegister(name)
		answers := &busy{}
		m := &PluginManager{shutdownCtx: t.Context(), logger: zap.NewNop().Sugar(),
			plugins: map[string]*managedPlugin{name: {client: &ExternalDomainProxy{client: answers}}}}
		m.StartedByPulse(func(asked string) bool { return asked == "gaze" })
		state := newHealthPollState()
		m.pollAllPlugins(registry, nil, state)
		assert.Equal(t, pulses, answers.asked == 0, name)
		assert.Equal(t, pulses, state.failures[name] == 0, name)
	}
}
