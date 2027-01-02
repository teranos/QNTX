package config

// Config represents the core QNTX configuration
type Config struct {
	Storage    StorageConfig    `mapstructure:"storage"`
	Server     ServerConfig     `mapstructure:"server"`
	Auth       AuthConfig       `mapstructure:"auth"`
	Pulse      PulseConfig      `mapstructure:"pulse"`
	LLM        LLMConfig        `mapstructure:"llm"`
	Code       CodeConfig       `mapstructure:"code"`
	Ax         AxConfig         `mapstructure:"ax"`
	Plugin     PluginConfig     `mapstructure:"plugin"`
	Embeddings EmbeddingsConfig `mapstructure:"embeddings"`
	Watcher    WatcherConfig    `mapstructure:"watcher"`
	Fetch      FetchConfig      `mapstructure:"fetch"`
	Mail       MailConfig       `mapstructure:"mail"`
	Usage      UsageConfig      `mapstructure:"usage"`
	Sentry     SentryConfig     `mapstructure:"sentry"`
	Apns       ApnsConfig       `mapstructure:"apns"`
	Node       NodeConfig       `mapstructure:"node"`
	Nodes      NodesConfig      `mapstructure:"nodes"`
	Laye       LayeConfig       `mapstructure:"laye"`
	RNS        RNSConfig        `mapstructure:"rns"`
	Agent      AgentConfig      `mapstructure:"agent"`
	Collected  CollectedConfig  `mapstructure:"collected"`
	Etcd       EtcdConfig       `mapstructure:"etcd"`
	NATS       NATSConfig       `mapstructure:"nats"`
	Files      FilesConfig      `mapstructure:"files"`

	// said is the keys something said, recorded as the config is read.
	said map[string]bool
}

// "isnt the right framing to think of etcd another place where attestations can go? while QNTX holds it durably?"

// 「[Opus 5.5] EtcdConfig names the etcd the node puts each attestation it
// 「[Opus 5.5] creates into, for the window ats-etcd keeps. Empty endpoint: no window.」」
type EtcdConfig struct {
	Endpoint string `mapstructure:"endpoint"`
	// "names and collections and just smaller things, messages say's status"
	// User is the etcd user the node asks as, whose role reaches only the keys
	// it keeps; PasswordFile holds its password. Empty asks as nobody.
	User         string `mapstructure:"user"`
	PasswordFile string `mapstructure:"password_file"`
}

// "everything QNTX does that NATS could do instead"
//
// "should be done by NATS, and not QNTX"
//
// 「[Opus 5.6] NATSConfig names the NATS the node asks its peers over, and answers them on, with its」
// 「[Opus 5.6] own key. Empty: peers are asked over HTTP.」
type NATSConfig struct {
	URL string `mapstructure:"url"`
}

// "and have a read on everything"
// FilesConfig is what the node does with the files it holds. ReadWith names
// the provider that reads its pictures at night, e.g. "gaze"; empty reads none.
type FilesConfig struct {
	ReadWith string `mapstructure:"read_with"`
	// "to me it feels like k should own my Media Assets"
	// LetGoOnceBrought removes this node's copy of a file once the peer it was
	// meant for holds the same bytes. Off: every copy stays.
	LetGoOnceBrought bool `mapstructure:"let_go_once_brought"`
}

// AgentConfig is the agents this node runs (ADR-048).
// "「[Opus 5.5] and as a human i can dial it」"
// 「[Opus 5.5] CollectedConfig dials how long what an agent says to another waits on this」
// 「[Opus 5.5] node before it is delivered.」
type CollectedConfig struct {
	Wait string `mapstructure:"wait"` // A Go duration, for every model alike: "0s" delivers at the next look. Empty = each model's own wait (Sonnet 30m, Opus 3h, Fable 6h).
}

type AgentConfig struct {
	Root NodeAgentConfig `mapstructure:"root"`
	// 「[Fable 5.2] Ground is where mycelia puts ground on this machine: the path its pbt names. Each agent」
	// 「[Fable 5.2] runs under the ground put there, and the node compiles none.」
	Ground string `mapstructure:"ground"`
	// "herdr-core is something that has been getting worked on and is something i want Mycelia to deploy on every machine as well"
	//
	// 「[Opus 5.6] HerdrCore is where mycelia puts herdr-core on this machine, as Ground is for ground: the node runs」
	// 「[Opus 5.6] the one put there, and fetches none.」
	HerdrCore string `mapstructure:"herdr_core"`
	// "I can write what governs the agents myself, in my Obsidian, as pbt, and it reaches them without any agent in between."
	//
	// 「[Opus 5.6] Controls is the repository, as owner/repo, whose controls/*.pbt on its default branch govern every」
	// 「[Opus 5.6] agent this node runs under ground. Empty, and the node gives them none. As」
	// 「[Opus 5.6] owner/repo/folder it is the controls/ in that folder.」
	Controls string `mapstructure:"controls"`
}

// "Let's say that I don't like how it's putting Claude on a pedestal."

