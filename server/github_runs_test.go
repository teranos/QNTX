package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] What a node's runners of one job each did: who GitHub was asked for, and the」
// 「[Opus 5.5] runners started, each with the configuration GitHub gave.」
type runsSeen struct {
	asked   []string
	labels  [][]string
	started []string
	ends    chan error
}

// 「[Opus 5.5] A node with jobs in a stand-in for etcd, whose machine is ready and whose」
// 「[Opus 5.5] GitHub answers askErr or a configuration, with Runs turned on as settings say.」
func runsNode(t *testing.T, askErr error, settings func(*GitHubSettings)) (*oneJobRuns, *backlogHeld, *runsSeen) {
	t.Helper()
	s := githubKnowingServer(t)
	keys := &backlogHeld{held: map[string]string{}, revision: map[string]int64{}, goesAfter: map[string]time.Duration{}}
	s.backlogKept = keys
	host := commentsHost{QNTXServer: s}
	set, err := host.nodeRecords().GitHub()
	require.NoError(t, err)
	set.Runs, set.RunsLabels, set.RunnerPath = true, []string{"linux", "x64"}, t.TempDir()
	if settings != nil {
		settings(&set)
	}
	require.NoError(t, host.nodeRecords().SetGitHub(rootAccount, set))

	seen := &runsSeen{ends: make(chan error, 1)}
	r := &oneJobRuns{
		host: host,
		says: func(string) (machineSaid, error) { return machineSaid{Says: machineReady}, nil },
		ask: func(_ context.Context, owner, repo, name string, labels []string) (string, error) {
			seen.asked = append(seen.asked, owner+"/"+repo+" "+name)
			seen.labels = append(seen.labels, labels)
			if askErr != nil {
				return "", askErr
			}
			return "config-of-" + name, nil
		},
		start: func(_ context.Context, _ GitHubSettings, jitConfig string) (func() error, error) {
			seen.started = append(seen.started, jitConfig)
			return func() error { return <-seen.ends }, nil
		},
		status: func(context.Context, string, string, int64) (string, error) { return "completed", nil },
		name:   "q",
		now:    func() time.Time { return time.Unix(1797457800, 0) },
		kicked: make(chan struct{}, 1),
	}
	return r, keys, seen
}

// 「[Opus 5.5] A job placed as github_backlog.go places it, by id, asking for labels.」
func placeJob(t *testing.T, keys *backlogHeld, id int64, labels ...string) string {
	t.Helper()
	var job jobDelivered
	job.WorkflowJob.ID = id
	job.WorkflowJob.HTMLURL = "https://github.com/teranos/pyre/actions/runs/9/job/" + jsonNumber(id)
	job.WorkflowJob.Name = "qntx"
	job.WorkflowJob.WorkflowName = "build"
	job.WorkflowJob.Labels = labels
	item, err := backlogItem(job)
	require.NoError(t, err)
	key := backlogKey(job)
	keys.write(key, string(item), backlogUnchangedFor)
	return key
}

// "If steal is occurring, Mycelia prefers not to deploy."
func TestAMachineWhoseTimeIsStolenStartsNoRunner(t *testing.T) {
	r, keys, seen := runsNode(t, nil, nil)
	r.says = func(string) (machineSaid, error) {
		return machineSaid{Says: "i am overloaded", Why: "steal over the last minute is 56.3%, over max_steal, 5%"}, nil
	}
	key := placeJob(t, keys, 7001, "self-hosted", "linux")

	assert.Equal(t, "no runner is started: q says i am overloaded: steal over the last minute is 56.3%, over max_steal, 5%", r.pass(context.Background()))
	assert.Empty(t, seen.asked)
	assert.NotContains(t, keys.held[key], "trying")
}

// "but I will want to use it on my Mac"
func TestAMacTakesAJobWhoseLabelsAreWrittenSmall(t *testing.T) {
	r, keys, seen := runsNode(t, nil, func(s *GitHubSettings) { s.RunsLabels = []string{"macOS", "ARM64"} })
	key := placeJob(t, keys, 7001, "self-hosted", "macos", "arm64")

	assert.Equal(t, "runner q-7001 started for "+key+" of teranos/pyre", r.pass(context.Background()))
	assert.Len(t, seen.started, 1)
}

