package server

// "it was the resource aware part that was really like, important here"
// "but should it own what QNTX already does well ?"
// "wrong owner then right? K should be more like Q then, same goes for R, L, T"
//
// 「[Opus 5.5] A job GitHub says waits for a machine of ours stands in etcd (github_backlog.go).」
// 「[Opus 5.5] Each node reads what its own machine says (machine_says.go). Where the machine」
// 「[Opus 5.5] says it is ready for work, the node claims a」
// 「[Opus 5.5] waiting job whose labels the machine serves, by the line mycelia would have」
// 「[Opus 5.5] written (Ground-Institute/mycelia#80): `trying <machine> <since>`. The node that」
// 「[Opus 5.5] put that line asks GitHub for a runner that takes one job, and starts it. One」
// 「[Opus 5.5] runs on a machine at a time; once it ends, the next is asked for.」

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

const (
	// 「[Opus 5.5] runsTrying starts the line a machine claims a job by, as mycelia's TRYING.」
	runsTrying = "trying "
	// 「[Opus 5.5] runsEvery is how often a node looks for a job it could take, besides each」
	// 「[Opus 5.5] delivery that places one and each runner of its own that ends.」
	runsEvery = 30 * time.Second
	// "imagine T is suddenly busy, and K is not, then K can do builds for T, no?"
	// 「[Opus 5.6] runsLaterAfter is how long a job has waited before a machine that holds back on」
	// 「[Opus 5.6] it takes it. T is there again within it after its node starts: three minutes on」
	// 「[Fable 5.2] 2026-12-23.」
	// "let's say 6 min instead of 10"
	runsLaterAfter = 6 * time.Minute
	// 「[Opus 5.5] runsGroup is the runner group a one-job runner joins: GitHub's Default.」
	runsGroup = 1
	// 「[Opus 5.5] runsJitConfig is where the runner reads its configuration from its environment」
	// 「[Opus 5.5] (actions/runner CommandSettings.cs, ACTIONS_RUNNER_INPUT_ and jitconfig). It masks it」
	// 「[Opus 5.5] as a secret, and it is on no command line another user can read.」
	runsJitConfig = "ACTIONS_RUNNER_INPUT_JITCONFIG"
)

// 「[Opus 5.5] runsAsk asks GitHub for the configuration of a runner that takes one job of」
// 「[Opus 5.5] owner/repo, named name, with labels.」
type runsAsk func(ctx context.Context, owner, repo, name string, labels []string) (string, error)

// 「[Opus 5.5] runsStart starts the runner at path with jitConfig, as the settings say, and is」
// 「[Opus 5.5] what waits for it to end.」
type runsStart func(ctx context.Context, settings GitHubSettings, jitConfig string) (func() error, error)

// 「[Opus 5.5] runsStatus is what GitHub says of job id of owner/repo now: queued, in_progress, completed.」
type runsStatus func(ctx context.Context, owner, repo string, id int64) (string, error)

// 「[Opus 5.5] oneJobRuns is the node's runners of one job each. The node starts one at a time.」
type oneJobRuns struct {
	host   gitHubHost
	says   func(machine string) (machineSaid, error)
	ask    runsAsk
	start  runsStart
	status runsStatus
	name   string
	now    func() time.Time

	mu      sync.Mutex
	running string
	last    string
	kicked  chan struct{}
}

func newOneJobRuns(host gitHubHost) *oneJobRuns {
	return &oneJobRuns{
		host:   host,
		says:   machineSaysOfNode(),
		ask:    askOneJobRunner(host.askGitHub),
		start:  startOneJobRunner,
		status: askJobStatus(host.askGitHub),
		name:   machineName(),
		now:    time.Now,
		kicked: make(chan struct{}, 1),
	}
}

// 「[Opus 5.5] kick has the node look for a job now.」
func (r *oneJobRuns) kick() {
	select {
	case r.kicked <- struct{}{}:
	default:
	}
}