// 「[Opus 5.5] NodeAgentConfig names the Node Agent: QNTX itself as ROOT talks to
// it, in each harness am.toml names it in, none above another. Nothing stands in
// for a model or an effort.」
type NodeAgentConfig struct {
	// 「[Opus 5.5] Claude is how it runs in Claude Code.」
	Claude ClaudeConfig `mapstructure:"claude"`
	// Pi is the other harness it runs in, from the Pi element (ADR-048).
	Pi PiConfig `mapstructure:"pi"`
	// "Codex Agent runtime as another first class citizen in QNTX besides Claude"
	Codex CodexConfig `mapstructure:"codex"`
	// "wiring it into node and namespace config as an actual harness"
	Agy AgyConfig `mapstructure:"agy"`

	// "the Node Agent system prompt"
	// "should live with the Node repo"
	// "I NEED TO BE ABLE TO EDIT SYSTEM PROMPTS IN MY OBSIDIAN"
	// 「[Opus 5.5] Instructions is what this node tells its Node Agent, in every harness:」
	// 「[Opus 5.5] a file, by its absolute path, or else a note in the vault, by its place」
	// 「[Opus 5.5] in it. QNTX says what the Node Agent is; the node says the rest.」
	Instructions string `mapstructure:"instructions"`

	// 「[Opus 5.5] Moved is Claude Code as am.toml named it before
	// [agent.root.claude]: read as Claude when that is not named, and said
	// where it moved (MovedKeys).」
	Moved ClaudeConfig `mapstructure:",squash"`

	movedKeys  []string // the keys of Moved am.toml said
	unreadKeys []string // the effortKeys am.toml still says
	folded     bool     // Moved is read as Claude
}

// 「[Opus 5.5] ClaudeConfig names how the Node Agent runs in Claude Code. A node
// that names no model does not run it there.」
type ClaudeConfig struct {
	Model    string `mapstructure:"model"` // The Claude model it is, by its full name.
	TokenRef string `mapstructure:"token"` // ssm:// or env: reference to the Claude plan token — a literal is rejected
	// Mode is the permission mode it runs in when whoever speaks to it names
	// none, and Allow the tools it may use without being asked, by Claude
	// Code's own names for them.
	Mode  string   `mapstructure:"permission_mode"`
	Allow []string `mapstructure:"allow"`
}

// 「[Opus 5.5] Named reports whether am.toml names Claude Code for the Node Agent.」
func (c ClaudeConfig) Named() bool {
	return c.Model != "" || c.TokenRef != "" || c.Mode != "" || len(c.Allow) > 0
}

// 「[Fable 5.2, Opus 5.5] The owner, after effort low was banned from the node:」
//
// "Remove the ability to set it via am.toml"
//
// 「[Opus 5.5] effortKeys is each key am.toml once set an effort by. The node reads none of
// them: the Node Agent runs at effort.Node. One still named is said and left unread.」
var effortKeys = []string{"agent.root.effort", "agent.root.claude.effort", "agent.root.pi.thinking"}

// 「[Opus 5.5] movedClaudeKeys is each key Claude Code was named by under
// [agent.root], before it had [agent.root.claude].」
var movedClaudeKeys = []string{"model", "token", "permission_mode", "allow"}

// 「[Opus 5.5] foldMovedClaude reads Claude Code named the old way, under
// [agent.root] itself, as [agent.root.claude], and keeps which keys moved so
// the node says so. Named both ways, [agent.root.claude] stands and Validate
// refuses the rest.」
func (c *Config) foldMovedClaude(isSet func(string) bool) {
	root := &c.Agent.Root
	root.unreadKeys = nil
	for _, key := range effortKeys {
		if isSet(key) {
			root.unreadKeys = append(root.unreadKeys, key)
		}
	}
	root.movedKeys = nil
	for _, key := range movedClaudeKeys {
		if isSet("agent.root." + key) {
			root.movedKeys = append(root.movedKeys, "agent.root."+key)
		}
	}
	if len(root.movedKeys) > 0 && !root.Claude.Named() {
		root.Claude = root.Moved
		root.folded = true
	}
}

// 「[Opus 5.5] MovedKeys is each key am.toml named Claude Code by the old way,
// under [agent.root] itself. Read as [agent.root.claude.*] until moved there.」
func (r NodeAgentConfig) MovedKeys() []string {
	return r.movedKeys
}

// 「[Opus 5.5] UnreadKeys is each effort key am.toml still says, which the node does not read.」
func (r NodeAgentConfig) UnreadKeys() []string {
	return r.unreadKeys
}

// 「[Opus 5.5] AgyConfig turns the Node Agent on in agy. It runs as the node's own identity at」
// 「[Opus 5.5] Google Cloud, which spends what that identity's project spends, so a node that」
// 「[Opus 5.5] names no model does not run it.」
type AgyConfig struct {
	Model string `mapstructure:"model"` // The model: the value of agy's session option model, as gemini-3.8-flash.
}

// 「[Opus 5.5] Named reports whether am.toml names agy for the Node Agent.」
func (a AgyConfig) Named() bool {
	return a.Model != ""
}

// CodexConfig names how the Node Agent runs in codex. A node that names no
// model runs it without codex.
type CodexConfig struct {
	Model string `mapstructure:"model"` // The model, by the id the gateway knows it as.
	// Gateway is where every model call codex makes goes, over OpenAI's
	// Responses API, the only wire codex speaks: a plugin on this node by its
	// name, asked with the agent's DID, which the door admits.
	Gateway string `mapstructure:"gateway"`
	// Sandbox is codex's own: read-only or workspace-write.
	Sandbox string `mapstructure:"sandbox"`
}

// 「[Opus 5.5] CodexSandboxes is each sandbox codex runs in, as codex names them.」
var CodexSandboxes = []string{"read-only", "workspace-write"}

// Named reports whether am.toml names codex for the Node Agent.
func (c CodexConfig) Named() bool {
	return c.Model != "" || c.Gateway != ""
}

