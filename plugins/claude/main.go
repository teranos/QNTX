// plugins/claude is qntx-claude-plugin: it runs Claude Code as a harness plugin (ADR-059): it
// declares harness_provider, and what it serves is A2A's A2AService, run by
// plugin/harness/claudeharness in the Claude Code it holds, pinned as the
// node's is and fetched under the plugin's own directory.
//
// "Harness is a plugin that speaks grpc A2A"
package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/teranos/QNTX/internal/claudecode"
	"github.com/teranos/QNTX/plugin"
	plugingrpc "github.com/teranos/QNTX/plugin/grpc"
	"github.com/teranos/QNTX/plugin/harness/claudeharness"
	errors "github.com/teranos/sacred-error"
)

// pluginName is what the plugin is called, and the harness core routes to it by.
const pluginName = "claude"

type claudePlugin struct {
	// 「[Fable 5.2] mu guards binary and err, and is never held while Claude Code is」
	// 「[Fable 5.2] verified or fetched: Health reads them, and is asked every ten seconds.」
	mu     sync.Mutex
	binary string
	err    error
	// 「[Fable 5.2] ensuring is held by the one turn that verifies or fetches Claude Code.」
	ensuring sync.Mutex
	// 「[Fable 5.2] ensure verifies or fetches the pinned Claude Code; the pin's own, when nil.」
	ensure func(context.Context) (string, error)
}

var _ plugingrpc.HarnessProvider = (*claudePlugin)(nil)

func (p *claudePlugin) Metadata() plugin.Metadata {
	return plugin.Metadata{
		Name:        pluginName,
		Version:     "0.1.11",
		QNTXVersion: ">= 0.1.0",
		Description: "Claude Code as a harness the node speaks to over A2A",
		Author:      "teranos",
		License:     "MIT",
	}
}

func (p *claudePlugin) Initialize(context.Context, plugin.ServiceRegistry) error { return nil }
func (p *claudePlugin) Shutdown(context.Context) error                           { return nil }
func (p *claudePlugin) RegisterHTTP(*http.ServeMux) error                        { return nil }
func (p *claudePlugin) RegisterWebSocket() (map[string]plugin.WebSocketHandler, error) {
	return nil, nil
}

func (p *claudePlugin) Health(context.Context) plugin.HealthStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return plugin.HealthStatus{Healthy: false, Message: "no Claude Code to run: " + p.err.Error()}
	}
	return plugin.HealthStatus{Healthy: true, Message: "Claude Code harness", Details: map[string]any{"claude": p.binary}}
}

// Harness is Claude Code run by claudeharness, in the binary held returns.
func (p *claudePlugin) Harness() a2asrv.RequestHandler {
	return claudeharness.Handler(p.held)
}

// held is the pinned Claude Code under the plugin's own directory,
// ~/.qntx/plugins/claude, fetched the first time it is asked for.
//
// 「[Fable 5.2] The first turn after the plugin starts verifies the binary it holds by its」
// 「[Fable 5.2] sha256, 280 MB of it, or fetches it. That ran under the lock Health takes, so」
// 「[Fable 5.2] on q Health missed its five seconds twice, the node restarted the plugin,」
// 「[Fable 5.2] and the turn died with it: every first turn, at each start. Health is」
// 「[Fable 5.2] answered while it runs, and one turn at a time runs it.」
func (p *claudePlugin) held(ctx context.Context) (string, error) {
	if binary := p.known(); binary != "" {
		return binary, nil
	}
	p.ensuring.Lock()
	defer p.ensuring.Unlock()
	if binary := p.known(); binary != "" {
		return binary, nil
	}
	ensure := p.ensure
	if ensure == nil {
		ensure = pinned
	}
	binary, err := ensure(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		p.err = err
		return "", err
	}
	p.binary, p.err = binary, nil
	return binary, nil
}

// 「[Fable 5.2] known is the Claude Code already verified, or none yet.」
func (p *claudePlugin) known() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.binary
}

// 「[Fable 5.2] pinned verifies the pinned Claude Code under the plugin's own directory, or」
// 「[Fable 5.2] fetches it there.」
func pinned(ctx context.Context) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrap(err, "the plugin has no home to keep Claude Code under")
	}
	pin, err := claudecode.Pinned()
	if err != nil {
		return "", err
	}
	return pin.Ensure(ctx, filepath.Join(home, ".qntx", "plugins", pluginName))
}

func main() {
	plugingrpc.Run(&claudePlugin{}, 9010)
}