// 「[Opus 5.5] Last is what the node's last look came to, and the runner it runs, if one.」
func (r *oneJobRuns) Last() (string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last, r.running
}

// 「[Opus 5.5] run looks for a job each runsEvery and each kick, until ctx ends.」
func (r *oneJobRuns) run(ctx context.Context) {
	tick := time.NewTicker(runsEvery)
	defer tick.Stop()
	for {
		said := r.pass(ctx)
		r.mu.Lock()
		changed := said != r.last
		r.last = said
		r.mu.Unlock()
		if changed {
			r.host.log().Named("runs").Infow("One-job runners", "said", said)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-r.kicked:
		}
	}
}

// 「[Opus 5.5] pass is one look: what it came to, in words.」
func (r *oneJobRuns) pass(ctx context.Context) string {
	settings, err := r.host.nodeRecords().GitHub()
	if err != nil {
		return "the node's GitHub settings were not read: " + err.Error()
	}
	if !settings.Runs {
		return "off"
	}
	r.mu.Lock()
	running := r.running
	r.mu.Unlock()
	if running != "" {
		return "runner " + running + " runs"
	}
	// 「[Opus 5.5] A runner registered at the path, for good or for the one job it runs now,」
	// 「[Opus 5.5] would be written over, and its registration deleted when a one-job runner ends.」
	if _, err := os.Stat(filepath.Join(settings.RunnerPath, ".runner")); err == nil {
		return "no runner is started: " + settings.RunnerPath + " holds a runner's registration already, and a one-job runner would write over it"
	}
	keys := r.host.backlogKeys()
	if keys == nil {
		return "no runner is started: this node names no etcd where jobs wait"
	}
	// "QNTX is supposed to direct the runner"
	// "Mycelia owns readings"
	said, err := r.says(r.name)
	if err != nil {
		return "no runner is started: what the machine says was not read: " + err.Error()
	}
	if why := said.holds(); why != "" {
		return "no runner is started: " + r.name + " says " + why
	}
	waiting, err := keys.Waiting()
	if err != nil {
		return "no runner is started: the jobs that wait were not read: " + err.Error()
	}
	heldBack := ""
	for _, key := range oldestFirst(waiting) {
		job, ok := waitingOf(waiting[key])
		if !ok {
			continue
		}
		if !servesLabels(settings.RunsLabels, job.Labels) {
			if !servesLabels(slices.Concat(settings.RunsLabels, settings.RunsLater), job.Labels) {
				continue
			}
			if why := leftToAnother(job, r.now()); why != "" {
				if heldBack == "" {
					heldBack = key + " " + why
				}
				continue
			}
		}
		owner, repo, ok := repoOfJob(job.HTMLURL)
		if !ok {
			continue
		}
		claimed, err := r.claim(keys, key)
		if err != nil {
			return "no runner is started: " + key + " was not claimed: " + err.Error()
		}
		if !claimed {
			continue
		}
		name := r.name + "-" + strings.TrimPrefix(key, backlogPrefix+backlogKind+"/")
		jitConfig, err := r.ask(ctx, owner, repo, name, job.Labels)
		if err != nil {
			r.unclaim(keys, key)
			return "no runner is started: GitHub gave no runner for " + key + ": " + err.Error()
		}
		wait, err := r.start(ctx, settings, jitConfig)
		if err != nil {
			r.unclaim(keys, key)
			return "no runner is started: runner " + name + " did not start: " + err.Error()
		}
		r.mu.Lock()
		r.running = name
		r.mu.Unlock()
		go func() {
			ended := wait()
			r.mu.Lock()
			r.running = ""
			r.mu.Unlock()
			if ended != nil {
				r.host.log().Named("runs").Errorw("A one-job runner ended in error", "runner", name, "key", key, "error", ended)
			} else {
				r.host.log().Named("runs").Infow("A one-job runner ended", "runner", name, "key", key)
			}
			r.givenBackWhileItWaits(ctx, keys, key, owner, repo)
			r.kick()
		}()
		return "runner " + name + " started for " + key + " of " + owner + "/" + repo
	}
	if heldBack != "" {
		return heldBack
	}
	return "nothing waits that this machine serves"
}