// PiConfig names how the Node Agent runs in Pi. A node that names no model
// does not run it in Pi.
type PiConfig struct {
	Model string `mapstructure:"model"` // The model, by the id the gateway knows it as.
	// Gateway is the plugin whose /v1 answers OpenAI's chat completions, and
	// which every model call Pi makes goes through.
	Gateway string `mapstructure:"gateway"`
}

// Named reports whether am.toml names Pi for the Node Agent.
func (p PiConfig) Named() bool {
	return p.Model != "" || p.Gateway != ""
}

// ThinkingLevels is every thinking level Pi runs at, as its own --thinking
// names them.
var ThinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// 「[Opus 5.5] Named reports whether am.toml names a Node Agent at all: in any
// harness, Claude Code no more than the others.」
func (r NodeAgentConfig) Named() bool {
	return r.Claude.Named() || r.Pi.Named() || r.Codex.Named() || r.Agy.Named()
}

// PermissionModes is every permission mode Claude Code runs in, as its own
// --permission-mode names them.
var PermissionModes = []string{"acceptEdits", "auto", "bypassPermissions", "manual", "dontAsk", "plan"}

// NodeConfig is what the node says of itself, through am node. Empty says
// nothing: no name is made up for a node that was not given one.
type NodeConfig struct {
	Name        string `mapstructure:"name"`        // What the node is called.
	Description string `mapstructure:"description"` // What the node is for, in words.
	// "right, some f42d and a laptop node, are in a sense the same, they are both ephemeral"
	// "a node will say so about itself"
	// 「[Opus 5.5] Ephemeral is a node that comes and goes, as its use expects: its being」
	// 「[Opus 5.5] away is no failure, here or on the primary's row.」
	Ephemeral bool `mapstructure:"ephemeral"`
}

// NodesConfig is the other nodes this one knows. A node with neither stands on its own.
type NodesConfig struct {
	// Primary is the primary node's origin (e.g. "https://api.example.com"),
	// on a peer of it: people log in there, and its tokens are accepted here.
	// While it is down this node keeps going, and nobody new logs in.
	Primary string       `mapstructure:"primary"`
	Peers   []PeerConfig `mapstructure:"peers"` // On the primary: its peers, one line each.
	// "just for clarification, the bytes dont go through Q to K but L to K right?"
	// Direct is, on a peer, where it reaches another peer itself, by the name
	// the primary calls it: k = "http://k.example.net:8770". What it brings
	// there goes that way and not by the primary.
	Direct map[string]string `mapstructure:"direct"`
}

// "LAYE IN FRONT OF QNTX"

// LayeConfig is the laye in front of this node, apart from it: its settings
// are laye's own. Empty is no laye in front.
type LayeConfig struct {
	DID string `mapstructure:"did"` // laye's did:key, which carries a session to this node.
	// Origin is where laye answers. What a connector says to a session is
	// handed there, and collected by laye. Empty, the node keeps it.
	Origin string `mapstructure:"origin"`
	// "yes, because I should be running on my laye, me being myself as my own operator with my own agents."
	// 「[Opus 5.6] Person is where the laye of this node's own person answers: what is said to an agent here is」
	// 「[Opus 5.6] collected there. Empty, the laye at origin collects it.」
	Person string `mapstructure:"person"`
	// "i see, first of all, that should be me, and second of all, LGI also should get one, but it should be it's own namespace"
	// 「[Opus 5.6] Namespaces is the laye of each namespace that has its own, by where it answers.」
	Namespaces map[string]string `mapstructure:"namespaces"`
}

// "this will need to be a QNTX Signum, so very likely is that Agents would actually bbe using that more than the actual D cli, but the cli is still usefull for reference i would say"

// 「[Opus 5.5] RNSConfig is the remote-notification-service the rns signum asks」
// 「[Opus 5.5] (teranos/ios-common proto/rns/v1/rns.proto). Empty, the signum refuses.」
type RNSConfig struct {
	// 「[Opus 5.5] Origin is where the service answers, and the audience each call is signed for.」
	Origin string `mapstructure:"origin"`
}

// PeerConfig is one peer of the primary.
type PeerConfig struct {
	Name string `mapstructure:"name"` // What it is called here.
	DID  string `mapstructure:"did"`  // Its did:key, which it signs as.
	// Namespaces are the ones it serves, and the primary keeps that each lives
	// there: the tokens it is told about act in one of them.
	Namespaces    []string `mapstructure:"namespaces"`
	Origin        string   `mapstructure:"origin"`         // Where it answers.
	ReturnAddress string   `mapstructure:"return_address"` // Where its people are sent back to, + /auth/elsewhere/back.
}

// ApnsConfig is how the node reaches a phone through Apple: the app it reaches
// and the team's APNs auth key. The key itself is kept where secrets are kept
// and named here, as the identity providers' keys are. See internal/secretref.
type ApnsConfig struct {
	BundleID string `mapstructure:"bundle_id"` // The app's bundle id, which is the topic a notification is sent to.
	KeyID    string `mapstructure:"key_id"`    // The id Apple gave the key.
	TeamID   string `mapstructure:"team_id"`   // The Apple Developer team's id.
	// PrivateKeyRef names the .p8 as Apple gave it: ssm:///path or env:VAR. Empty = the node reaches no phone.
	PrivateKeyRef string `mapstructure:"private_key"`
	// Development is whether the app the phones run was built for development:
	// Apple takes its tokens at another host, and refuses them at the one a
	// TestFlight or App Store build is reached at.
	Development bool `mapstructure:"development"`
}

