package server

import (
	"context"
	"slices"
	"strings"
	"time"

	a2asdk "github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/teranos/QNTX/internal/sacred"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// "yeah, because right now, i dont even see the outgoing towards node agent in ag right? yeah thats fucked up as well"
//
// What was said to the Node Agent waits at laye, beside everything else that
// waits on its person, in ag and on laye's island. Released there, or due,
// laye hands it here, and it is the Node Agent's turn: said over the node's
// own A2A, as what was collected here was (collected.go, deliverCollected).

// 「[Opus 5.5] layeDelivered runs what laye hands for the Node Agent, or for an element's」
// 「[Opus 5.5] agent the node runs. It answers the Task the turn is.」
func (s *QNTXServer) layeDelivered(ctx context.Context, delivered auth.LayeDelivered) (string, error) {
	// 「[Opus 5.5] An element's agent is said to at its own tenant, as the Node Agent is at none.」
	tenant := ""
	if s.nodeAgent == nil || delivered.DID != s.nodeAgent.did {
		element, runs := s.elementOfDID(delivered.DID)
		if !runs {
			return "", errors.Newf("%s is no agent this node runs, and laye hands only what is the node's", delivered.DID)
		}
		tenant = elementTenantPrefix + element
	}
	// 「[Opus 5.6] Where its end is told, before it is a turn: a laye that cannot be told is why nothing is said yet.」
	at, err := s.layeThatHanded(ctx, delivered.Laye)
	if err != nil {
		return "", errors.Wrapf(err, "what laye released for %s was not said to it", delivered.To)
	}
	as := auth.Admitted(auth.LevelRoot)
	said := context.WithValue(auth.WithAdmission(ctx, as), deliversCollected{}, true)
	client, _, refused := s.ownClient(said, tenant)
	if refused != nil {
		return "", errors.Newf("what laye released for %s was not said to it: %s", delivered.To, refused.GetSays())
	}
	defer func() { _ = client.Destroy() }()
	message := a2asdk.NewMessage(a2asdk.MessageRoleUser, a2asdk.NewTextPart(delivered.Says))
	answered, err := client.SendMessage(said, &a2asdk.SendMessageRequest{Message: message, Config: &a2asdk.SendMessageConfig{ReturnImmediately: true}})
	if err != nil {
		return "", errors.Wrapf(err, "what laye released for %s was not said to it", delivered.To)
	}
	task := ""
	if info := answered.TaskInfo(); info.TaskID != "" {
		task = string(info.TaskID)
	}
	// Said, not done: whether the turn ran is its Task's state, not this line.
	s.logger.Infow("What laye released for an agent of this node is said to it, as a Task", "to", delivered.To, "tenant", tenant, "by", delivered.From, "task", task)
	if task != "" && len(delivered.Tasks) > 0 {
		following := context.WithoutCancel(said)
		sacred.Go("how a released say's turn ended, told to laye", func() {
			s.tellLayeHowItEnded(following, at, a2asdk.TaskID(task), delivered, tenant)
		})
	}
	return task, nil
}

// "but what ChatGPT or anyone should receive is an easy way to check later what the result is no?"
//
// 「[Fable 5.2] turnedPath is where laye takes how the turn a released say became ended」
// 「[Fable 5.2] (laye-front TURNED).」
const turnedPath = "/laye/collected/turned"

// 「[Fable 5.2] layeTurnAsked is how often the turn's Task is asked after while it runs.」
var layeTurnAsked = 2 * time.Second

// 「[Fable 5.2] layeTurned is what laye is handed of a turn: the Tasks of the says it was,」
// 「[Fable 5.2] the state it ended in as A2A 1.0 names it, and what the agent answered.」
type layeTurned struct {
	Tasks []string `json:"tasks"`
	State string   `json:"state"`
	Says  string   `json:"says"`
}

// 「[Fable 5.2] tellLayeHowItEnded follows the Task the released says became to its end and」
// 「[Fable 5.2] hands laye what the Node Agent answered. laye keeps it on each say's own Task,」
// 「[Fable 5.2] so whoever said it asks after that one Task and is told what came of it.」
func (s *QNTXServer) tellLayeHowItEnded(said context.Context, at string, task a2asdk.TaskID, delivered auth.LayeDelivered, tenant string) {
	client, _, refused := s.ownClient(said, tenant)
	if refused != nil {
		s.logger.Errorw("How a released say's turn ended was not told to laye", "to", delivered.To, "task", task, "error", refused.GetSays())
		return
	}
	defer func() { _ = client.Destroy() }()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(layeTurnAsked):
		}
		got, err := client.GetTask(said, &a2asdk.GetTaskRequest{ID: task})
		if err != nil {
			s.logger.Errorw("How a released say's turn ended was not told to laye", "to", delivered.To, "task", task, "error", err)
			return
		}
		if !got.Status.State.Terminal() {
			continue
		}
		turned := layeTurned{Tasks: delivered.Tasks, State: "TASK_STATE_FAILED"}
		if got.Status.State == a2asdk.TaskStateCompleted {
			turned.State = "TASK_STATE_COMPLETED"
		}
		for _, artifact := range got.Artifacts {
			for _, part := range artifact.Parts {
				turned.Says += part.Text()
			}
		}
		if turned.Says == "" && got.Status.Message != nil {
			for _, part := range got.Status.Message.Parts {
				turned.Says += part.Text()
			}
		}
		// 「[Opus 5.5] The Tasks whoever said it holds here end with the answer too: one」
		// 「[Opus 5.5] asks after the id it was given, at the node it said it to.」
		s.endWhatWasSaid(turned, task, delivered.DID)
		if err := s.handLayeAt(said, at, turnedPath, turned); err != nil {
			s.logger.Errorw("How a released say's turn ended was not told to laye", "to", delivered.To, "task", task, "error", err)
			return
		}
		s.logger.Infow("How a released say's turn ended is told to laye", "to", delivered.To, "task", task, "state", turned.State, "says", len(delivered.Tasks))
		return
	}
}

