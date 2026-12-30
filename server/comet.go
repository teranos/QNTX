package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	answering "github.com/teranos/QNTX/internal/answered"
	"github.com/teranos/QNTX/internal/forge"
	"github.com/teranos/QNTX/internal/herdr"
	"github.com/teranos/QNTX/internal/sacred"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/comet"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

// HandleComet is the comet route (ADR-050); package comet answers it.
func (s *QNTXServer) HandleComet(w http.ResponseWriter, r *http.Request) {
	s.cometHandler().ServeHTTP(w, r)
}

// cometHandler is package comet, answering in the node's JSON and building with the node's GitHub App and nix.
func (s *QNTXServer) cometHandler() comet.Handler {
	return comet.Handler{
		Builder: comet.Builder{Node: cometNode{s}, NixBin: nixBin, Put: s.groundPutAt(), Controls: s.agentsControls(), Sands: s.agentsSands()},
		Ctx:     s.ctx,
		Refuse:  writeError,
		Respond: func(w http.ResponseWriter, status int, data any) { respond(w, s.logger, status, data) },
		Log:     s.logger.Named("comet").Infow,
		Failed:  func(n comet.Name, rev string, err error) { cometFailed(s.logger, n, rev, err) },
	}
}

// "and Comet not working is pretty serious if you ask me."
// "An error belongs to whoever's intention failed."
// 「[Fable 5.2] cometFailed is a comet this node did not build: the node's own intention, kept as its Error as a」
// 「[Fable 5.2] follow it did not dispatch is (followFailed). Its title names the comet and no ground, so the」
// 「[Fable 5.2] same comet failing from the next ground is the same Error.」
func cometFailed(logger *zap.SugaredLogger, n comet.Name, rev string, err error) {
	why := err.Error()
	if rev != "" {
		why = "from ground " + rev + ": " + why
	}
	made := node.Make(errors.What{
		Severity: errors.Err,
		Context:  errors.Context{Surface: "comet"},
		Title:    "the comet of " + n.Base() + " did not build",
		Why:      why,
	})
	answering.Seen(made, answering.Where("cometFailed"))
	logger.Errorw("A comet did not build", "comet", n.Key(), "ground", rev, "error_id", made.ID(), "error", why)
}

// 「[Fable 5.2] groundPutAt is where am.toml says mycelia puts ground on this machine, or empty.」
func (s *QNTXServer) groundPutAt() string {
	if s.deps == nil || s.deps.cfg == nil {
		return ""
	}
	return s.deps.cfg.Agent.Ground
}

// "I can write what governs the agents myself, in my Obsidian, as pbt, and it reaches them without any agent in between."
//
// 「[Opus 5.6] agentsControls is the repository am.toml names, whose controls/ govern every agent this node runs, or none.」
func (s *QNTXServer) agentsControls() comet.Source {
	if s.deps == nil || s.deps.cfg == nil {
		return comet.Source{}
	}
	owner, in, _ := strings.Cut(s.deps.cfg.Agent.Controls, "/")
	repo, folder, _ := strings.Cut(in, "/")
	return comet.Source{Owner: owner, Repo: repo, Folder: folder}
}

// 「[Opus 5.6] agentsSands is where those controls are kept built: beside the agents' Claude Code, root's and」
// 「[Opus 5.6] readable by all, where agents run as a user of their own, else in the node's home.」
func (s *QNTXServer) agentsSands() string {
	if s.agentsCore {
		return herdr.AgentsSands
	}
	home, err := os.UserHomeDir()
	if err != nil {
		s.logger.Errorw("The node's home was not found, so its agents' controls are built nowhere", "error", err)
		return ""
	}
	return filepath.Join(home, ".qntx", "agents-sands")
}

// 「[Opus 5.6] takeControls takes the controls of the node's agents as they are now and builds them, then the」
// 「[Opus 5.6] ground of each agent that does not hold them. One the node does not hold yet has them from its next turn.」
// 「[Opus 5.6] Controls that did not come or did not build are said to said.」
func (s *QNTXServer) takeControls(said func(failed error)) {
	sacred.Go("comet.controls", func() {
		builder := s.cometHandler().Builder
		err := builder.TakeControls(s.ctx)
		if err == nil {
			err = builder.BuildNodeSand(s.ctx)
		}
		if err != nil {
			s.logger.Named("comet").Errorw("The controls of this node's agents are not the ones in their repository", "repo", s.agentsControls().String(), "error", err)
			said(err)
		}
		s.groundTheAgents()
	})
}