// SentryConfig points the node's logs at a Sentry project.
//
// The console and the log file are for whoever is at the machine. This is for
// when nobody is: it ships what the global logger already writes, so nothing about
// where a log is written changes when it is turned on.
//
// An empty DSN is off. Every other field here is read only when one is set.
type SentryConfig struct {
	DSN          string `mapstructure:"dsn"`           // Where logs go. Empty = nothing is shipped. A DSN is an ingest key, not a secret: it can only write, and it is meant to travel with the build.
	Environment  string `mapstructure:"environment"`   // Which node this is, in Sentry's own vocabulary (e.g. "production", "laptop"). Empty = Sentry reads SENTRY_ENVIRONMENT, then nothing.
	ServerName   string `mapstructure:"server_name"`   // Names the node inside the environment. Empty = the hostname.
	MinLevel     string `mapstructure:"min_level"`     // Lowest level that leaves the process: debug, info, warn, error. Below it stays local.
	FlushSeconds int    `mapstructure:"flush_seconds"` // How long the process waits at exit for the batch to drain.
	Debug        bool   `mapstructure:"debug"`         // Print what the SDK is doing to stderr. Answers "did it leave" without guessing.

	// TracesSampleRate is the share of job executions shipped as spans, 0 to 1.
	// A span carries a duration as a number, which is what makes "is this
	// handler getting slower" a question with an answer; a log line carries it
	// as prose. 0 ships none. 1 ships all.
	TracesSampleRate float64 `mapstructure:"traces_sample_rate"`

	// Reading back what the node shipped, for the weekly report (ADR-042), through the Sentry MCP server the
	// node consumes, named sentry (mcp connect): "the node gives Agents access to the MCP of Sentry". No token:
	// "ADR-025 is DEAD ok?" All three, or the report says which is missing and leaves Sentry out.
	API          string `mapstructure:"api"`          // The region the organization lives in (e.g. "https://de.sentry.io")
	Organization string `mapstructure:"organization"` // The organization's slug
	Project      string `mapstructure:"project"`      // The project's slug or id

	// 「[Opus 5.6] Plan is the plan the organization is on, as the table at https://sentry.io/pricing names it: how many」
	// 「[Opus 5.6] errors and spans it holds is read there (server/sentry_plan.go). Empty is SentryPlanFree.」
	Plan string `mapstructure:"plan"`

	// "QNTX can distribute error sentry projects because everything gets sent there anyways"
	// 「[Opus 5.5] Projects is the DSN of each source's own project; a source not in it goes to dsn (sentry_projects.go).」
	Projects map[string]string `mapstructure:"projects"`
	// "Set daily limit of 100 errors for the island per day owned by QNTX"
	// 「[Opus 5.5] PerDay is the most errors a project takes in a UTC day, by the name am.toml gives it (SentryProjects),」
	// 「[Opus 5.5] over SentryPerDayDefault; 0 is none.」
	PerDay map[string]int `mapstructure:"per_day"`
}

// LLMConfig configures LLM request queuing and rate limiting at the core routing layer.
type LLMConfig struct {
	MaxConcurrent     int `mapstructure:"max_concurrent"`       // Max simultaneous provider calls (default: 1)
	MaxCallsPerMinute int `mapstructure:"max_calls_per_minute"` // Rate limit across all callers (default: 60)
	MaxQueueDepth     int `mapstructure:"max_queue_depth"`      // Max waiting requests before rejection; 0 queues nobody (default: 20)
	CooldownSeconds   int `mapstructure:"cooldown_seconds"`     // Pause between inference runs (default: 3)
}

// FetchConfig configures the FetchService gRPC server (HTTP GET on behalf of plugins).
type FetchConfig struct {
	MaxRequestsPerWindow int `mapstructure:"max_requests_per_window"` // Max requests per window (default: 100)
	WindowSeconds        int `mapstructure:"window_seconds"`          // Rolling window duration in seconds (default: 300 = 5 min)
	PulseIntervalSeconds int `mapstructure:"pulse_interval_seconds"`  // Stats logging interval in seconds (default: 30)
}

// MailConfig configures the MailService: mail to a User on a plugin's behalf (ADR-041).
type MailConfig struct {
	From   string           `mapstructure:"from"` // The address every mail is sent from (e.g. "Garden <mail@garden.test>"). Omitted = system@ auth.rp_id. Empty = no mail is sent, and a send says why.
	SES    MailSESConfig    `mapstructure:"ses"`
	Report MailReportConfig `mapstructure:"report"`
}

// 「[Opus 5.6] UsageConfig is whose cost the Usage element says beside Google's, which ROOT connects by a press.」
type UsageConfig struct {
	AWS        UsageAWSConfig        `mapstructure:"aws"`
	Azure      UsageAzureConfig      `mapstructure:"azure"`
	Google     UsageGoogleConfig     `mapstructure:"google"`
	Cloudflare UsageCloudflareConfig `mapstructure:"cloudflare"`
}

// "and i wish Cloudflare has a usage section in QNTX Usage, becaseu this isnt working for me"
// 「[Opus 5.6] UsageCloudflareConfig is the account at Cloudflare, on its free plan, whose limits Usage shows. The token may」
// 「[Opus 5.6] Account Analytics: Read, and nothing else. No account named, Cloudflare is not in Usage.」
type UsageCloudflareConfig struct {
	Account  string `mapstructure:"account"`
	TokenRef string `mapstructure:"token"` // ssm:// or env: reference — a literal is rejected
}

