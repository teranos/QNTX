package server

// "--> work get's placed into etcd"
// "<-- work get's picked up by Mycelia"
// "so it's no longer unconditional K"
//
// 「[Fable 5.2] GitHub says a job waits for a machine in a workflow_job delivery, queued. Where」
// 「[Fable 5.2] ROOT turned the backlog on, the node places that job in etcd as a key,」
// 「[Fable 5.2] /backlog/github-job/<the job's id>, its value the job on one line: what mycelia」
// 「[Fable 5.2] picks up (Ground-Institute/mycelia backlog.d). A key that stands is not written」
// 「[Fable 5.2] over. When GitHub says the job is in progress or completed, a machine has it or」
// 「[Fable 5.2] nobody will, and the key is taken out.」

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
)

const (
	// 「[Fable 5.2] backlogPrefix is where work waits in etcd, as mycelia reads it (its PREFIX).」
	backlogPrefix = "/backlog/"
	// 「[Fable 5.2] backlogKind is the kind a job of GitHub's waits under: the backlog of ramen's」
	// 「[Fable 5.2] it is placed in, by the name mycelia and ramen take for a kind.」
	backlogKind = "github-job"
	// 「[Fable 5.2] backlogItemBytes is the most an item holds, as mycelia takes one (its ITEM_BYTES).」
	backlogItemBytes = 1024
	// 「[Fable 5.2] selfHosted is GitHub's own label on a job that asks for a machine of ours.」
	selfHosted = "self-hosted"
)

// 「[Fable 5.2] backlogKeeper is the keys work waits at. Place puts item at key unless the key」
// 「[Fable 5.2] stands, and says whether it put it. Take takes key out; one not there is none」
// 「[Fable 5.2] to take.」
type backlogKeeper interface {
	Place(key string, item []byte) (bool, error)
	Take(key string) error
}

// TODO(forge): GitHub's workflow_job payload. A forge whose jobs wait for a machine says so its own way, in its adapter.
// gitHubWorkflowJob is the part of a workflow_job delivery the backlog reads.
type gitHubWorkflowJob struct {
	Action      string `json:"action"`
	WorkflowJob struct {
		ID           int64    `json:"id"`
		HTMLURL      string   `json:"html_url"`
		Name         string   `json:"name"`
		WorkflowName string   `json:"workflow_name"`
		HeadSHA      string   `json:"head_sha"`
		Labels       []string `json:"labels"`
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
}

// 「[Fable 5.2] backlogKey is the key a job waits at.」
func backlogKey(job gitHubWorkflowJob) string {
	return backlogPrefix + backlogKind + "/" + strconv.FormatInt(job.WorkflowJob.ID, 10)
}

// 「[Fable 5.2] backlogItem is the job as its key holds it: one line mycelia takes, so no」
// 「[Fable 5.2] longer than it holds and with nothing in it that ends a line.」
func backlogItem(job gitHubWorkflowJob) ([]byte, error) {
	j := job.WorkflowJob
	if j.ID <= 0 || j.HTMLURL == "" {
		return nil, errors.Newf("the workflow_job names no job: id %d, html_url %q", j.ID, j.HTMLURL)
	}
	item, err := json.Marshal(waitingJob{HTMLURL: j.HTMLURL, Labels: j.Labels, WorkflowName: j.WorkflowName, Name: j.Name, HeadSHA: j.HeadSHA})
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
	var job gitHubWorkflowJob
	if err := json.Unmarshal(body, &job); err != nil {
		return "", http.StatusBadRequest, errors.Wrap(err, "the workflow_job is not readable JSON")
	}
	// 「[Fable 5.2] A job GitHub runs on its own machines waits for none of ours.」
	if !slices.Contains(job.WorkflowJob.Labels, selfHosted) {
		return "", 0, nil
	}
	if job.Action != "queued" && job.Action != "in_progress" && job.Action != "completed" {
		return "", 0, nil
	}
	keys := g.host.backlogKeys()
	if keys == nil {
		return "", http.StatusServiceUnavailable, errors.New("the backlog is on and this node names no etcd to place work in")
	}
	key := backlogKey(job)
	logger := g.host.log().Named("backlog")
	if job.Action != "queued" {
		if err := keys.Take(key); err != nil {
			return "", http.StatusServiceUnavailable, errors.Wrapf(err, "%s was not taken out of etcd", key)
		}
		logger.Infow("A job is no longer waiting, and its key is taken out", "key", key, "action", job.Action, "job", job.WorkflowJob.HTMLURL)
		return "taken out " + key, 0, nil
	}
	item, err := backlogItem(job)
	if err != nil {
		// 「[Fable 5.2] Sent again it would read the same: said, and answered as taken.」
		logger.Errorw("A job waits for a machine and is no item mycelia takes", "key", key, "error", err)
		return "error: " + err.Error(), 0, nil
	}
	placed, err := keys.Place(key, item)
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
