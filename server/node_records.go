package server

// The node's GitHub settings, kept where the node keeps what it knows about
// itself (ADR-043). Each change is a new line and the newest line holds.

import (
	"slices"
	"time"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/identity"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/ats/watcher"
	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

const (
	// TODO(forge): The records are named for GitHub: GITHUB, GITHUB_FROM and the node line. A forge-neutral name is a record migration like forge_names.go.
	// A GITHUB line is about the node's GitHub; its predicate says which part.
	githubSubject  = "GITHUB"
	githubNodeLine = "node"
	// A GITHUB_FROM line says which GitHub one namespace spends; its predicate is the namespace.
	githubFromSubject = "GITHUB_FROM"
)

// Which GitHub a namespace spends, as ROOT sets it in the GitHub element.
const (
	GitHubFromSystem    = "system"
	GitHubFromNamespace = "namespace"
)

// TODO(forge): GitHub Actions' runner. A CI runner of another forge is that forge's.
// DefaultRunnerPath is where the Actions runner is installed on a box.
const DefaultRunnerPath = "/opt/actions-runner"

// TODO(forge): Settings per forge: enabled, and its webhook path. The runner is GitHub Actions'.
// GitHubSettings is the node's GitHub as the GitHub element sets it.
type GitHubSettings struct {
	Enabled       bool   `json:"enabled"`
	RunnerPath    string `json:"runner_path"`
	RunnerEnabled bool   `json:"runner_enabled"`
	// WebhookPath is where the App's webhook URL points on the node.
	WebhookPath string `json:"webhook_path"`
	// "--> work get's placed into etcd"
	// 「[Fable 5.2] Backlog is ROOT's line that this node places each job GitHub says waits for」
	// 「[Fable 5.2] a machine into etcd (github_backlog.go). Off until ROOT turns it on.」
	Backlog bool `json:"backlog"`
	// "it was the resource aware part that was really like, important here"
	// 「[Opus 5.5] Runs is ROOT's line that this node starts runners of one job each, at」
	// 「[Opus 5.5] RunnerPath, for jobs that wait in etcd (github_runs.go). Off until ROOT turns it on.」
	Runs bool `json:"runs"`
	// 「[Opus 5.5] RunsLabels are the labels this machine serves, besides self-hosted.」
	RunsLabels []string `json:"runs_labels"`
	// "imagine T is suddenly busy, and K is not, then K can do builds for T, no?"
	// 「[Opus 5.6] RunsLater are the labels this machine serves only for a job that has waited」
	// 「[Opus 5.6] runsLaterAfter: work another machine does better, while that one is there.」
	RunsLater []string `json:"runs_later"`
	// 「[Opus 5.5] RunsUser is who a runner runs as, and RunsSlice the slice it runs in; empty is」
	// 「[Opus 5.5] the node's own user, and its own slice.」
	RunsUser  string `json:"runs_user"`
	RunsSlice string `json:"runs_slice"`
}

// NodeRecords reads and writes the GITHUB lines.
type NodeRecords struct{ s *QNTXServer }

func (s *QNTXServer) nodeRecords() NodeRecords { return NodeRecords{s: s} }

// newest is the newest line per predicate about subject.
func (r NodeRecords) newest(subject string) (map[string]*types.As, error) {
	return newestLines(r.s, subject, "records")
}

// newestLines is the newest line per predicate about subject, read where the
// node keeps its own lines. kept names what the node keeps there, for the error
// when it holds no store.
func newestLines(s *QNTXServer, subject, kept string) (map[string]*types.As, error) {
	found, err := linesOf(s, subject, kept)
	if err != nil {
		return nil, err
	}
	newest, _ := newestAndFirst(found)
	return newest, nil
}

// 「[Opus 5.5] newestAndFirst is, per predicate of lines, its newest line and when its first was written.」
func newestAndFirst(lines []*types.As) (map[string]*types.As, map[string]time.Time) {
	newest := map[string]*types.As{}
	first := map[string]time.Time{}
	for _, as := range lines {
		if len(as.Predicates) == 0 {
			continue
		}
		name := as.Predicates[0]
		if held, ok := newest[name]; !ok || as.Timestamp.After(held.Timestamp) {
			newest[name] = as
		}
		if held, ok := first[name]; !ok || as.Timestamp.Before(held) {
			first[name] = as.Timestamp
		}
	}
	return newest, first
}

// 「[Opus 5.5] linesOf is every line the node wrote under subject.」
func linesOf(s *QNTXServer, subject, kept string) ([]*types.As, error) {
	if s.held == nil {
		return nil, errors.Newf("this node holds no store to keep its %s in", kept)
	}
	// Read where nodeRecord writes: system, or default on a backend with none.
	where := auth.NamespaceDefault()
	if s.held.KeepsSystem() {
		where = auth.NamespaceSystem
	}
	reading, err := s.held.Read(where)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read the %s lines in %s", subject, where)
	}
	found, err := reading.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(),
		Subjects: []string{subject},
		Limit:    ats.EveryRow,
	})
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read the %s lines in %s", subject, where)
	}
	return found, nil
}