// 「[Opus 5.6] UsageGoogleConfig is each project at Google whose traffic Usage shows. The node's service account may」
// 「[Opus 5.6] roles/monitoring.viewer there. What Google costs is connected by ROOT's press, and needs nothing here.」
type UsageGoogleConfig struct {
	Net []string `mapstructure:"net"`
}

// 「[Opus 5.6] UsageAWSConfig is the budget at AWS holding the month's cost and its limit, read with the host's own」
// 「[Opus 5.6] credentials, which may budgets:ViewBudget. No budget named, AWS is not in Usage.」
type UsageAWSConfig struct {
	Account string `mapstructure:"account"` // The 12 digits of the account the budget is in.
	Budget  string `mapstructure:"budget"`  // The budget's name (e.g. "monthly").
	Name    string `mapstructure:"name"`    // What Usage calls who is billed. Omit = the account.
	// 「[Fable 5.2] Bucket is where teranos/aws-cost-monitoring-service writes each day's cost, and Region where that bucket is;」
	// 「[Fable 5.2] the host's credentials may s3:GetObject and s3:ListBucket on it. Left out, a day and a week are not counted.」
	Bucket string `mapstructure:"bucket"`
	Region string `mapstructure:"region"`
}

// 「[Opus 5.6] UsageAzureConfig is the subscription at Azure and the identity there that trusts this node's issuer, with」
// 「[Opus 5.6] Reader and Cost Management Reader on it. No subscription named, Azure is not in Usage.」
type UsageAzureConfig struct {
	Tenant       string `mapstructure:"tenant"`
	Client       string `mapstructure:"client"`
	Subscription string `mapstructure:"subscription"`
}

// MailReportConfig is the node's own report to the ROOT User (ADR-042).
type MailReportConfig struct {
	IntervalSeconds *int `mapstructure:"interval_seconds"` // How often it is sent. Omit = weekly (604800). 0 = never.
}

// MailSESConfig is Amazon SES as the mail service's transport. Credentials come
// from the AWS default chain, as they do for SSM and S3.
type MailSESConfig struct {
	Enabled bool   `mapstructure:"enabled"` // Send through SES (default: false). Off, no mail is sent, and a send says why.
	Region  string `mapstructure:"region"`  // The region the SES account sends from. Empty = the AWS default chain's region.
}

// WatcherConfig configures the watcher engine
type WatcherConfig struct {
	MaxFiresPerSecond int `mapstructure:"max_fires_per_second"` // Default rate limit for new watchers (default: 3)
}

// AuthConfig configures biometric authentication (WebAuthn)
type AuthConfig struct {
	Enabled            bool                  `mapstructure:"enabled"`              // Enable biometric auth gate (default: false)
	SessionExpiryHours int                   `mapstructure:"session_expiry_hours"` // Session lifetime in hours (default: 168, seven days)
	RPID               string                `mapstructure:"rp_id"`                // WebAuthn Relying Party ID — the domain (e.g. "qntx.example.com"). Empty = "localhost" fallback for dev. Required when server.bind_address is non-loopback and auth.enabled is true.
	RPOrigins          []string              `mapstructure:"rp_origins"`           // WebAuthn Relying Party origins — full URLs (e.g. ["https://qntx.example.com"]). Omitted = ["https://" + rp_id]. Empty, or rp_id empty or "localhost" = loopback URLs derived from server.port / server.frontend_port. These are the door onto "default", so an app's scheme ("qntx://door") belongs here as well; it is a return address, and the relying party never sees it.
	RootIdentities     []string              `mapstructure:"root_identities"`      // Identities with full access. Either a did:key (a public key — the signature proves possession) or a provider account URL, which requires a binding signed by one of binding_signers. Empty = no identity may log in this way. Required when server.bind_address is non-loopback and auth.enabled is true.
	BindingSigners     []string              `mapstructure:"binding_signers"`      // Hex ed25519 public keys whose signature on an account binding is trusted. A binding carries its own signer, so without this list any peer can claim any account.
	PublicOrigin       string                `mapstructure:"public_origin"`        // The origin this node answers on (e.g. "https://api.example.com"), used to build the provider ceremony's redirect_uri. This is the API origin, not rp_origins, which is where the page is. Left out, this machine's loopback origin; it is never read off a request.
	Provider           ProviderConfig        `mapstructure:"provider"`             // Per-provider credentials the operator holds. A provider absent here is one that needs nothing: Mastodon registers its own app mid-ceremony, atproto spends a password the person types.
	Grants             []GrantConfig         `mapstructure:"grants"`               // Keys admitted while listed, each in the namespaces it names. Empty = none.
	Words              []WordsConfig         `mapstructure:"words"`                // WRITE and READ lines ROOT says here rather than in the store (ADR-034): what a role may say, while listed. Empty = none.
	Reach              []ReachConfig         `mapstructure:"reach"`                // REACH lines ROOT says here rather than in the store (ADR-039): which roles reach a path, while listed. A line ROOT writes in the store about the same path and role outranks it. Empty = none.
	Door               map[string]DoorConfig `mapstructure:"door"`                 // Front doors, keyed by the slug of the namespace behind each — the name lowercased, because a TOML key arrives lowercase and a namespace keeps the name it was created with. A namespace absent here has no door, which is every namespace today. rp_id and rp_origins above are the door onto "default" and are not repeated here.
}