// 「[Opus 5.6] controlsMovedBy is whether the push is to the default branch of the repository whose controls govern this node's agents.」
func (s *QNTXServer) controlsMovedBy(push forge.Push) bool {
	controls := s.agentsControls()
	return controls.Repo != "" && push.Repo.Host == forge.GitHub &&
		strings.EqualFold(push.Repo.Path, controls.Owner+"/"+controls.Repo) && push.Branch() == push.DefaultBranch
}

// 「[Opus 5.6] mailControlsFailed mails ROOT, who wrote them, that the controls merged reach no agent, and why, as ground said it.」
func (s *QNTXServer) mailControlsFailed(failed error) {
	logger, repo := s.logger.Named("comet"), s.agentsControls()
	root, found, err := s.authHandler.RootUser()
	if err != nil || !found {
		logger.Errorw("The controls of this node's agents failed and there is no ROOT User to mail", "repo", repo.String(), "error", err)
		return
	}
	title := "The pbt in " + repo.Owner + "/" + repo.Repo + " reached no agent"
	mail := services.DrawnNodeMail("build.failed", title, title+". They hold what they held before.\n\n"+failed.Error()+"\n")
	if _, _, err := s.nodeMailer.SendAsNode(s.ctx, root.ID, mail); err != nil {
		logger.Errorw("The controls of this node's agents failed and the mail saying so was not sent", "repo", repo.String(), "error", err)
	}
}

// 「[Opus 5.6] governedBy is the sand a turn of agent names, none where its ground finds its own, and the controls in it.」
// 「[Opus 5.6] Controls no sand holds yet are waited for as its ground is, and an agent they do not reach is said nothing.」
func (s *QNTXServer) governedBy(ctx context.Context, agent *rootAgent) (string, map[string]string, *protocol.Refusal) {
	builder := s.cometHandler().Builder
	without := func(why string) *protocol.Refusal {
		return &protocol.Refusal{Why: sigil.Failed, Says: agent.called + " is said nothing without the controls that govern it: " + why}
	}
	sand, err := builder.TurnSand(agent.home)
	if err != nil {
		if !comet.Building(agent.home) {
			s.groundAgent(agent.home)
		}
		if waited := comet.BuildEnded(ctx, agent.home); waited != nil {
			return "", nil, without(waited.Error() + ": " + err.Error())
		}
		if sand, err = builder.TurnSand(agent.home); err != nil {
			return "", nil, without(comet.LastBuild(agent.home) + ": " + err.Error())
		}
	}
	pbt, err := builder.Pbt(agent.home, sand)
	if err != nil {
		// 「[Opus 5.6] A sand built before its pbt was kept beside it: said, and the agent holds it all the same.」
		s.logger.Named("comet").Errorw("What governs an agent was not read", "agent", agent.did, "error", err)
		pbt = map[string]string{"unread": err.Error()}
	}
	return sand, pbt, nil
}

// "AS AN A2A AGENT, IT ALSO NEEDS TO SHACKLE ITSELF UNDER GROUND"

// "i wanted ground for the namespace agent under claude first"

// groundHomes is the homes of the agents the node runs under ground: the Node Agent's from its boot,
// a namespace agent's from the first time it is held.
type groundHomes struct {
	mu    sync.Mutex
	homes []string
}

// add keeps home, and says whether it is new.
func (g *groundHomes) add(home string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if slices.Contains(g.homes, home) {
		return false
	}
	g.homes = append(g.homes, home)
	return true
}

// all is every home kept so far.
func (g *groundHomes) all() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.homes)
}

// groundTheAgents builds the ground each agent runs under, where it does not run under one yet.
// Until it does, no turn is said to it (claudePart's ready).
func (s *QNTXServer) groundTheAgents() {
	for _, home := range s.underGround.all() {
		s.groundAgent(home)
	}
}

// 「[Opus 5.6] groundPutLookedAt is how often the node looks whether mycelia put another ground.」
const groundPutLookedAt = time.Minute