// "T could pick up work for L or K but it doenst have to ?"
//
// 「[Opus 5.6] leftToAnother is why a machine that holds back on job leaves it now; empty once」
// 「[Opus 5.6] the job has waited runsLaterAfter. A job that does not say since when it waits is」
// 「[Opus 5.6] left, and that is said.」
func leftToAnother(job waitingJob, now time.Time) string {
	since, err := time.Parse(time.RFC3339, job.CreatedAt)
	if err != nil {
		return "is left to another machine: it says no time it waits since, " + strconv.Quote(job.CreatedAt)
	}
	from := since.Add(runsLaterAfter)
	if now.Before(from) {
		return "is left to another machine until " + from.UTC().Format(time.RFC3339)
	}
	return ""
}

// 「[Opus 5.5] claim adds this machine's line under the job, only while the key says only the」
// 「[Opus 5.5] job: whether it was this node's to put.」
func (r *oneJobRuns) claim(keys backlogKeeper, key string) (bool, error) {
	held, revision, err := keys.Held(key)
	if err != nil {
		return false, err
	}
	if revision == 0 {
		return false, nil
	}
	if _, ok := waitingOf(held); !ok {
		return false, nil
	}
	with := append(bytes.TrimRight(held, "\n"), []byte("\n"+runsTrying+r.name+" "+strconv.FormatInt(r.now().Unix(), 10))...)
	return keys.Put(key, revision, with, backlogUnchangedFor)
}

// 「[Opus 5.5] unclaim takes this machine's line off again, where it is still the last: no」
// 「[Opus 5.5] runner of it takes the job, and another machine may.」
func (r *oneJobRuns) unclaim(keys backlogKeeper, key string) {
	held, revision, err := keys.Held(key)
	if err != nil || revision == 0 {
		return
	}
	at := bytes.LastIndex(held, []byte("\n"+runsTrying+r.name+" "))
	if at < 0 || bytes.Contains(held[at+1:], []byte("\n")) {
		return
	}
	if _, err := keys.Put(key, revision, held[:at], backlogUnchangedFor); err != nil {
		r.host.log().Named("runs").Errorw("A job this machine claimed and does not run was not given back", "key", key, "error", err)
	}
}

// "i want to see how it handles this"
// 「[Opus 5.5] GitHub hands a runner any job that waits for its labels, not the one it was」
// 「[Opus 5.5] started for: on k at 20:06, the runner started for the tree's job ran obsidian.」
// 「[Opus 5.5] givenBackWhileItWaits gives the job back where GitHub still says it is queued once」
// 「[Opus 5.5] the runner ended, so that a runner is started for it again.」
func (r *oneJobRuns) givenBackWhileItWaits(ctx context.Context, keys backlogKeeper, key, owner, repo string) {
	id, err := strconv.ParseInt(strings.TrimPrefix(key, backlogPrefix+backlogKind+"/"), 10, 64)
	if err != nil {
		r.host.log().Named("runs").Errorw("A job's key names no job id, and whether it still waits was not asked", "key", key, "error", err)
		return
	}
	status, err := r.status(ctx, owner, repo, id)
	if err != nil {
		r.host.log().Named("runs").Errorw("Whether the job a one-job runner was started for still waits was not asked", "key", key, "error", err)
		return
	}
	if status != "queued" {
		return
	}
	r.host.log().Named("runs").Infow("The job a one-job runner was started for still waits: the runner ran another, and the job is given back", "key", key)
	r.unclaim(keys, key)
}