// "it was the resource aware part that was really like, important here"
func TestAMachineWithRoomClaimsTheOldestJobItServesAndStartsARunner(t *testing.T) {
	r, keys, seen := runsNode(t, nil, nil)
	newer := placeJob(t, keys, 7002, "self-hosted", "linux", "x64")
	older := placeJob(t, keys, 7001, "self-hosted", "linux", "x64")

	said := r.pass(context.Background())

	assert.Equal(t, "runner q-7001 started for "+older+" of teranos/pyre", said)
	assert.Equal(t, []string{"teranos/pyre q-7001"}, seen.asked)
	assert.Equal(t, [][]string{{"self-hosted", "linux", "x64"}}, seen.labels)
	assert.Equal(t, []string{"config-of-q-7001"}, seen.started)
	// 「[Opus 5.5] The line mycelia would have written (Ground-Institute/mycelia#80).」
	assert.True(t, strings.HasSuffix(keys.held[older], "\ntrying q 1797457800"), keys.held[older])
	assert.NotContains(t, keys.held[newer], "trying")

	// 「[Opus 5.5] One runs on a machine at a time.」
	assert.Equal(t, "runner q-7001 runs", r.pass(context.Background()))
	assert.Len(t, seen.started, 1)
}

// "that decides is th runner gets to do anything at all"
func TestOnlyAMachineThatSaysItIsReadyStartsARunner(t *testing.T) {
	for value, said := range map[string]string{
		"": "no runner is started: q says nothing of itself",
		`{"says":"i am working","why":"mycelia asks what to put, and puts it","at":7}`: "no runner is started: q says i am working: mycelia asks what to put, and puts it",
		`{"says":"i am not ready for work","why":"i am low on battery","at":7}`:        "no runner is started: q says i am not ready for work: i am low on battery",
		`{"says":"something new","at":7}`:                                              "no runner is started: q says something new",
	} {
		r, keys, seen := runsNode(t, nil, nil)
		key := placeJob(t, keys, 7001, "self-hosted", "linux")
		r.says = func(machine string) (machineSaid, error) {
			assert.Equal(t, "q", machine)
			return machineSaidOf([]byte(value))
		}
		assert.Equal(t, said, r.pass(context.Background()))
		assert.Empty(t, seen.asked)
		assert.NotContains(t, keys.held[key], "trying")

		// 「[Opus 5.5] The job stands as it waited, and is taken once the machine is ready.」
		r.says = func(string) (machineSaid, error) {
			return machineSaidOf([]byte(`{"says":"I am ready for work","at":8,"load":0.2}`))
		}
		assert.Equal(t, "runner q-7001 started for "+key+" of teranos/pyre", r.pass(context.Background()))
	}
}

func TestAMachineWhoseWordsWereNotReadStartsNoRunner(t *testing.T) {
	r, keys, seen := runsNode(t, nil, nil)
	placeJob(t, keys, 7001, "self-hosted", "linux")
	r.says = func(string) (machineSaid, error) { return machineSaid{}, errors.New("etcd is away") }
	assert.Equal(t, "no runner is started: what the machine says was not read: etcd is away", r.pass(context.Background()))
	assert.Empty(t, seen.asked)
}

func TestAJobAskingForWhatTheMachineIsNotWaitsForAnother(t *testing.T) {
	r, keys, seen := runsNode(t, nil, nil)
	key := placeJob(t, keys, 7001, "self-hosted", "macos")

	assert.Equal(t, "nothing waits that this machine serves", r.pass(context.Background()))
	assert.Empty(t, seen.asked)
	assert.NotContains(t, keys.held[key], "trying")
}

func TestAJobAnotherMachineTriesIsLeftToIt(t *testing.T) {
	r, keys, seen := runsNode(t, nil, nil)
	key := placeJob(t, keys, 7001, "self-hosted", "linux")
	keys.write(key, keys.held[key]+"\ntrying k 1797457790", backlogUnchangedFor)

	assert.Equal(t, "nothing waits that this machine serves", r.pass(context.Background()))
	assert.Empty(t, seen.asked)
}

// 「[Opus 5.5] Two nodes that read the same key: the one whose put lands claims it.」
func TestAJobClaimedBetweenTheReadingAndThePutIsNotClaimedTwice(t *testing.T) {
	r, keys, seen := runsNode(t, nil, nil)
	key := placeJob(t, keys, 7001, "self-hosted", "linux")
	keys.between = func() { keys.write(key, keys.held[key]+"\ntrying k 1797457790", backlogUnchangedFor) }

	assert.Equal(t, "nothing waits that this machine serves", r.pass(context.Background()))
	assert.Empty(t, seen.asked)
	assert.True(t, strings.HasSuffix(keys.held[key], "\ntrying k 1797457790"), keys.held[key])
}

