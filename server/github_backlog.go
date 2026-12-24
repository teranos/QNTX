package server

// "--> work get's placed into etcd"
// "<-- work get's picked up by Mycelia"
// "so it's no longer unconditional K"
//
// 「[Fable 5.2] GitHub says a job waits for a machine in a workflow_job delivery, queued. Where」
// 「[Fable 5.2] ROOT turned the backlog on, the node places that job in etcd as a key,」
// 「[Opus 5.5] /jobs/github-job/<the job's id>, its value the job on one line. Not under /backlog/,」
// 「[Opus 5.5] from which a machine's mycelia takes work for its ramen: a job is for a runner, and the」
// 「[Opus 5.5] runner is the node's.」
//
// "QNTX is supposed to direct the runner"
// 「[Fable 5.2] picks up (Ground-Institute/mycelia backlog.d). A key that stands is not written」
// 「[] over.」
//
// "does Mycelia also say like, hey, I'm trying this, and i will update the key once the outcome is known ?"
// "we say it's GitHub's conclusion"
// 「[Fable 5.2] The key stays, and says more a line at a time. Its first line is the job. The」
// 「[Fable 5.2] machine that tries it adds its own line. When GitHub says the job completed, the」
// 「[Fable 5.2] node adds the last: done, and GitHub's conclusion.」
//
// "can't and etcd key's be made to evict in like an hour after it's key is set to certain value"
// "(certain value being; whatever this is, it is absolutely done and we have the outcome.) ?"
// "and/or also evict if it's key value hasn't been changed since like three hours?"
// 「[Fable 5.2] Nobody takes a key out: etcd deletes it itself. Each put is under a lease, so a」
// 「[Fable 5.2] key goes three hours after it last changed, and an hour after it was concluded.」

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

const (
	// 「[Fable 5.2] backlogPrefix is where work waits in etcd, as mycelia reads it (its PREFIX).」
	backlogPrefix = "/jobs/"
	// 「[Fable 5.2] backlogKind is the kind a job of GitHub's waits under: the backlog of ramen's」
	// 「[Fable 5.2] it is placed in, by the name mycelia and ramen take for a kind.」
	backlogKind = "github-job"
	// 「[Fable 5.2] backlogItemBytes is the most an item holds, as mycelia takes one (its ITEM_BYTES).」
	backlogItemBytes = 1024
	// 「[Fable 5.2] selfHosted is GitHub's own label on a job that asks for a machine of ours.」
	selfHosted = "self-hosted"
	// "and/or also evict if it's key value hasn't been changed since like three hours?"
	backlogUnchangedFor = 3 * time.Hour
	// "evict in like an hour after it's key is set to certain value"
	backlogConcludedFor = time.Hour
	// 「[Fable 5.2] backlogDone starts the line that says the outcome: after it, GitHub's conclusion.」
	backlogDone = "done "
	// 「[Fable 5.2] backlogConcludeTries is how often a conclusion is put again when another wrote」
	// 「[Fable 5.2] the key between its reading and its put: a machine saying it tries it.」
	backlogConcludeTries = 4
)

// 「[Fable 5.2] backlogKeeper is the keys work waits at. Held is what key holds and the revision」
// 「[Fable 5.2] it was last put at, 0 for a key not there. Put puts value at key only while the」
// 「[Fable 5.2] key is at revision, to be deleted by etcd after goesAfter unless put again, and」
// 「[Fable 5.2] says whether it put it.」
type backlogKeeper interface {
	Held(key string) (value []byte, revision int64, err error)
	Put(key string, revision int64, value []byte, goesAfter time.Duration) (bool, error)
	// 「[Opus 5.5] Waiting is every key under the backlog's prefix and what it holds, each a」
	// 「[Opus 5.5] whole key: what a node looks through for a job its machine could take.」
	Waiting() (map[string][]byte, error)
}

// 「[Fable 5.2] TODO(forge): GitHub's workflow_job payload. A forge whose jobs wait for a machine says so its own way, in its adapter.」
// 「[Fable 5.2] jobDelivered is the part of a workflow_job delivery the backlog reads.」
type jobDelivered struct {
	Action      string `json:"action"`
	WorkflowJob struct {
		ID           int64    `json:"id"`
		HTMLURL      string   `json:"html_url"`
		Name         string   `json:"name"`
		WorkflowName string   `json:"workflow_name"`
		HeadSHA      string   `json:"head_sha"`
		CreatedAt    string   `json:"created_at"`
		Labels       []string `json:"labels"`
		Conclusion   string   `json:"conclusion"`
	} `json:"workflow_job"`
}

