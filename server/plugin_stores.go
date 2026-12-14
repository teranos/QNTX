package server

// A plugin stands in the namespace its record names (ADR-046). The node hands
// it a token of its own at Initialize, and that token reaches that namespace's
// store at the ATS store and fetch services, as a call's token reaches the caller's.

import (
	"crypto/rand"
	"encoding/hex"

	"github.com/teranos/QNTX/ats"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] standingPlugin is what a plugin's token holds: the plugin and the namespace」
// 「[Opus 5.5] its record names. The namespace's store is reached at each call, so a」
// 「[Opus 5.5] namespace that rested between two calls is opened again by the second.」
type standingPlugin struct {
	plugin    string
	namespace string
}

// pluginToken mints a plugin the token that reaches the namespace its record
// names, replacing the one it held. Minted at each Initialize, so a record
// that moved a plugin moves where it reads and writes.
func (s *QNTXServer) pluginToken(plugin, namespace string) (string, error) {
	// A namespace that is served is made with its store (namespaces.NewUniverse).
	if _, err := s.held.OfPlugin(namespace); err != nil {
		return "", errors.Wrapf(err, "namespace %s is not served", namespace)
	}
	raw := make([]byte, 32)
	if drawn, err := rand.Read(raw); err != nil {
		return "", errors.Wrapf(err, "no token could be drawn for plugin %s: %d of %d bytes drawn", plugin, drawn, len(raw))
	}
	token := hex.EncodeToString(raw)
	if before, held := s.pluginTokens.Load(plugin); held {
		s.pluginStores.Delete(before.(string))
	}
	s.pluginStores.Store(token, standingPlugin{plugin: plugin, namespace: namespace})
	s.pluginTokens.Store(plugin, token)
	return token, nil
}

// namespaceOfPlugin is the namespace a plugin's own token stands in.
func (s *QNTXServer) namespaceOfPlugin(token string) (string, bool) {
	held, standing := s.pluginStores.Load(token)
	if !standing {
		return "", false
	}
	p, ok := held.(standingPlugin)
	return p.namespace, ok
}

// pluginOfToken is the plugin a token was minted for.
func (s *QNTXServer) pluginOfToken(token string) (string, bool) {
	held, standing := s.pluginStores.Load(token)
	if !standing {
		return "", false
	}
	p, ok := held.(standingPlugin)
	return p.plugin, ok
}

// storeOfPlugin is the store a plugin's own token reaches.
func (s *QNTXServer) storeOfPlugin(token string) (ats.AttestationStore, bool) {
	held, standing := s.pluginStores.Load(token)
	if !standing {
		return nil, false
	}
	p, ok := held.(standingPlugin)
	if !ok {
		return nil, false
	}
	store, err := s.held.OfPlugin(p.namespace)
	if err != nil {
		s.logger.Warnw("A plugin's namespace is not served to it now",
			"plugin", p.plugin, "namespace", p.namespace, "error", err)
		return nil, false
	}
	return store, true
}