// "make sure T get's the latest ground"
//
// 「[Opus 5.6] keepGroundPut gives the node's agents each ground mycelia puts, as it is put. A node that looked」
// 「[Opus 5.6] only at its start and at a turn held b7e4816 on t for twelve hours after mycelia had put 824df19」
// 「[Opus 5.6] (2026-12-29), and so did the ritual box, which is handed the agent's.」
func (s *QNTXServer) keepGroundPut() {
	if s.groundPutAt() == "" {
		return
	}
	s.wg.Go("comet.groundPut", func() {
		ticker := time.NewTicker(groundPutLookedAt)
		defer ticker.Stop()
		taken := ""
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				taken = s.takeGroundPut(taken)
			}
		}
	})
}

// 「[Opus 5.6] takeGroundPut gives every agent the ground mycelia put, where that is not the one taken last, and」
// 「[Opus 5.6] answers which is taken now. Each is taken once, so a build that failed is not begun anew at every look;」
// 「[Opus 5.6] while an agent's ground builds it is left for the next.」
func (s *QNTXServer) takeGroundPut(taken string) string {
	put := s.cometHandler().Builder.CommitPut()
	if put == "" || put == taken || slices.ContainsFunc(s.underGround.all(), comet.Building) {
		return taken
	}
	s.groundTheAgents()
	return put
}

// groundAgent builds the ground of the agent in home, unless it runs under one
// that reaches the node where the agent does, whose settings it then writes again.
func (s *QNTXServer) groundAgent(home string) {
	reach := s.groundReach(home)
	build := func() {
		s.cometHandler().Builder.GroundAgent(s.ctx, home, reach, s.keepGroundReaching(reach), s.logger.Named("comet").Infow)
	}
	err := comet.Under(home)
	if err != nil {
		s.logger.Named("comet").Infow("An agent's ground is built", "home", home, "because", err.Error())
		build()
		return
	}
	// "A signature proves the key, and nothing reusable leaves the node."
	// Ground holds no token: it reaches the node at the agent's door, so one
	// built to reach it elsewhere is built again.
	if built, readErr := os.ReadFile(filepath.Join(home, groundReachFile)); readErr != nil || strings.TrimSpace(string(built)) != reach {
		s.logger.Named("comet").Infow("An agent's ground is built again: it reaches the node elsewhere", "home", home, "reach", reach)
		build()
		return
	}
	if err := s.cometHandler().Builder.PutStands(home); err != nil {
		s.logger.Named("comet").Infow("An agent is given the ground mycelia put", "home", home, "because", err.Error())
		build()
		return
	}
	// A ground that stands holds the sand its grove checkout's rituals make now, or is built again.
	// Its sand is built to reach the node at the agent's door, as its ground
	// is: built to reach the node itself, what the ground says there is
	// nobody's, and Lamplighter's ground say was answered 401.
	if err := comet.SandStands(home, reach); err != nil {
		s.logger.Named("comet").Infow("An agent's ground is built again: its sand does not stand", "home", home, "because", err.Error())
		build()
		return
	}
	if err := s.cometHandler().Builder.NodeSandStands(home); err != nil {
		s.logger.Named("comet").Infow("An agent's ground is built again: it does not hold the node's controls", "home", home, "because", err.Error())
		build()
		return
	}
	// A ground that stands loads from the store a deploy collects (plugin_roots.go): kept, or built again.
	if err := s.keepAgentGround(home); err != nil {
		s.logger.Named("comet").Infow("An agent's ground is built again: what it loads from was not kept", "home", home, "because", err.Error())
		build()
		return
	}
	// A ground that stands is run by the settings this node writes, not by those an older one wrote.
	if err := comet.AgentSettings(home); err != nil {
		s.logger.Named("comet").Infow("An agent's ground is built again: its settings did not write", "home", home, "because", err.Error())
		build()
	}
}

// groundReachFile is where the address an agent's ground was built to reach the node at is kept, beside it.
const groundReachFile = "ground-reach"