// nodeRecord writes one line about the node.
func (r NodeRecords) nodeRecord(actor, subject, predicate, context string, attributes map[string]any) error {
	store := r.s.held.TheNodesOwnRecords()
	id, err := identity.GenerateASUIDWithRetry("AS", subject, predicate, context, store.AttestationExists)
	if err != nil {
		return errors.Wrapf(err, "failed to name the %s line about %s", subject, predicate)
	}
	at := time.Now()
	if err := store.CreateAttestation(&types.As{
		ID: id, Subjects: []string{subject}, Predicates: []string{predicate}, Contexts: []string{context},
		Actors: []string{actor}, Timestamp: at, CreatedAt: at, Source: pluginSource, Attributes: attributes,
	}); err != nil {
		return errors.Wrapf(err, "the %s line about %s was not written", subject, predicate)
	}
	if subject == activitiesSubject {
		r.s.activitiesHeld.wrote()
	}
	if slices.Contains(watcher.ApprovalPredicates, predicate) {
		r.s.approvalsHeld.wrote()
	}
	measure.Count(measure.AttestationsWritten, 1)
	return nil
}

// GitHub is the node's GitHub. On until somebody switches it off; the runner
// is off until somebody switches it on.
func (r NodeRecords) GitHub() (GitHubSettings, error) {
	settings := GitHubSettings{Enabled: true, RunnerPath: DefaultRunnerPath, WebhookPath: githubWebhookPath}
	newest, err := r.newest(githubSubject)
	if err != nil {
		return settings, err
	}
	as, ok := newest[githubNodeLine]
	if !ok {
		return settings, nil
	}
	if enabled, ok := as.Attributes["enabled"].(bool); ok {
		settings.Enabled = enabled
	}
	if path, ok := as.Attributes["runner_path"].(string); ok && path != "" {
		settings.RunnerPath = path
	}
	if enabled, ok := as.Attributes["runner_enabled"].(bool); ok {
		settings.RunnerEnabled = enabled
	}
	if path, ok := as.Attributes["webhook_path"].(string); ok && path != "" {
		settings.WebhookPath = path
	}
	if on, ok := as.Attributes["backlog"].(bool); ok {
		settings.Backlog = on
	}
	if on, ok := as.Attributes["runs"].(bool); ok {
		settings.Runs = on
	}
	settings.RunsLabels = labelsHeld(as.Attributes["runs_labels"])
	settings.RunsLater = labelsHeld(as.Attributes["runs_later"])
	if user, ok := as.Attributes["runs_user"].(string); ok {
		settings.RunsUser = user
	}
	if slice, ok := as.Attributes["runs_slice"].(string); ok {
		settings.RunsSlice = slice
	}
	return settings, nil
}

// 「[Opus 5.6] labelsHeld is a line's labels, as written or as read back from the store.」
func labelsHeld(held any) []string {
	var out []string
	switch labels := held.(type) {
	case []string:
		out = append(out, labels...)
	case []any:
		for _, label := range labels {
			if said, ok := label.(string); ok && said != "" {
				out = append(out, said)
			}
		}
	}
	return out
}

