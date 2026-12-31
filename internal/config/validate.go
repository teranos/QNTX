package config

import (
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/teranos/QNTX/internal/secretref"
	"github.com/teranos/QNTX/internal/slug"
	errors "github.com/teranos/sacred-error"
)

// KnownStorageBackends is the set of accepted values for [storage] backend.
// See ADR-023 (backend selection) and ADR-024 (parquet backend).
var KnownStorageBackends = map[string]bool{
	"sqlite":  true,
	"parquet": true,
}

// KnownSentryLevels is the set of accepted values for [sentry] min_level.
// zapcore parses more names than these; the ones here are the ones a node has
// levels for, so a value it would accept and never emit is refused instead.
var KnownSentryLevels = map[string]bool{
	"debug": true,
	"info":  true,
	"warn":  true,
	"error": true,
}

// Validate checks that the configuration is valid
func (c *Config) Validate() error {
	// Storage backend must be one of the known values (ADR-023).
	if c.Said("storage.backend") && !KnownStorageBackends[c.Storage.Backend] {
		return errors.Newf("storage.backend must be one of [sqlite, parquet], got %q", c.Storage.Backend)
	}

	// Parquet backend requires a location URL (ADR-024).
	if c.Storage.Backend == "parquet" {
		loc := c.Storage.Parquet.Location
		if loc == "" {
			return errors.New("storage.parquet.location is required when storage.backend = \"parquet\"")
		}
		if !strings.HasPrefix(loc, "s3://") && !strings.HasPrefix(loc, "file://") {
			return errors.Newf("storage.parquet.location must start with s3:// or file://, got %q", loc)
		}
	}

	// Server port: the node listens on one, and 0 is none
	if c.Server.Port != nil && *c.Server.Port == 0 {
		return errors.New("server.port cannot be 0: say the port the node listens on")
	}
	if c.Server.Port != nil && *c.Server.Port < 0 {
		return errors.Newf("server.port must be positive, got %d", *c.Server.Port)
	}

	// Pulse workers: 0 = no background workers, negative = invalid
	if c.Pulse.Workers < 0 {
		return errors.Newf("pulse.workers must be >= 0, got %d", c.Pulse.Workers)
	}

	// Pulse ticker interval: 0 = no periodic ticking, negative = invalid
	if c.Pulse.TickerIntervalSeconds < 0 {
		return errors.Newf("pulse.ticker_interval_seconds must be >= 0, got %d", c.Pulse.TickerIntervalSeconds)
	}

	// The Node Agent is named whole or not at all (ADR-048): a model nothing
	// named would be a model something chose for it.
	// 「[Opus 5.5] Each harness is named whole or not at all, by itself: Claude
	// Code no more than the others.」
	root := c.Agent.Root
	if len(root.movedKeys) > 0 && !root.folded {
		return errors.Newf("am.toml names Claude Code under [agent.root.claude] and also by %s, the way it was named before: name it under [agent.root.claude] alone", strings.Join(root.movedKeys, ", "))
	}
	// Under the old keys, the keys said are the old ones.
	at := "agent.root.claude."
	if root.folded {
		at = "agent.root."
	}
	if claude := root.Claude; claude.Named() {
		if claude.Model == "" {
			return errors.Newf("%smodel is required: the Node Agent is the model am.toml names, and nothing stands in for it", at)
		}
		if !NodeAgentModel(claude.Model) {
			return errors.Newf("%smodel is %q: only Opus or Fable may be the Node Agent", at, claude.Model)
		}
		if err := secretref.Validate(claude.TokenRef); err != nil {
			return errors.Wrapf(err, "%stoken is invalid", at)
		}
		if claude.Mode != "" && !slices.Contains(PermissionModes, claude.Mode) {
			return errors.Newf("%spermission_mode must be one of [%s], got %q", at, strings.Join(PermissionModes, ", "), claude.Mode)
		}
	}
	if pi := root.Pi; pi.Named() {
		if pi.Model == "" || pi.Gateway == "" {
			return errors.New("agent.root.pi names a model and the gateway plugin its calls go through, both or neither")
		}
		if !NodeAgentModel(pi.Model) {
			return errors.Newf("agent.root.pi.model is %q: only Opus or Fable may be the Node Agent", pi.Model)
		}
	}
	// "Incomplete Codex settings start the node" — "Yes"
	// 「[Opus 5.5] Codex named by half is refused here, as codex itself refuses
	// it at the first turn: a model, the gateway its calls go through, and one
	// of its two sandboxes.」
	if codex := root.Codex; codex.Named() {
		if codex.Model == "" || codex.Gateway == "" {
			return errors.New("agent.root.codex names a model and the gateway its calls go through, both or neither")
		}
		if !slices.Contains(CodexSandboxes, codex.Sandbox) {
			return errors.Newf("agent.root.codex.sandbox must be one of [%s], got %q", strings.Join(CodexSandboxes, ", "), codex.Sandbox)
		}
	}

	if err := secretref.Validate(c.Usage.Cloudflare.TokenRef); err != nil {
		return errors.Wrap(err, "usage.cloudflare.token is invalid")
	}

	// Plugin access tokens are references, never secrets. am.toml ships as a
	// world-readable SSM String parameter, so a literal here is already leaked.
	for i, entry := range c.Plugin.AccessToken {
		if entry.Host == "" {
			return errors.Newf("plugin.access_token[%d] has no host", i)
		}
		if err := secretref.Validate(entry.Ref); err != nil {
			return errors.Wrapf(err, "plugin.access_token for host %q is invalid", entry.Host)
		}
	}

	// The OAuth clients, for the same reason as the access tokens above: the
	// secret is a reference or it is disclosed. Half a client is a provider that
	// is drawn and then fails, so it is refused at load instead.
	//
	// A door's own clients are the same shape and get the same reading. A door
	// naming none is the ordinary case and falls back to the node's.
	if err := validateProviders("auth.provider", c.Auth.Provider); err != nil {
		return err
	}
	if err := validateApns(c.Apns); err != nil {
		return err
	}
	for namespace, configured := range c.Auth.Door {
		if err := validateProviders("auth.door."+namespace+".provider", configured.Provider); err != nil {
			return err
		}
	}

	// Plugin keepalive: one that is enabled names how often it pings and how
	// long it waits for a PONG ("zero means zero": no interval is no pinging).
	if c.Plugin.WebSocket.Keepalive.Enabled {
		if c.Plugin.WebSocket.Keepalive.PingIntervalSecs <= 0 {
			return errors.Newf("plugin.websocket.keepalive.ping_interval_secs must be > 0 when keepalive is enabled, got %d", c.Plugin.WebSocket.Keepalive.PingIntervalSecs)
		}
		if c.Plugin.WebSocket.Keepalive.PongTimeoutSecs <= 0 {
			return errors.Newf("plugin.websocket.keepalive.pong_timeout_secs must be > 0 when keepalive is enabled, got %d", c.Plugin.WebSocket.Keepalive.PongTimeoutSecs)
		}
		if c.Plugin.WebSocket.Keepalive.ReconnectAttempts < 0 {
			return errors.Newf("plugin.websocket.keepalive.reconnect_attempts must be >= 0, got %d", c.Plugin.WebSocket.Keepalive.ReconnectAttempts)
		}
	}

	// Embeddings intervals: nil = not scheduled (default), must be positive when set
	if c.Embeddings.ReclusterIntervalSeconds != nil && *c.Embeddings.ReclusterIntervalSeconds <= 0 {
		return errors.Newf("embeddings.recluster_interval_seconds must be > 0 when set, got %d (omit to disable)", *c.Embeddings.ReclusterIntervalSeconds)
	}
	if c.Embeddings.ReprojectIntervalSeconds != nil && *c.Embeddings.ReprojectIntervalSeconds <= 0 {
		return errors.Newf("embeddings.reproject_interval_seconds must be > 0 when set, got %d (omit to disable)", *c.Embeddings.ReprojectIntervalSeconds)
	}
	if c.Embeddings.ClusterLabelIntervalSeconds != nil && *c.Embeddings.ClusterLabelIntervalSeconds <= 0 {
		return errors.Newf("embeddings.cluster_label_interval_seconds must be > 0 when set, got %d (omit to disable)", *c.Embeddings.ClusterLabelIntervalSeconds)
	}

	// Front doors. A door that cannot work is refused where am.toml is
	// read, rather than at the moment somebody arrives at it. Whether the rp id
	// covers its origins is the browser's rule and is checked where the relying
	// party is built, so it is asked once and not restated here.
	for namespace, configuredDoor := range c.Auth.Door {
		if namespace == "" {
			return errors.New("auth.door has an entry with no namespace, which is a door onto nothing")
		}
		// The key is the slug the door reaches its namespace by, never the
		// namespace's own name — the store keeps "Clean" and the door says
		// "clean". A key that is not its own slug reaches nothing.
		if namespace != slug.Of(namespace) {
			return errors.Newf("auth.door.%s must be written %s — a door's key is the slug it reaches its namespace by, and the namespace keeps its own name",
				namespace, slug.Of(namespace))
		}
		if configuredDoor.RPID == "" {
			return errors.Newf("auth.door.%s needs an rp_id — a door is a relying party of its own, and origins %v are not one web origin to take its host from", namespace, configuredDoor.Origins)
		}
		if len(configuredDoor.Origins) == 0 {
			return errors.Newf("auth.door.%s names no origins, so nothing reaches it", namespace)
		}
	}

	// Sentry: an unreadable min_level would silently ship nothing or everything,
	// and either one is found out later, somewhere else. It is refused at load.
	if c.Sentry.DSN != "" {
		if !KnownSentryLevels[c.Sentry.MinLevel] {
			return errors.Newf("sentry.min_level must be one of [debug, info, warn, error], got %q", c.Sentry.MinLevel)
		}
		if !strings.HasPrefix(c.Sentry.DSN, "https://") && !strings.HasPrefix(c.Sentry.DSN, "http://") {
			return errors.New("sentry.dsn must be the ingest URL Sentry gives for the project")
		}
		if c.Sentry.FlushSeconds < 0 {
			return errors.Newf("sentry.flush_seconds must be >= 0, got %d", c.Sentry.FlushSeconds)
		}
		// A share outside 0..1 is a number the SDK reads as a probability and
		// the operator meant as a count. Refused here rather than discovered
		// from an empty Trace Explorer.
		if c.Sentry.TracesSampleRate < 0 || c.Sentry.TracesSampleRate > 1 {
			return errors.Newf("sentry.traces_sample_rate must be between 0 and 1, got %f", c.Sentry.TracesSampleRate)
		}
	}

	// The node's own report (ADR-042): omit for weekly, 0 is never.
	if c.Mail.Report.IntervalSeconds != nil && *c.Mail.Report.IntervalSeconds < 0 {
		return errors.Newf("mail.report.interval_seconds must be >= 0 when set, got %d (0 is never, omit for weekly)", *c.Mail.Report.IntervalSeconds)
	}

	return nil
}