// "oh, do it"
//
// 「[Opus 5.5] endWhatWasSaid ends each Task of the Node Agent's here that waits on a say」
// 「[Opus 5.5] laye released, as the turn it became ended, and with what it answered. Such」
// 「[Opus 5.5] a Task names its laye Task in why it waits (a2a_connector.go).」
func (s *QNTXServer) endWhatWasSaid(turned layeTurned, delivery a2asdk.TaskID, did string) {
	lines := s.systemTasks(did)
	held, err := s.tasks(lines)
	if err != nil {
		s.logger.Errorw("The Tasks a released turn answered were not ended", "task", delivery, "error", err)
		return
	}
	state := a2asdk.TaskStateFailed
	if turned.State == "TASK_STATE_COMPLETED" {
		state = a2asdk.TaskStateCompleted
	}
	for _, task := range held {
		if task.Status.State != a2asdk.TaskStateInputRequired || task.Status.Message == nil {
			continue
		}
		waits := ""
		for _, part := range task.Status.Message.Parts {
			waits += part.Text()
		}
		if !slices.ContainsFunc(turned.Tasks, func(laye string) bool { return laye != "" && strings.Contains(waits, "laye task "+laye) }) {
			continue
		}
		why := "released at laye and said to the Node Agent as Task " + string(delivery) + ", which did not answer: " + turned.Says
		if err := s.endTask(lines, string(task.ID), state, did, "", turned.Says, why); err != nil {
			s.logger.Errorw("A Task a released turn answered was not ended", "task", task.ID, "turn", delivery, "error", err)
			continue
		}
		s.logger.Infow("A Task a released turn answered is ended with its answer", "task", task.ID, "turn", delivery, "state", state)
	}
}

// nodesPerson is who sees what waits for the Node Agent at laye: the first
// identity am.toml names ROOT.
func (s *QNTXServer) nodesPerson() string {
	if s.authHandler == nil {
		return ""
	}
	if roots := s.authHandler.Roots(); len(roots) > 0 {
		return roots[0]
	}
	return ""
}

// collectGitHubs collects what GitHub said of a pull request for the agent
// to: at laye where am.toml names one, quiet, beside what else waits on its
// person; else here.
func (s *QNTXServer) collectGitHubs(to collectedFor, says string) error {
	own := ""
	if s.authHandler != nil {
		own, _ = s.authHandler.OwnDID()
	}
	_, err := s.collectSaid(s.ctx, to,
		collectedSaid{From: "GitHub", Says: says, At: time.Now(), Quiet: true},
		layeSaid{To: to.Called, ToDID: to.DID, FromDID: own, From: "GitHub", Says: says, Quiet: true})
	return err
}