// 「[Opus 5.5] GrantConfig is one key auth.grants admits, as nodes.peers names a peer: its」
// 「[Opus 5.5] did:key and the namespaces it acts in. It is a live grant while its line」
// 「[Opus 5.5] stands, and striking the line ends it.」
type GrantConfig struct {
	Label      string   `mapstructure:"label"`      // What it is called here: the label roles are granted to.
	DID        string   `mapstructure:"did"`        // Its did:key, which it signs as.
	Namespaces []string `mapstructure:"namespaces"` // Where it acts.
	// 「[Opus 5.5] Roles its label holds in each of those namespaces, said by ROOT the way」
	// 「[Opus 5.5] a grant line in the store is (ADR-034): guest1 is GROUND of fleetingmem.」
	Roles []string `mapstructure:"roles"`
}

// 「[Opus 5.5] WordsConfig is one WRITE or READ line ROOT says in am.toml, read out loud」
// 「[Opus 5.5] as the store's are: WRITE is * of GROUND. It stands while listed.」
type WordsConfig struct {
	Write []string `mapstructure:"write"` // The words the roles may write: a predicate, a prefix ending in a colon, or *.
	Read  []string `mapstructure:"read"`  // The words the roles may read.
	Of    []string `mapstructure:"of"`    // The roles the line is about.
	All   bool     `mapstructure:"all"`   // By all on the READ line: everyone's rows, not only the reader's own.
}

// 「[Opus 5.5] ReachConfig is one REACH line ROOT says in am.toml, read as the store's are:」
// 「[Opus 5.5] REACH is '/a2a/' of GROUND. It stands while listed.」
type ReachConfig struct {
	Paths []string `mapstructure:"paths"` // What the line is about: paths, as the tablet and the store's lines name them.
	To    []string `mapstructure:"to"`    // The roles that reach them.
}

// DoorConfig is one front door: a domain people arrive at, and the namespace
// they arrive in.
//
// A passkey belongs to the domain it was made at, so a door is a relying party
// of its own. The rp id must be a registrable domain suffix of every origin
// under it — the browser's rule, which is why one rp id can stand behind
// several hostnames and a door with several origins is still one door.
type DoorConfig struct {
	RPID    string   `mapstructure:"rp_id"`   // WebAuthn Relying Party ID for this door — the domain (e.g. "garden.test"). Omitted with one web origin = that origin's host.
	Origins []string `mapstructure:"origins"` // Full URLs a browser reaches this door at (e.g. ["https://portal.garden.test"]). Where the page is, never where the API answers. An app's own scheme ("clean://door") is an origin here too: a ceremony finished in Safari is sent back to it, and it is never a passkey origin, because no browser presents one for a scheme.
	// Provider is this door's own OAuth clients, same shape as the node's.
	// One client for the whole node means somebody arriving at a door sees a
	// consent screen named after the node rather than after the thing they came
	// to. A door that names none falls back to the node's.
	Provider ProviderConfig `mapstructure:"provider"`
}

// ProviderConfig holds what an identity provider cannot supply for itself.
//
// Google is the first: its OAuth client is registered by the operator, in the
// operator's Google account, and a node without one has no Google to offer.
// Apple is the second, and the App Store is why: an app offering Google has to
// offer Apple beside it.
type ProviderConfig struct {
	Google OAuthClientConfig `mapstructure:"google"` // Registered at console.cloud.google.com
	Apple  AppleClientConfig `mapstructure:"apple"`  // Registered at developer.apple.com: a Services ID with Sign in with Apple enabled, and a Sign in with Apple key
	GitHub GitHubAppConfig   `mapstructure:"github"` // Registered at github.com/settings/apps
	Azure  AzureClientConfig `mapstructure:"azure"`  // Registered at entra.microsoft.com, under App registrations
}

// 「[Opus 5.6] AzureClientConfig is an app registration that trusts this node's issuer, and」
// 「[Opus 5.6] the one tenant whose accounts it signs in. No secret is kept. The tenant is its」
// 「[Opus 5.6] GUID and never common: that one admits every tenant there is, and whoever runs a」
// 「[Opus 5.6] tenant says what the accounts in it are called.」
type AzureClientConfig struct {
	ClientID string `mapstructure:"client_id"` // The Application (client) ID
	TenantID string `mapstructure:"tenant_id"` // The Directory (tenant) ID
}

// GitHubAppConfig is the GitHub App: the OAuth client its ceremony spends, and
// the private key that signs the JWT GitHub requires of a call the App makes
// as itself (ADR-043). The referenced value is the .pem GitHub hands out.
type GitHubAppConfig struct {
	OAuthClientConfig `mapstructure:",squash"`
	PrivateKeyRef     string `mapstructure:"private_key"` // ssm:// or env: reference to the .pem contents — a literal is rejected
}

// AppleClientConfig is what Apple hands an operator instead of a client
// secret: a key. The secret Apple's token endpoint wants is a JWT the node
// signs with that key, naming the team and the key, so all four are needed and
// three is nothing.
//
// PrivateKey names the key rather than being it, for the reason ClientSecret
// does on OAuthClientConfig. The referenced value is the .p8 file's contents,
// PEM, as downloaded.
type AppleClientConfig struct {
	ClientID      string `mapstructure:"client_id"`   // The Services ID (e.g. "nl.example.app.web"), which is what a web ceremony is registered under. Not the App ID, not the Team ID.
	TeamID        string `mapstructure:"team_id"`     // The 10-character Team ID, top right of the developer account
	KeyID         string `mapstructure:"key_id"`      // The 10-character Key ID of the Sign in with Apple key
	PrivateKeyRef string `mapstructure:"private_key"` // ssm:// or env: reference to the .p8 contents — a literal is rejected
}