// validateProviders reads one set of operator-registered OAuth clients. The
// node has one set and every door may have its own, so where they are found
// is the only thing that differs and `at` is what says which.
func validateProviders(at string, p ProviderConfig) error {
	if err := validateOAuthClient(at+".google", p.Google.ClientID, p.Google.ClientSecretRef); err != nil {
		return err
	}
	if err := validateGitHubApp(at+".github", p.GitHub); err != nil {
		return err
	}
	if err := validateAzureClient(at+".azure", p.Azure); err != nil {
		return err
	}
	return validateAppleClient(at+".apple", p.Apple)
}

// 「[Opus 5.6] validateAzureClient holds Azure to both or neither, and the tenant to the GUID」
// 「[Opus 5.6] as Microsoft writes it in a token: the two are compared as they stand.」
func validateAzureClient(at string, a AzureClientConfig) error {
	if (a.ClientID == "") != (a.TenantID == "") {
		return errors.Newf("%s needs both client_id and tenant_id, or neither", at)
	}
	if a.TenantID == "" {
		return nil
	}
	tenant, err := uuid.Parse(a.TenantID)
	if err != nil {
		return errors.Wrapf(err, "%s.tenant_id is the tenant's GUID, got %q", at, a.TenantID)
	}
	if tenant.String() != a.TenantID {
		return errors.Newf("%s.tenant_id must be written %s, got %q", at, tenant, a.TenantID)
	}
	return nil
}