// GitHubFrom is which GitHub each namespace ROOT set spends. A namespace ROOT
// never set spends its own.
func (r NodeRecords) GitHubFrom() (map[string]string, error) {
	newest, err := r.newest(githubFromSubject)
	if err != nil {
		return nil, err
	}
	from := make(map[string]string, len(newest))
	for namespace, as := range newest {
		said, ok := as.Attributes["from"].(string)
		if !ok || (said != GitHubFromSystem && said != GitHubFromNamespace) {
			return nil, errors.Newf("%s line %s about %s: from is %v, not %s or %s",
				githubFromSubject, as.ID, namespace, as.Attributes["from"], GitHubFromSystem, GitHubFromNamespace)
		}
		from[namespace] = said
	}
	return from, nil
}

// SetGitHubFrom writes which GitHub a namespace spends.
func (r NodeRecords) SetGitHubFrom(actor, namespace, from string) error {
	return r.nodeRecord(actor, githubFromSubject, namespace, "_", map[string]any{"from": from})
}

// SetGitHub writes the node's GitHub settings whole.
func (r NodeRecords) SetGitHub(actor string, settings GitHubSettings) error {
	return r.nodeRecord(actor, githubSubject, githubNodeLine, "_", map[string]any{
		"enabled":        settings.Enabled,
		"runner_path":    settings.RunnerPath,
		"runner_enabled": settings.RunnerEnabled,
		"webhook_path":   settings.WebhookPath,
		"backlog":        settings.Backlog,
		"runs":           settings.Runs,
		"runs_labels":    settings.RunsLabels,
		"runs_later":     settings.RunsLater,
		"runs_user":      settings.RunsUser,
		"runs_slice":     settings.RunsSlice,
	})
}

// texts is a line's attribute that is a list of text.
func texts(as map[string]any, attribute, subject, id, name string) ([]string, error) {
	out := []string{}
	held, ok := as[attribute].([]any)
	if !ok {
		return out, nil
	}
	for _, item := range held {
		text, ok := item.(string)
		if !ok {
			return nil, errors.Newf("%s line %s about %s: one of %s is %v, not text", subject, id, name, attribute, item)
		}
		out = append(out, text)
	}
	return out, nil
}

// anyOf is a list of text as a line keeps it.
func anyOf(items []string) []any {
	out := make([]any, len(items))
	for i, item := range items {
		out[i] = item
	}
	return out
}

// A MEMORY line says which vault backs agents' memory (ADR-055), and where
// in it. Before the vault was a subsystem's, its VAULT line said so; a node
// that wrote no MEMORY line reads it there.
const (
	memorySubject  = "MEMORY"
	memoryKeptLine = "kept"
	vaultSubject   = "VAULT"
)

// memoryVault is the vault that backs memory: its name, where its copy is on
// the box, and the place in it memory is kept.
type memoryVault struct {
	Name, Path, Memory string
}

// MemoryVault is the vault that backs memory, or one with no Memory.
func (r NodeRecords) MemoryVault() (memoryVault, error) {
	newest, err := r.newest(memorySubject)
	if err != nil {
		return memoryVault{}, err
	}
	if as, ok := newest[memoryKeptLine]; ok {
		vault, _ := as.Attributes["vault"].(string)
		path, _ := as.Attributes["path"].(string)
		place, _ := as.Attributes["place"].(string)
		return memoryVault{Name: vault, Path: path, Memory: place}, nil
	}
	vaults, err := newestLines(r.s, vaultSubject, "vaults")
	if err != nil {
		return memoryVault{}, err
	}
	for name, as := range vaults {
		place, _ := as.Attributes["memory"].(string)
		if place == "" {
			continue
		}
		path, _ := as.Attributes["path"].(string)
		return memoryVault{Name: name, Path: path, Memory: place}, nil
	}
	return memoryVault{}, nil
}

// SetMemoryVault writes which vault backs memory, and where in it.
func (r NodeRecords) SetMemoryVault(actor string, vault memoryVault) error {
	return r.nodeRecord(actor, memorySubject, memoryKeptLine, "_", map[string]any{
		"vault": vault.Name, "path": vault.Path, "place": vault.Memory,
	})
}