// OAuthClientConfig is one OAuth client an operator registered. Every such
// console asks for the same two things and hands back the same two things, so
// one type says it once.
//
// ClientSecret names the secret rather than being it — am.toml ships as a
// world-readable SSM String parameter, so a literal here is already disclosed.
// See internal/secretref.
type OAuthClientConfig struct {
	ClientID        string `mapstructure:"client_id"`     // Public half of the client, as the provider's console issues it
	ClientSecretRef string `mapstructure:"client_secret"` // ssm:// or env: reference — a literal is rejected
}

// StorageConfig selects the storage backend and holds backend-specific config.
// See ADR-023 for the selection model.
type StorageConfig struct {
	Backend  string         `mapstructure:"backend"` // "sqlite" (default) or "parquet". Additional backends in subsequent ADRs.
	Sqlite   SqliteConfig   `mapstructure:"sqlite"`
	Parquet  ParquetConfig  `mapstructure:"parquet"`
	Postgres PostgresConfig `mapstructure:"postgres"`
}

// SqliteConfig configures the SQLite backend.
type SqliteConfig struct {
	Path                  string `mapstructure:"path"`
	BackupIntervalSeconds int    `mapstructure:"backup_interval_seconds"` // 0 = disabled, default 3600 (hourly)
}

// ParquetConfig configures the Parquet backend (see ADR-024).
// Location is a URL: "s3://bucket/prefix" (AWS Lightsail + S3 target)
// or "file:///path/to/dir" (development). No credentials field — AWS SDK's
// default chain resolves them.
type ParquetConfig struct {
	Location string `mapstructure:"location"`
	// 「[Opus 5.5] Namespaces this node serves because ROOT says so here: each one it does」
	// 「[Opus 5.5] not hold is created at start, owned by the first of auth.root_identities,」
	// 「[Opus 5.5] and given the storage named. One it holds is left as it stands.」
	Namespaces []NamespaceConfig `mapstructure:"namespaces"`
}

// 「[Opus 5.5] NamespaceConfig is one namespace storage.parquet.namespaces names.」
type NamespaceConfig struct {
	Name   string `mapstructure:"name"`   // As it is created.
	Record string `mapstructure:"record"` // Its storage: parquet or sqlite.
}

// PostgresConfig is this node's side of a namespace whose record is Postgres:
// the certificate the server is verified against. Which Postgres a namespace
// sends to is its own, in its ns.toml; a path on one machine is not.
type PostgresConfig struct {
	CA string `mapstructure:"ca"`
}

// ServerConfig configures the QNTX web server
type ServerConfig struct {
	Port           *int            `mapstructure:"port"`          // Server port: nil = default 8770, 0 is invalid (omit for default)
	BindAddress    string          `mapstructure:"bind_address"`  // Network interface to bind: "127.0.0.1" (default, local only) or "0.0.0.0" (all interfaces)
	FrontendPort   int             `mapstructure:"frontend_port"` // Frontend dev server port (default: 8820)
	AllowedOrigins []string        `mapstructure:"allowed_origins"`
	LogPath        string          `mapstructure:"log_path"`       // File log path when verbosity >= 2 (default: tmp/qntx.log)
	LogTheme       string          `mapstructure:"log_theme"`      // Color theme: gruvbox, everforest
	RateLimit      RateLimitConfig `mapstructure:"rate_limit"`     // Per-IP rate limiting
	PprofPort      int             `mapstructure:"pprof_port"`     // Port for /debug/pprof, always bound to 127.0.0.1 regardless of bind_address (default: 8771)
	NamespaceIdle  string          `mapstructure:"namespace_idle"` // A namespace no door named for this long rests, such as "1h"; unset, none rests. default and system never do.
}

// RateLimitConfig configures per-IP token bucket rate limits.
type RateLimitConfig struct {
	AuthRate    float64 `mapstructure:"auth_rate"`    // /auth/* requests per second (default: 2)
	AuthBurst   int     `mapstructure:"auth_burst"`   // /auth/* burst capacity (default: 5)
	WSRate      float64 `mapstructure:"ws_rate"`      // WebSocket upgrades per second (default: 2)
	WSBurst     int     `mapstructure:"ws_burst"`     // WebSocket burst capacity (default: 10)
	WriteRate   float64 `mapstructure:"write_rate"`   // POST/PUT/DELETE per second (default: 20)
	WriteBurst  int     `mapstructure:"write_burst"`  // Write burst capacity (default: 40)
	ReadRate    float64 `mapstructure:"read_rate"`    // GET per second (default: 60)
	ReadBurst   int     `mapstructure:"read_burst"`   // Read burst capacity (default: 120)
	PublicRate  float64 `mapstructure:"public_rate"`  // /health, static per second (default: 10)
	PublicBurst int     `mapstructure:"public_burst"` // Public burst capacity (default: 20)
	StaandRate  float64 `mapstructure:"staand_rate"`  // /s/ arrivals per second, per staand (default: 20)
	StaandBurst int     `mapstructure:"staand_burst"` // Per-staand arrival burst capacity (default: 40)
	OpenedRate  float64 `mapstructure:"opened_rate"`  // A plugin path a line opened to strangers, per caller per path per second (default: 1)
	OpenedBurst int     `mapstructure:"opened_burst"` // Its burst capacity (default: 1)
}