// 「[Fable 5.2] waitingJob is the item: where the job is on GitHub, what it asks of a machine,」
// 「[Fable 5.2] and which work it is, by GitHub's own names for each.」
type waitingJob struct {
	HTMLURL      string   `json:"html_url"`
	Labels       []string `json:"labels"`
	WorkflowName string   `json:"workflow_name"`
	Name         string   `json:"name"`
	HeadSHA      string   `json:"head_sha"`
	// 「[Opus 5.6] CreatedAt is since when the job waits, as GitHub says it: what a machine that」
	// 「[Opus 5.6] holds back reads (github_runs.go).」
	CreatedAt string `json:"created_at,omitempty"`
}

// 「[Fable 5.2] backlogKey is the key a job waits at.」
func backlogKey(job jobDelivered) string {
	return backlogPrefix + backlogKind + "/" + strconv.FormatInt(job.WorkflowJob.ID, 10)
}

// 「[Fable 5.2] backlogItem is the job as its key holds it: one line mycelia takes, so no」
// 「[Fable 5.2] longer than it holds and with nothing in it that ends a line.」
func backlogItem(job jobDelivered) ([]byte, error) {
	j := job.WorkflowJob
	if j.ID <= 0 || j.HTMLURL == "" {
		return nil, errors.Newf("the workflow_job names no job: id %d, html_url %q", j.ID, j.HTMLURL)
	}
	item, err := json.Marshal(waitingJob{HTMLURL: j.HTMLURL, Labels: j.Labels, WorkflowName: j.WorkflowName, Name: j.Name, HeadSHA: j.HeadSHA, CreatedAt: j.CreatedAt})
	if err != nil {
		return nil, errors.Wrapf(err, "job %d did not marshal", j.ID)
	}
	if len(item) > backlogItemBytes {
		return nil, errors.Newf("job %d is %d bytes as an item, and an item holds %d", j.ID, len(item), backlogItemBytes)
	}
	for _, c := range item {
		if c < 0x20 || c == 0x7f {
			return nil, errors.Newf("job %d holds the byte %#x, which is no part of a line", j.ID, c)
		}
	}
	return item, nil
}

// 「[Fable 5.2] backlogOf is what one delivery did to the backlog, in words for the webhook's」
// 「[Fable 5.2] answer; nothing said, nothing done. An error comes with the status GitHub is」
// 「[Fable 5.2] answered: 503 when etcd did not take it, so the delivery is one the node never」
// 「[Fable 5.2] answered and asks for again (github_deliveries.go).」
func (g *gitHub) backlogOf(event string, body []byte) (string, int, error) {
	if event != "workflow_job" {
		return "", 0, nil
	}
	settings, err := g.host.nodeRecords().GitHub()
	if err != nil {
		return "", http.StatusServiceUnavailable, errors.Wrap(err, "whether the backlog is on was not read")
	}
	if !settings.Backlog {
		return "", 0, nil
	}
	var job jobDelivered
	if err := json.Unmarshal(body, &job); err != nil {
		return "", http.StatusBadRequest, errors.Wrap(err, "the workflow_job is not readable JSON")
	}
	// 「[Fable 5.2] A job GitHub runs on its own machines waits for none of ours.」
	if !slices.Contains(job.WorkflowJob.Labels, selfHosted) {
		return "", 0, nil
	}
	// 「[Fable 5.2] In progress says a runner has the job, and no outcome: the key is left as it is.」
	if job.Action != "queued" && job.Action != "completed" {
		return "", 0, nil
	}
	keys := g.host.backlogKeys()
	if keys == nil {
		return "", http.StatusServiceUnavailable, errors.New("the backlog is on and this node names no etcd to place work in")
	}
	key := backlogKey(job)
	logger := g.host.log().Named("backlog")
	if job.Action == "completed" {
		conclusion := job.WorkflowJob.Conclusion
		if !concluded(conclusion) {
			// 「[Fable 5.2] Sent again it would read the same: said, and answered as taken.」
			logger.Errorw("A job completed and GitHub's conclusion is no word to put on its key", "key", key, "conclusion", conclusion)
			return "error: the job completed with the conclusion " + strconv.Quote(conclusion), 0, nil
		}
		said, err := backlogConclude(keys, key, conclusion)
		if err != nil {
			return "", http.StatusServiceUnavailable, errors.Wrapf(err, "%s was not concluded in etcd", key)
		}
		logger.Infow("A job completed", "key", key, "conclusion", conclusion, "backlog", said, "job", job.WorkflowJob.HTMLURL)
		return said + " " + key, 0, nil
	}
	item, err := backlogItem(job)
	if err != nil {
		// 「[Fable 5.2] Sent again it would read the same: said, and answered as taken.」
		logger.Errorw("A job waits for a machine and is no item mycelia takes", "key", key, "error", err)
		return "error: " + err.Error(), 0, nil
	}
	// 「[Fable 5.2] Put only while etcd does not hold the key: revision 0.」
	placed, err := keys.Put(key, 0, item, backlogUnchangedFor)
	if err != nil {
		return "", http.StatusServiceUnavailable, errors.Wrapf(err, "%s was not placed in etcd", key)
	}
	if !placed {
		logger.Infow("A job waits for a machine and its key stands already", "key", key)
		return "stands " + key, 0, nil
	}
	logger.Infow("A job waits for a machine and is placed in etcd", "key", key, "job", job.WorkflowJob.HTMLURL, "labels", job.WorkflowJob.Labels)
	return "placed " + key, 0, nil
}