// 「[Opus 5.5] A job claimed and not run is given back, for another machine to take.」
func TestAJobGitHubGaveNoRunnerForIsGivenBack(t *testing.T) {
	r, keys, seen := runsNode(t, errors.New("Resource not accessible by integration"), nil)
	key := placeJob(t, keys, 7001, "self-hosted", "linux")
	before := keys.held[key]

	assert.Equal(t, "no runner is started: GitHub gave no runner for "+key+": Resource not accessible by integration", r.pass(context.Background()))
	assert.Len(t, seen.asked, 1)
	assert.Equal(t, before, keys.held[key])
}

// 「[Opus 5.5] A runner registered at the path for good is not written over.」
func TestARunnerRegisteredAtThePathIsNotWrittenOver(t *testing.T) {
	path := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(path, ".runner"), []byte(`{"agentName":"kept"}`), 0o644))
	r, keys, seen := runsNode(t, nil, func(s *GitHubSettings) { s.RunnerPath = path })
	placeJob(t, keys, 7001, "self-hosted", "linux")

	assert.Equal(t, "no runner is started: "+path+" holds a runner's registration already, and a one-job runner would write over it", r.pass(context.Background()))
	assert.Empty(t, seen.asked)
}

func TestRunnersOfOneJobAreROOTsToTurnOn(t *testing.T) {
	r, keys, seen := runsNode(t, nil, func(s *GitHubSettings) { s.Runs = false })
	placeJob(t, keys, 7001, "self-hosted", "linux")

	assert.Equal(t, "off", r.pass(context.Background()))
	assert.Empty(t, seen.asked)
}

// 「[Opus 5.5] Once a runner ends, the node looks again at once.」
func TestARunnerThatEndedLetsTheNextBeStarted(t *testing.T) {
	r, keys, seen := runsNode(t, nil, nil)
	first := placeJob(t, keys, 7001, "self-hosted", "linux")
	second := placeJob(t, keys, 7002, "self-hosted", "linux")

	require.Equal(t, "runner q-7001 started for "+first+" of teranos/pyre", r.pass(context.Background()))
	seen.ends <- nil
	select {
	case <-r.kicked:
	case <-time.After(5 * time.Second):
		t.Fatal("a runner ended and the node was not told to look again")
	}
	assert.Equal(t, "runner q-7002 started for "+second+" of teranos/pyre", r.pass(context.Background()))
}

// "i want to see how it handles this"
// 「[Opus 5.5] A runner that ran another job than its own gives its own back, and the next look」
// 「[Opus 5.5] starts a runner for it again.」
func TestAJobWhoseRunnerRanAnotherIsGivenBackAndStartedAgain(t *testing.T) {
	r, keys, seen := runsNode(t, nil, nil)
	key := placeJob(t, keys, 7001, "self-hosted", "linux")
	var asked []string
	r.status = func(_ context.Context, owner, repo string, id int64) (string, error) {
		asked = append(asked, owner+"/"+repo+" "+jsonNumber(id))
		return "queued", nil
	}

	require.Equal(t, "runner q-7001 started for "+key+" of teranos/pyre", r.pass(context.Background()))
	require.Contains(t, keys.held[key], "trying q")
	seen.ends <- nil
	select {
	case <-r.kicked:
	case <-time.After(5 * time.Second):
		t.Fatal("a runner ended and the node was not told to look again")
	}
	assert.Equal(t, []string{"teranos/pyre 7001"}, asked)
	assert.NotContains(t, keys.held[key], "trying", "the job still waits and is not given back")
	assert.Equal(t, "runner q-7001 started for "+key+" of teranos/pyre", r.pass(context.Background()))
	assert.Len(t, seen.started, 2)
}