// validateApns holds the node's way to a phone to all four or nothing: a key
// with no app to reach, or an app with no key, reaches no phone and says
// nothing of it until a notification is due. The key is named, never written:
// am.toml is read by more than the node.
func validateApns(a ApnsConfig) error {
	given := 0
	for _, field := range []string{a.BundleID, a.KeyID, a.TeamID, a.PrivateKeyRef} {
		if field != "" {
			given++
		}
	}
	if given != 0 && given != 4 {
		return errors.New("apns needs bundle_id, key_id, team_id and private_key together, or none of them")
	}
	if err := secretref.Validate(a.PrivateKeyRef); err != nil {
		return errors.Wrap(err, "apns.private_key is invalid")
	}
	return nil
}

// validateGitHubApp holds the key to the App it signs for: the JWT names the
// App by its client_id.
func validateGitHubApp(at string, g GitHubAppConfig) error {
	if err := validateOAuthClient(at, g.ClientID, g.ClientSecretRef); err != nil {
		return err
	}
	if g.PrivateKeyRef != "" && g.ClientID == "" {
		return errors.Newf("%s.private_key needs the App's client_id", at)
	}
	if err := secretref.Validate(g.PrivateKeyRef); err != nil {
		return errors.Wrapf(err, "%s.private_key is invalid", at)
	}
	return nil
}

// validateAppleClient holds Apple to all four or nothing. The secret is minted
// from the team, the key id and the key, so any one missing is a provider
// that gets drawn and then cannot sign.
func validateAppleClient(at string, a AppleClientConfig) error {
	given := 0
	for _, field := range []string{a.ClientID, a.TeamID, a.KeyID, a.PrivateKeyRef} {
		if field != "" {
			given++
		}
	}
	if given != 0 && given != 4 {
		return errors.Newf("%s needs client_id, team_id, key_id and private_key together, or none of them", at)
	}
	if err := secretref.Validate(a.PrivateKeyRef); err != nil {
		return errors.Wrapf(err, "%s.private_key is invalid", at)
	}
	return nil
}

func validateOAuthClient(at, clientID, secretRef string) error {
	if (clientID == "") != (secretRef == "") {
		return errors.Newf("%s needs both client_id and client_secret, or neither", at)
	}
	if err := secretref.Validate(secretRef); err != nil {
		return errors.Wrapf(err, "%s.client_secret is invalid", at)
	}
	return nil
}

// NodeAgentModel reports whether model may be the Node Agent: Opus or Fable,
// by Claude's full name, after the provider a gateway prefixes it with.
// "any model that isn't Opus or Fable shouldn't be allowed to be NODE agent"
func NodeAgentModel(model string) bool {
	id := model[strings.LastIndex(model, "/")+1:]
	return strings.HasPrefix(id, "claude-opus-") || strings.HasPrefix(id, "claude-fable-")
}