// 「[Fable 5.2] concluded is whether GitHub's conclusion is a word of its own kind: a-z and '_',」
// 「[Fable 5.2] as success, failure, cancelled, timed_out. It goes on a line of the key.」
func concluded(conclusion string) bool {
	if conclusion == "" || len(conclusion) > 64 {
		return false
	}
	for _, c := range []byte(conclusion) {
		if (c < 'a' || c > 'z') && c != '_' {
			return false
		}
	}
	return true
}

// "we say it's GitHub's conclusion"
// 「[Fable 5.2] backlogConclude adds the outcome to what key holds, as its last line, and says」
// 「[Fable 5.2] what it did: "concluded", "stands" for a key that says an outcome already, and」
// 「[Fable 5.2] "gone" for a key not there, which etcd deleted or nobody placed. What the key」
// 「[Fable 5.2] held is kept: the job, and the machine that tried it. A key another wrote」
// 「[Fable 5.2] between the reading and the put is read again.」
func backlogConclude(keys backlogKeeper, key, conclusion string) (string, error) {
	for range backlogConcludeTries {
		held, revision, err := keys.Held(key)
		if err != nil {
			return "", err
		}
		if revision == 0 {
			return "gone", nil
		}
		if bytes.Contains(held, []byte("\n"+backlogDone)) {
			return "stands", nil
		}
		with := append(bytes.TrimRight(held, "\n"), []byte("\n"+backlogDone+conclusion)...)
		put, err := keys.Put(key, revision, with, backlogConcludedFor)
		if err != nil {
			return "", err
		}
		if put {
			return "concluded", nil
		}
	}
	return "", errors.Newf("%s changed under each of %d tries to conclude it", key, backlogConcludeTries)
}

func githubBacklogSigil() *protocol.Sigil {
	return &protocol.Sigil{
		Name:   "backlog",
		Does:   "Turn placing each job GitHub says waits for a machine into etcd, under " + backlogPrefix + ", on or off for this node. Refused when turned on where the node names no etcd.",
		Takes:  []*protocol.Param{{Name: "enabled", Required: true, Says: "true or false."}},
		Answer: "protocol.GitHubBacklog",
		Http:   &protocol.Endpoint{Method: http.MethodPost, Path: githubPath + "/backlog"},
	}
}

func (g *gitHub) githubBacklog(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	on, err := strconv.ParseBool(sent["enabled"])
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "enabled", Says: "enabled is true or false, and this said " + sent["enabled"]}
	}
	if on && g.host.backlogKeys() == nil {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "enabled", Says: "this node names no etcd to place work in (am.toml [etcd] endpoint)"}
	}
	settings, err := g.host.nodeRecords().GitHub()
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	settings.Backlog = on
	if err := g.host.nodeRecords().SetGitHub(actorOf(ctx), settings); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	return &protocol.GitHubBacklog{Enabled: on}, nil
}