// 「[Opus 5.5] A runner that ran its own job leaves the job's key to its conclusion.」
func TestAJobItsRunnerRanIsNotGivenBack(t *testing.T) {
	r, keys, seen := runsNode(t, nil, nil)
	key := placeJob(t, keys, 7001, "self-hosted", "linux")

	require.Equal(t, "runner q-7001 started for "+key+" of teranos/pyre", r.pass(context.Background()))
	seen.ends <- nil
	select {
	case <-r.kicked:
	case <-time.After(5 * time.Second):
		t.Fatal("a runner ended and the node was not told to look again")
	}
	assert.Contains(t, keys.held[key], "trying q")
	assert.Equal(t, "nothing waits that this machine serves", r.pass(context.Background()))
}

func TestARunnerIsStartedAsTheSettingsSay(t *testing.T) {
	assert.Equal(t, []string{"/opt/runs/run.sh"}, runsCommand(GitHubSettings{RunnerPath: "/opt/runs"}))
	assert.Equal(t, []string{"systemd-run", "--scope", "--quiet", "--collect", "--uid=runner", "--gid=runner", "--slice=ci.slice", "--", "/opt/runs/run.sh"},
		runsCommand(GitHubSettings{RunnerPath: "/opt/runs", RunsUser: "runner", RunsSlice: "ci.slice"}))
}

func TestAJobsRepositoryIsReadFromItsPage(t *testing.T) {
	owner, repo, ok := repoOfJob("https://github.com/teranos/pyre/actions/runs/9/job/7001")
	assert.True(t, ok)
	assert.Equal(t, "teranos", owner)
	assert.Equal(t, "pyre", repo)
	_, _, ok = repoOfJob("https://example.com/teranos/pyre/actions/runs/9/job/7001")
	assert.False(t, ok, "a page off github.com names no repository GitHub is asked about")
}

// "imagine T is suddenly busy, and K is not, then K can do builds for T, no?"
//
// 「[Opus 5.6] A machine that holds back on a label leaves the job to another until it has」
// 「[Opus 5.6] waited runsLaterAfter, and then takes it. What it serves outright it takes at once,」
// 「[Opus 5.6] also while an older job is held back on.」
func TestAMachineThatHoldsBackTakesOnlyAJobThatHasWaited(t *testing.T) {
	holdsBack := func(s *GitHubSettings) { s.RunsLater = []string{"compiles"} }
	since := time.Unix(1797457800, 0)
	place := func(t *testing.T, keys *backlogHeld, id int64, createdAt string, labels ...string) string {
		key := placeJob(t, keys, id, labels...)
		var job waitingJob
		require.NoError(t, json.Unmarshal([]byte(keys.held[key]), &job))
		job.CreatedAt = createdAt
		item, err := json.Marshal(job)
		require.NoError(t, err)
		keys.write(key, string(item), backlogUnchangedFor)
		return key
	}
	waitsSince := since.UTC().Format(time.RFC3339)

	r, keys, seen := runsNode(t, nil, holdsBack)
	key := place(t, keys, 41, waitsSince, "self-hosted", "linux", "compiles")
	r.now = func() time.Time { return since.Add(runsLaterAfter - time.Second) }
	assert.Contains(t, r.pass(context.Background()), key+" is left to another machine until ")
	assert.Empty(t, seen.asked, "GitHub was asked for a runner of a job left to another")

	place(t, keys, 42, waitsSince, "self-hosted", "linux")
	assert.Contains(t, r.pass(context.Background()), "runner q-42 started")

	r, keys, _ = runsNode(t, nil, holdsBack)
	place(t, keys, 41, waitsSince, "self-hosted", "linux", "compiles")
	r.now = func() time.Time { return since.Add(runsLaterAfter) }
	assert.Contains(t, r.pass(context.Background()), "runner q-41 started")

	r, keys, seen = runsNode(t, nil, holdsBack)
	place(t, keys, 41, "", "self-hosted", "linux", "compiles")
	assert.Contains(t, r.pass(context.Background()), "it says no time it waits since")
	assert.Empty(t, seen.asked)
}

// 「[Opus 5.6] What a machine holds back on is kept with the node's settings and read back.」
func TestWhatAMachineHoldsBackOnIsKept(t *testing.T) {
	r, _, _ := runsNode(t, nil, func(s *GitHubSettings) { s.RunsLater = []string{"compiles"} })
	kept, err := r.host.nodeRecords().GitHub()
	require.NoError(t, err)
	assert.Equal(t, []string{"compiles"}, kept.RunsLater)
	assert.Equal(t, []string{"linux", "x64"}, kept.RunsLabels)
}