// keepGroundReaching is keepAgentGround, and then where the ground built reaches the node, kept.
func (s *QNTXServer) keepGroundReaching(reach string) func(home string) error {
	return func(home string) error {
		if err := s.keepAgentGround(home); err != nil {
			return err
		}
		return errors.Wrapf(os.WriteFile(filepath.Join(home, groundReachFile), []byte(reach+"\n"), 0o600),
			"where the ground in %s reaches the node was not kept", home)
	}
}

// keepAgentGround roots every store path the agent's ground binaries load from beside them, and fetches
// any a collection took: on 2026-10-19 a deploy took its glibc, and the ground stood and ran nothing.
func (s *QNTXServer) keepAgentGround(home string) error {
	for _, built := range []string{comet.AgentGround(home), comet.AgentHook(home), comet.AgentSky(home), comet.AgentDrive(home)} {
		data, err := os.ReadFile(built)
		if err != nil {
			return errors.Wrapf(err, "the agent's %s did not read", built)
		}
		fetched, collected, err := rootStorePaths(s.ctx, filepath.Join(nixBin, "nix-store"), built, data, filepath.Join(filepath.Dir(built), storeRootsDir))
		if err != nil {
			return err
		}
		if collected {
			s.logger.Named("comet").Infow("What an agent's ground loads from had been collected, and is fetched and kept again", "home", home, "binary", built, "fetched", fetched)
		}
	}
	return nil
}

// cometsMovedBy rebuilds each comet the node keeps that the push moves, and names them.
func (s *QNTXServer) cometsMovedBy(push forge.Push) []string {
	logger := s.logger.Named("comet")
	dir, err := comet.Dir()
	if err != nil {
		logger.Errorw("A push arrived and the comets were not looked for", "repo", push.Repo.String(), "error", err)
		return []string{}
	}
	kept, err := comet.Names(dir)
	if err != nil {
		logger.Errorw("A push arrived and the comets the node keeps were not read", "repo", push.Repo.String(), "dir", dir, "error", err)
		return []string{}
	}
	rebuilding := []string{}
	// An agent's ground is built from ground's branch as every comet is.
	// 「[Fable 5.2] Where mycelia puts ground, a push has put nothing yet: the agent's next turn takes it (claudePart).」
	if s.groundPutAt() == "" && strings.EqualFold(push.Repo.Path, comet.Ground.Owner+"/"+comet.Ground.Repo) && push.Branch() == comet.Ground.Branch {
		for _, home := range s.underGround.all() {
			reach := s.groundReach(home)
			s.cometHandler().Builder.GroundAgent(s.ctx, home, reach, s.keepGroundReaching(reach), s.logger.Named("comet").Infow)
			rebuilding = append(rebuilding, "the ground of the agent in "+home)
		}
	}
	if s.controlsMovedBy(push) {
		s.takeControls(s.mailControlsFailed)
		rebuilding = append(rebuilding, "the controls of this node's agents")
	}
	for _, n := range comet.MovedBy(kept, push.Repo.Path, push.Branch(), push.DefaultBranch) {
		if err := s.cometHandler().Start(n); err != nil {
			logger.Errorw("A push moves a comet the node cannot build", "comet", n.Key(), "after", push.After, "error", err)
			continue
		}
		rebuilding = append(rebuilding, n.Key())
	}
	return rebuilding
}

// movedThisWeek is how often owner/repo's default branch moved in the last week: its commits since then, by the node's GitHub App.
func (s *QNTXServer) movedThisWeek(ctx context.Context, owner, repo string) (int, error) {
	since := time.Now().UTC().Add(-7 * 24 * time.Hour).Format(time.RFC3339)
	moved := 0
	for page := int64(1); ; page++ {
		said, err := s.gitHubService().ListCommits(ctx, &protocol.GitHubListCommitsRequest{
			Namespace: auth.NamespaceSystem, Owner: owner, Repo: repo, Since: since, PerPage: 100, Page: page,
		})
		if err != nil {
			return 0, err
		}
		if !said.Success {
			return 0, errors.Newf("GitHub did not list the commits of %s/%s since %s: %s", owner, repo, since, said.Error)
		}
		moved += len(said.Items)
		if len(said.Items) < 100 {
			return moved, nil
		}
	}
}

// cometNode is the node as a comet's build asks it: plugin_build.go's fetching and running.
type cometNode struct{ s *QNTXServer }

