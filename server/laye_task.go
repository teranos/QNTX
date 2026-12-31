package server

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"net/http"
	"strings"

	a2asdk "github.com/a2aproject/a2a-go/v2/a2a"

	errors "github.com/teranos/sacred-error"
)

// "but what ChatGPT or anyone should receive is an easy way to check later what the result is no?"
//
// 「[Fable 5.2] What is said to an agent by no person is collected by laye, and whoever said」
// 「[Fable 5.2] it is told its Task's id. Asking after it is A2A's own GetTask, at the agent」
// 「[Fable 5.2] it was said to. The node keeps none of what laye collected, so it asks laye,」
// 「[Fable 5.2] signed as itself, and answers with the Task as laye keeps it: waiting on a」
// 「[Fable 5.2] person, and once released and run, what the agent answered.」

// 「[Fable 5.2] taskAskedPath is where laye answers a Task it collected (laye-front TASK_ASKED).」
const taskAskedPath = "/laye/collected/task"

// 「[Fable 5.2] layeTaskAsked is the Task asked after: its id, and the name it was said to.」
type layeTaskAsked struct {
	ID string `json:"id"`
	To string `json:"to"`
}

// 「[Fable 5.2] calledAtLaye is the name laye collects under for the agent a call reaches:」
// 「[Fable 5.2] the Node Agent's and a named session's. False is an agent whose says the」
// 「[Fable 5.2] node hands laye none of.」
func (s *QNTXServer) calledAtLaye(ta taskAgent) (string, bool) {
	switch {
	case ta.named:
		return ta.called, true
	case ta.agent != nil && ta.agent == s.nodeAgent:
		return s.calledInMemory(ta.agent.home), true
	}
	return "", false
}

// 「[Fable 5.2] layesTask is the Task id names as laye keeps it of what was said to the」
// 「[Fable 5.2] agent. False is no Task laye keeps for it, or a node that names no laye.」
// 「[Opus 5.6] layes is where it may have been collected (layesToAskAfter): the first that keeps it answers.」
func (s *QNTXServer) layesTask(ctx context.Context, layes []string, ta taskAgent, id string) (*a2asdk.Task, bool, error) {
	var not error
	for _, origin := range layes {
		task, kept, err := s.layesTaskAt(ctx, origin, ta, id)
		if err == nil && kept {
			return task, true, nil
		}
		not = stderrors.Join(not, err)
	}
	return nil, false, not
}

// 「[Opus 5.6] layesTaskAt is layesTask at the laye that answers at origin.」
func (s *QNTXServer) layesTaskAt(ctx context.Context, origin string, ta taskAgent, id string) (*a2asdk.Task, bool, error) {
	to, collected := s.calledAtLaye(ta)
	if origin == "" || !collected || s.authHandler == nil {
		return nil, false, nil
	}
	if refused := layeReachable(origin); refused != nil {
		return nil, false, refused
	}
	signed, err := s.authHandler.SignedAsNode(origin)
	if err != nil {
		return nil, false, err
	}
	body, err := json.Marshal(layeTaskAsked{ID: id, To: to})
	if err != nil {
		return nil, false, errors.Wrap(err, "the Task asked after did not serialize")
	}
	within, done := context.WithTimeout(ctx, handedWithin)
	defer done()
	req, err := http.NewRequestWithContext(within, http.MethodPost, origin+taskAskedPath, bytes.NewReader(body))
	if err != nil {
		return nil, false, errors.Wrap(err, "the request to laye was not made")
	}
	req.Header.Set("Authorization", signed)
	req.Header.Set("Content-Type", "application/json")
	resp, err := toLaye.Do(req)
	if err != nil {
		return nil, false, errors.Wrapf(err, "laye at %s did not answer", origin)
	}
	defer resp.Body.Close()
	answered, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, false, errors.Wrap(err, "laye's answer did not arrive")
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, errors.Newf("laye answered %d: %s", resp.StatusCode, strings.TrimSpace(string(answered)))
	}
	task := &a2asdk.Task{}
	if err := json.Unmarshal(answered, task); err != nil {
		return nil, false, errors.Wrapf(err, "laye's answer is not a Task: %s", answered)
	}
	if string(task.ID) != id {
		return nil, false, errors.Newf("laye answered task %s when asked after %s", task.ID, id)
	}
	return task, true, nil
}