// 「[Opus 5.5] waitingOf is the job a key holds while it only waits: its one line.」
func waitingOf(value []byte) (waitingJob, bool) {
	value = bytes.TrimRight(value, "\n")
	if len(value) == 0 || bytes.Contains(value, []byte("\n")) {
		return waitingJob{}, false
	}
	var job waitingJob
	if err := json.Unmarshal(value, &job); err != nil || job.HTMLURL == "" {
		return waitingJob{}, false
	}
	return job, true
}

// 「[Opus 5.5] oldestFirst is the keys by the job's id, which GitHub counts up.」
func oldestFirst(held map[string][]byte) []string {
	keys := make([]string, 0, len(held))
	for key := range held {
		if strings.HasPrefix(key, backlogPrefix+backlogKind+"/") {
			keys = append(keys, key)
		}
	}
	id := func(key string) int64 {
		n, _ := strconv.ParseInt(strings.TrimPrefix(key, backlogPrefix+backlogKind+"/"), 10, 64)
		return n
	}
	slices.SortFunc(keys, func(a, b string) int { return int(id(a) - id(b)) })
	return keys
}

// 「[Opus 5.5] servesLabels is whether a machine of labels takes a job that asks for asked.」
// 「[Opus 5.5] self-hosted is every machine's.」
func servesLabels(labels, asked []string) bool {
	for _, want := range asked {
		if strings.EqualFold(want, selfHosted) {
			continue
		}
		if !slices.ContainsFunc(labels, func(have string) bool { return strings.EqualFold(have, want) }) {
			return false
		}
	}
	return true
}