func (n cometNode) Latest(ctx context.Context, source comet.Source) (string, error) {
	if n.s.primaryGitHub.held {
		return n.s.primaryGitHub.latest(ctx, source)
	}
	return n.s.buildRev(ctx, cometSource(source))
}

func (n cometNode) Fetch(ctx context.Context, source comet.Source, rev, tarball string) error {
	if n.s.primaryGitHub.held {
		return n.s.primaryGitHub.fetch(ctx, source, rev, tarball)
	}
	return n.s.fetchCore(ctx, cometSource(source), rev, tarball)
}

// TODO(forge): a comet's source is on GitHub until comet.Source names its forge.
// cometSource is a comet's source as a build reads one.
func cometSource(source comet.Source) buildSource {
	return buildSource{Repo: forge.Repo{Host: forge.GitHub, Path: source.Owner + "/" + source.Repo}, Branch: source.Branch}
}

// "cant k use piggyback on what q offers"
// primaryGitHub is a peer's GitHub: its primary's, asked by signing as this node (auth/github_for_peers.go).
type primaryGitHub struct {
	get    auth.GitHubGet
	locate auth.GitHubLocate
	held   bool
}

// latest is the commit source's branch points at now, as the primary asks GitHub.
func (p primaryGitHub) latest(ctx context.Context, source comet.Source) (string, error) {
	asked := githubAPI + "/repos/" + url.PathEscape(source.Owner) + "/" + url.PathEscape(source.Repo) + "/commits?per_page=1&sha=" + url.QueryEscape(source.Branch)
	body, err := p.get(ctx, asked)
	if err != nil {
		return "", errors.Wrapf(err, "the primary did not ask GitHub where %s/%s@%s is", source.Owner, source.Repo, source.Branch)
	}
	var commits []struct {
		SHA string `json:"sha"`
	}
	if err := json.Unmarshal(body, &commits); err != nil {
		return "", errors.Wrapf(err, "GitHub's commits of %s/%s@%s did not read: %s", source.Owner, source.Repo, source.Branch, body)
	}
	// per_page is 1: the one commit GitHub hands back is where the branch is now.
	for _, commit := range commits {
		return commit.SHA, nil
	}
	return "", errors.Newf("GitHub has no commit for %s/%s@%s", source.Owner, source.Repo, source.Branch)
}

// fetch writes source's archive at rev to tarball: from where GitHub points, as the primary asked it.
func (p primaryGitHub) fetch(ctx context.Context, source comet.Source, rev, tarball string) error {
	asked := githubAPI + "/repos/" + url.PathEscape(source.Owner) + "/" + url.PathEscape(source.Repo) + "/tarball/" + url.PathEscape(rev)
	location, err := p.locate(ctx, asked)
	if err != nil {
		return errors.Wrapf(err, "the primary did not ask GitHub where the archive of %s/%s at %s is", source.Owner, source.Repo, rev)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return errors.Wrapf(err, "where GitHub keeps the archive of %s/%s at %s is no request", source.Owner, source.Repo, rev)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return errors.Wrapf(err, "the archive of %s/%s at %s did not come", source.Owner, source.Repo, rev)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		said, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if readErr != nil {
			return errors.Wrapf(readErr, "the archive of %s/%s at %s answered %d, and what it said did not read", source.Owner, source.Repo, rev, resp.StatusCode)
		}
		return errors.Newf("the archive of %s/%s at %s answered %d: %s", source.Owner, source.Repo, rev, resp.StatusCode, said)
	}
	file, err := os.Create(tarball)
	if err != nil {
		return errors.Wrapf(err, "failed to make %s", tarball)
	}
	if written, err := io.Copy(file, resp.Body); err != nil {
		_ = file.Close()
		return errors.Wrapf(err, "failed to write %s/%s at %s to %s after %d bytes", source.Owner, source.Repo, rev, tarball, written)
	}
	if err := file.Close(); err != nil {
		return errors.Wrapf(err, "failed to finish writing %s", tarball)
	}
	return nil
}

func (cometNode) BuildsDir() (string, error) { return buildsDir() }

func (cometNode) Run(ctx context.Context, dir string, env []string, name string, args ...string) error {
	return runBuild(ctx, dir, env, name, args...)
}