// PulseConfig configures the Pulse async job system (core infrastructure)
type PulseConfig struct {
	// Worker concurrency configuration
	Workers int `mapstructure:"workers"` // Number of concurrent job workers (default: 1)

	// Ticker configuration for scheduled job execution
	TickerIntervalSeconds int `mapstructure:"ticker_interval_seconds"` // How often to check for scheduled jobs (default: 1)
}

// CodeConfig configures the code review system
type CodeConfig struct {
	GitHub CodeGitHubConfig `mapstructure:"github"`
}

// CodeGitHubConfig configures GitHub integration for code review
type CodeGitHubConfig struct {
	Token string `mapstructure:"token"`
}

// AxConfig configures the attestation query system
type AxConfig struct {
	DefaultActor string `mapstructure:"default_actor"`
}

// PluginConfig configures the domain plugin system
type PluginConfig struct {
	Paths       []string              `mapstructure:"paths"`        // Plugin search paths (e.g., ["~/.qntx/plugins", "./plugins"])
	AccessToken []AccessTokenRef      `mapstructure:"access_token"` // One credential per forge host, for private plugin repos
	Runtime     PluginRuntimeConfig   `mapstructure:"runtime"`      // Runtime configuration
	WebSocket   PluginWebSocketConfig `mapstructure:"websocket"`    // WebSocket configuration
}

// AccessTokenRef points at the credential for one forge host.
//
// The host is a value, not a key. The config keyspace is dot-delimited, and
// every forge host contains a dot — as a key, "github.com" is indistinguishable
// from a nested table. Keeping it a value leaves nothing to split.
type AccessTokenRef struct {
	Host string `mapstructure:"host"` // Forge host, e.g. "github.com"
	Ref  string `mapstructure:"ref"`  // ssm:// or env: reference — a literal is rejected
}

// PluginRuntimeConfig configures plugin runtime environments
type PluginRuntimeConfig struct {
	TypeScriptRuntime string `mapstructure:"typescript_runtime"` // Path to TypeScript runtime (main.ts)
}

// PluginWebSocketConfig configures WebSocket keepalive behavior
type PluginWebSocketConfig struct {
	Keepalive PluginKeepaliveConfig `mapstructure:"keepalive"`
}

// PluginKeepaliveConfig configures WebSocket keepalive behavior. A node whose
// config does not enable it runs no keepalive; one that does names its ping
// interval and pong timeout, or is refused at load.
type PluginKeepaliveConfig struct {
	Enabled           bool `mapstructure:"enabled"`            // Run keepalive
	PingIntervalSecs  int  `mapstructure:"ping_interval_secs"` // Seconds between PING messages; required when enabled
	PongTimeoutSecs   int  `mapstructure:"pong_timeout_secs"`  // Seconds to wait for PONG; required when enabled
	ReconnectAttempts int  `mapstructure:"reconnect_attempts"` // Reconnect attempts on connection loss; 0 is none
}

// EmbeddingsConfig configures the embedding service for semantic search
type EmbeddingsConfig struct {
	Enabled                  bool     `mapstructure:"enabled"`                    // Enable embedding service (default: false)
	Path                     string   `mapstructure:"path"`                       // Path to ONNX model file
	Name                     string   `mapstructure:"name"`                       // Model identifier for metadata
	ClusterThreshold         float64  `mapstructure:"cluster_threshold"`          // Minimum similarity for cluster assignment (default: 0.5)
	ReclusterIntervalSeconds *int     `mapstructure:"recluster_interval_seconds"` // Pulse schedule interval for HDBSCAN re-clustering (nil = not scheduled, omit for default)
	ReprojectIntervalSeconds *int     `mapstructure:"reproject_interval_seconds"` // Pulse schedule interval for UMAP re-projection (nil = not scheduled, omit for default)
	MinClusterSize           int      `mapstructure:"min_cluster_size"`           // Minimum cluster size for HDBSCAN (default: 5)
	ClusterMatchThreshold    float64  `mapstructure:"cluster_match_threshold"`    // Cosine similarity threshold for stable cluster matching (default: 0.7)
	ProjectionMethods        []string `mapstructure:"projection_methods"`         // Dimensionality reduction methods: umap, tsne, pca (default: ["umap"])

	// Cluster labeling via LLM
	ClusterLabelIntervalSeconds *int   `mapstructure:"cluster_label_interval_seconds"` // Pulse schedule interval (nil = not scheduled, omit for default)
	ClusterLabelMinSize         int    `mapstructure:"cluster_label_min_size"`         // Min members to be eligible for labeling
	ClusterLabelSampleSize      int    `mapstructure:"cluster_label_sample_size"`      // Random samples sent to LLM
	ClusterLabelMaxPerCycle     int    `mapstructure:"cluster_label_max_per_cycle"`    // Max clusters labeled per run
	ClusterLabelCooldownDays    int    `mapstructure:"cluster_label_cooldown_days"`    // Min days between re-labels
	ClusterLabelMaxTokens       int    `mapstructure:"cluster_label_max_tokens"`       // LLM max_tokens
	ClusterLabelModel           string `mapstructure:"cluster_label_model"`            // Model override (empty = system default)
}

// File system constants
const (
	DefaultDirPermissions  = 0755 // Standard directory permissions (rwxr-xr-x)
	DefaultFilePermissions = 0644 // Standard file permissions (rw-r--r--)
	ExecutablePermissions  = 0755 // Executable file permissions (rwxr-xr-x)
)