// 「[Opus 5.5] repoOfJob is the repository of a job's page on github.com.」
func repoOfJob(htmlURL string) (string, string, bool) {
	u, err := url.Parse(htmlURL)
	if err != nil || !strings.EqualFold(u.Host, "github.com") {
		return "", "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// "why cant we make q relay it"
//
// 「[Opus 5.5] askOneJobRunner asks as the App's installation where the repository is, which」
// 「[Opus 5.5] holds Administration: write there (#2004). A node that does not hold the App asks it」
// 「[Opus 5.5] through its relay, as its subsystems ask GitHub.」
func askOneJobRunner(askGitHub func(ctx context.Context, operation string, request any) ([]byte, error)) runsAsk {
	return func(ctx context.Context, owner, repo, name string, labels []string) (string, error) {
		answered, err := askGitHub(ctx, "CreateConfigurationForAJustInTimeRunnerForARepository", map[string]any{
			"owner": owner, "repo": repo, "name": name, "runner_group_id": runsGroup, "labels": labels,
		})
		if err != nil {
			return "", err
		}
		var said struct {
			EncodedJITConfig string `json:"encoded_jit_config"`
		}
		if err := json.Unmarshal(answered, &said); err != nil {
			return "", errors.Wrap(err, "what GitHub answered did not read")
		}
		if said.EncodedJITConfig == "" {
			return "", errors.New("GitHub answered with no configuration")
		}
		return said.EncodedJITConfig, nil
	}
}

// 「[Opus 5.5] askJobStatus asks GitHub for a job, as askOneJobRunner asks for a runner.」
func askJobStatus(askGitHub func(ctx context.Context, operation string, request any) ([]byte, error)) runsStatus {
	return func(ctx context.Context, owner, repo string, id int64) (string, error) {
		answered, err := askGitHub(ctx, "GetAJobForAWorkflowRun", map[string]any{
			"owner": owner, "repo": repo, "job_id": id,
		})
		if err != nil {
			return "", err
		}
		var said struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(answered, &said); err != nil {
			return "", errors.Wrap(err, "what GitHub answered of the job did not read")
		}
		if said.Status == "" {
			return "", errors.Newf("GitHub answered job %d of %s/%s with no status", id, owner, repo)
		}
		return said.Status, nil
	}
}

// 「[Opus 5.5] runsCommand is what starts the runner at path: run.sh itself, or through」
// 「[Opus 5.5] systemd-run as user, in slice, where the settings name them.」
func runsCommand(settings GitHubSettings) []string {
	run := filepath.Join(settings.RunnerPath, "run.sh")
	if settings.RunsUser == "" && settings.RunsSlice == "" {
		return []string{run}
	}
	command := []string{"systemd-run", "--scope", "--quiet", "--collect"}
	if settings.RunsUser != "" {
		command = append(command, "--uid="+settings.RunsUser, "--gid="+settings.RunsUser)
	} else if os.Geteuid() != 0 {
		command = append(command, "--user")
	}
	if settings.RunsSlice != "" {
		command = append(command, "--slice="+settings.RunsSlice)
	}
	return append(command, "--", run)
}

func githubRunsSigil() *protocol.Sigil {
	return &protocol.Sigil{
		Name: "runs",
		Does: "Turn starting runners of one job each, at the runner's path, for jobs waiting under " + backlogPrefix + " on or off for this node, and say what the machine serves and as whom. Given only enabled, the rest stays as it is. Refused when turned on where the node names no etcd.",
		Takes: []*protocol.Param{
			{Name: "enabled", Required: true, Says: "true or false."},
			{Name: "labels", Says: "The labels this machine serves besides self-hosted, comma separated."},
			{Name: "later", Says: "The labels this machine serves only for a job that has waited " + runsLaterAfter.String() + ", comma separated: work another machine does better while it is there."},
			{Name: "user", Says: "Who a runner runs as; empty is the node's own user."},
			{Name: "slice", Says: "The systemd slice a runner runs in; empty is the node's own."},
		},
		Answer: "protocol.GitHubRuns",
		Http:   &protocol.Endpoint{Method: http.MethodPost, Path: githubPath + "/runs"},
	}
}

func (g *gitHub) githubRuns(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	on, err := strconv.ParseBool(sent["enabled"])
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "enabled", Says: "enabled is true or false, and this said " + sent["enabled"]}
	}
	if on && g.host.backlogKeys() == nil {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "enabled", Says: "this node names no etcd where jobs wait (am.toml [etcd] endpoint)"}
	}
	settings, err := g.host.nodeRecords().GitHub()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	settings.Runs = on
	if labels, ok := sent["labels"]; ok {
		settings.RunsLabels = labelsSent(labels)
	}
	if later, ok := sent["later"]; ok {
		settings.RunsLater = labelsSent(later)
	}
	if user, ok := sent["user"]; ok {
		settings.RunsUser = strings.TrimSpace(user)
	}
	if slice, ok := sent["slice"]; ok {
		settings.RunsSlice = strings.TrimSpace(slice)
	}
	if err := g.host.nodeRecords().SetGitHub(actorOf(ctx), settings); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	runs := g.oneJobs()
	runs.kick()
	last, running := runs.Last()
	return &protocol.GitHubRuns{Enabled: settings.Runs, Labels: settings.RunsLabels, Later: settings.RunsLater, User: settings.RunsUser, Slice: settings.RunsSlice,
		Last: last, Running: running}, nil
}

// 「[Opus 5.6] labelsSent is the labels a comma separated parameter names.」
func labelsSent(sent string) []string {
	var labels []string
	for _, label := range strings.Split(sent, ",") {
		if label = strings.TrimSpace(label); label != "" {
			labels = append(labels, label)
		}
	}
	return labels
}

// 「[Opus 5.5] A runner outlives the node that started it: a job that deploys the node ends」
// 「[Opus 5.5] the node, not itself. A node started again finds the runner's registration」
// 「[Opus 5.5] at the path while it runs, and starts no other.」
func startOneJobRunner(_ context.Context, settings GitHubSettings, jitConfig string) (func() error, error) {
	command := runsCommand(settings)
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir = settings.RunnerPath
	cmd.Env = append(os.Environ(), runsJitConfig+"="+jitConfig)
	if err := cmd.Start(); err != nil {
		return nil, errors.Wrapf(err, "%s did not start", strings.Join(command, " "))
	}
	return cmd.Wait, nil
}
