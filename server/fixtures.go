package server

// What names a person is a fixture before it leaves the node: ground's scanner
// (ground, controls/fixtures.pbt) is run over what the node hands ROOT's agents
// and over what the App's webhook says left for GitHub in words.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	errors "github.com/teranos/sacred-error"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/comet"
)

// fixturesPredicate is the line the node writes when something left for GitHub
// naming a person, and what the node did about it.
const fixturesPredicate = "fixtures:named"

// scrubber is text with fixtures in place of what names a person, and what was
// found in a line, empty when nothing was. An error is a scanner that did not run.
type scrubber func(ctx context.Context, text string) (scrubbed, found string, err error)

// scrub runs the node's scanner: the one a test stands in, or ground's.
func (s *QNTXServer) scrub(ctx context.Context, text string) (string, string, error) {
	if s.scrubWith != nil {
		return s.scrubWith(ctx, text)
	}
	return s.groundScrub(ctx, text)
}

// groundScrub runs the scrub of a ground this node built for one of its agents.
// A node that built none has no scanner, and says so.
func (s *QNTXServer) groundScrub(ctx context.Context, text string) (string, string, error) {
	var ground string
	for _, home := range s.underGround.all() {
		candidate := comet.AgentGround(home)
		if info, err := os.Stat(candidate); err == nil && info.Mode().Perm()&0o100 != 0 {
			ground = candidate
			break
		}
	}
	if ground == "" {
		return "", "", errors.New("no agent of this node runs under a built ground, so there is no scanner to run")
	}
	cmd := exec.CommandContext(ctx, ground, "scrub")
	cmd.Stdin = strings.NewReader(text)
	var out, said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &said
	if err := cmd.Run(); err != nil {
		return "", "", errors.Wrapf(err, "%s scrub did not run: %s", ground, strings.TrimSpace(said.String()))
	}
	// A ground from before scrub reads stdin as a hook event and prints nothing:
	// that is no answer, not a clean one.
	if len(text) > 0 && out.Len() == 0 {
		return "", "", errors.Newf("%s scrub answered nothing, so it is a ground from before scrub: the agent's ground has to be built again", ground)
	}
	return out.String(), scrubFound(said.String()), nil
}

// 「[Opus 5.5] scrubFound is what ground scrub found, from its stderr: the lines it starts」
// 「[Opus 5.5] with "ground scrub:" (Ground-Code source/scrubcmd.d). Anything else ground」
// 「[Opus 5.5] says there is not a finding.」
// 「[Claude] A ground whose sand did not load says so on stderr and goes on with the floor: "ground: …」
// 「[Claude] the sand did not load: Dynamic loading not supported. held: the floor". Read as found, it」
// 「[Claude] failed every push the node saw from 17 December 2026 on.」
func scrubFound(said string) string {
	var found []string
	for _, line := range strings.Split(said, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "ground scrub:"); ok {
			if rest = strings.TrimSpace(rest); rest != "" {
				found = append(found, rest)
			}
		}
	}
	return strings.Join(found, "; ")
}

// rootsAgent is whether the caller is one of ROOT's agents, by its token's
// label: the Node Agent, or an element agent (ADR-048, ADR-054).
func rootsAgent(admitted auth.Admission) bool {
	g := admitted.Grant
	return g != nil && (g.Label == auth.NodeAgentLabel || strings.HasPrefix(g.Label, auth.ElementAgentLabel+":"))
}

// fixtured is a tool's answer as one of ROOT's agents reads it: with fixtures
// in place of what names a person. An answer the scanner could not run over is
// not handed on. Anyone else reads the answer as it is.
func (s *QNTXServer) fixtured(ctx context.Context, admitted auth.Admission, result *mcp.CallToolResult) *mcp.CallToolResult {
	if result == nil || !rootsAgent(admitted) {
		return result
	}
	for i, c := range result.Content {
		text, ok := c.(*mcp.TextContent)
		if !ok {
			continue
		}
		scrubbed, found, err := s.scrubSaid(ctx, text.Text)
		if err != nil {
			return refused("the answer was not handed on: it could not be made into fixtures: %v", err)
		}
		// What the scanner counted, by shape, is on the call's line: the calls
		// of 6SION nobody answered were the ones whose answer carried a mail address.
		if found != "" {
			mcpAskedOf(ctx).says("fixtures_found", found)
		}
		result.Content[i] = &mcp.TextContent{Text: scrubbed}
	}
	if raw, ok := result.StructuredContent.(json.RawMessage); ok && len(raw) > 0 {
		mcpAskedOf(ctx).now(mcpMakingStructuredFixtures)
		scrubbed, _, err := s.scrubJSON(ctx, raw)
		if err != nil {
			return refused("the answer was not handed on: it could not be made into fixtures: %v", err)
		}
		result.StructuredContent = json.RawMessage(scrubbed)
	}
	return result
}

// scrubSaid is a tool's text with fixtures: JSON by its strings, and anything
// else as the text it is.
func (s *QNTXServer) scrubSaid(ctx context.Context, text string) (string, string, error) {
	if json.Valid([]byte(text)) {
		scrubbed, found, err := s.scrubJSON(ctx, []byte(text))
		return string(scrubbed), found, err
	}
	return s.scrub(ctx, text)
}

// jsonBetween stands between the strings of a JSON value handed to the scanner
// as one text: a line of its own that no shape the scanner knows runs across.
const jsonBetween = "\n\x1f\n"

// scrubJSON is a JSON value with fixtures in its strings, keys and values, and
// what was found. The scanner reads the strings and never the JSON.
//
// 6SION: read as text, the escape before an address was taken for the
// address's own letters. What was left of it was not JSON, the MCP server
// could not marshal it, and it answered the caller nothing.
func (s *QNTXServer) scrubJSON(ctx context.Context, raw []byte) ([]byte, string, error) {
	read := json.NewDecoder(bytes.NewReader(raw))
	read.UseNumber()
	var held any
	if err := read.Decode(&held); err != nil {
		return nil, "", errors.Wrap(err, "the answer did not read as JSON")
	}
	words := jsonWords(held, nil)
	if len(words) == 0 {
		return raw, "", nil
	}
	// The unit separator is only ever the middle of jsonBetween: a string that
	// holds it anywhere could meet a separator beside it and move the split.
	// Such strings are handed to the scanner together apart from the rest,
	// between a separator whose middle byte none of them holds: two scans for
	// an answer, however many strings hold the byte.
	back := make([]string, len(words))
	var plain, holding []int
	for i, word := range words {
		if strings.Contains(word, "\x1f") {
			holding = append(holding, i)
		} else {
			plain = append(plain, i)
		}
	}
	var founds []string
	if len(plain) > 0 {
		found, err := s.scrubBetween(ctx, words, plain, jsonBetween, back)
		if err != nil {
			return nil, "", err
		}
		if found != "" {
			founds = append(founds, found)
		}
	}
	if len(holding) > 0 {
		between, ok := jsonBetweenFor(words, holding)
		if !ok {
			return nil, "", errors.Newf("%d strings of the answer hold \\x1f, and between them they hold every other byte there is to stand between them for the scanner (%q)", len(holding), jsonOtherBetween)
		}
		found, err := s.scrubBetween(ctx, words, holding, between, back)
		if err != nil {
			return nil, "", err
		}
		if found != "" {
			founds = append(founds, found)
		}
	}
	found := strings.Join(founds, "; ")
	with, err := jsonWith(held, &back)
	if err != nil {
		return nil, "", err
	}
	written, err := json.Marshal(with)
	if err != nil {
		return nil, "", errors.Wrap(err, "the answer with its fixtures did not marshal")
	}
	return written, found, nil
}

// jsonOtherBetween are the bytes that stand in the middle of a separator for
// strings that hold \x1f: the other ASCII separators. ground's scanner
// (source/pii.d) reads none of them as part of a mail address, an IPv4
// address, a postal code or a street, as it reads none of \x1f.
const jsonOtherBetween = "\x1e\x1d\x1c"

// jsonBetweenFor is a separator for the words at which, its middle byte one
// that none of them holds, and false when they hold every one of
// jsonOtherBetween.
func jsonBetweenFor(words []string, which []int) (string, bool) {
	for _, middle := range jsonOtherBetween {
		held := slices.ContainsFunc(which, func(i int) bool { return strings.ContainsRune(words[i], middle) })
		if !held {
			return "\n" + string(middle) + "\n", true
		}
	}
	return "", false
}

// scrubBetween hands the words at which to the scanner in one text, between,
// whose middle byte none of them holds, and writes what came back into back.
func (s *QNTXServer) scrubBetween(ctx context.Context, words []string, which []int, between string, back []string) (string, error) {
	joined := make([]string, len(which))
	for j, i := range which {
		joined[j] = words[i]
	}
	scrubbed, found, err := s.scrub(ctx, strings.Join(joined, between))
	if err != nil {
		return "", err
	}
	split := strings.Split(scrubbed, between)
	if len(split) != len(joined) {
		return "", errors.Newf("the scanner was handed %d strings of the answer and gave %d back", len(joined), len(split))
	}
	for j, i := range which {
		back[i] = split[j]
	}
	return found, nil
}

// jsonKeys are an object's keys in the one order its strings are read and
// written back in.
func jsonKeys(object map[string]any) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// jsonWords are every string of a JSON value, keys and values, after into.
func jsonWords(value any, into []string) []string {
	switch held := value.(type) {
	case string:
		into = append(into, held)
	case []any:
		for _, each := range held {
			into = jsonWords(each, into)
		}
	case map[string]any:
		for _, key := range jsonKeys(held) {
			into = append(into, key)
			into = jsonWords(held[key], into)
		}
	}
	return into
}

// jsonWith is a JSON value with words in place of its strings, taken from the
// front of words in the order jsonWords read them. Two keys of one object that
// are one key with their fixtures are an error: one of them would be lost.
func jsonWith(value any, words *[]string) (any, error) {
	next := func() string {
		word := (*words)[0]
		*words = (*words)[1:]
		return word
	}
	switch held := value.(type) {
	case string:
		return next(), nil
	case []any:
		with := make([]any, len(held))
		for i, each := range held {
			each, err := jsonWith(each, words)
			if err != nil {
				return nil, err
			}
			with[i] = each
		}
		return with, nil
	case map[string]any:
		with := make(map[string]any, len(held))
		for _, key := range jsonKeys(held) {
			named := next()
			if _, taken := with[named]; taken {
				return nil, errors.Newf("two keys of an object are both %q with their fixtures", named)
			}
			each, err := jsonWith(held[key], words)
			if err != nil {
				return nil, err
			}
			with[named] = each
		}
		return with, nil
	}
	return value, nil
}

// The parts of GitHub's deliveries that are words somebody wrote.
type gitHubWordsEvent struct {
	Action      string `json:"action"`
	Before      string `json:"before"`
	After       string `json:"after"`
	Deleted     bool   `json:"deleted"`
	Number      int64  `json:"number"`
	PullRequest struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	} `json:"pull_request"`
	Issue struct {
		Number int64  `json:"number"`
		Title  string `json:"title"`
		Body   string `json:"body"`
	} `json:"issue"`
	Comment struct {
		ID   int64  `json:"id"`
		Body string `json:"body"`
	} `json:"comment"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

// fixturesFromGitHub reads one delivery of the App's webhook for words that
// left for GitHub, puts fixtures where one names a person, and names what it
// touched. A title, a body or a comment is written back as the App.
func (s *QNTXServer) fixturesFromGitHub(ctx context.Context, event string, body []byte) ([]string, error) {
	var e gitHubWordsEvent
	if err := json.Unmarshal(body, &e); err != nil {
		return nil, errors.Wrapf(err, "the %s event is not readable JSON", event)
	}
	owner, repo, named := strings.Cut(e.Repository.FullName, "/")
	if !named {
		return []string{}, nil
	}
	as := services.AsInstallation(ctx)
	switch event {
	case "push":
		if e.Deleted || e.After == "" {
			return []string{}, nil
		}
		return s.pushedWords(as, owner, repo, e.Before, e.After)
	case "pull_request":
		if !wordsMoved(e.Action) {
			return []string{}, nil
		}
		return s.wordsWrittenBack(as, e.Repository.FullName, e.PullRequest.Title+"\n"+e.PullRequest.Body, func(ctx context.Context, title, text string) error {
			answered, err := s.gitHubService().UpdateAPullRequest(ctx, &protocol.GitHubUpdateAPullRequestRequest{Owner: owner, Repo: repo, PullNumber: e.Number, Title: title, Body: text})
			return wrote(answered.GetSuccess(), answered.GetError(), err)
		}, "#"+strconv.FormatInt(e.Number, 10))
	case "issues":
		if !wordsMoved(e.Action) {
			return []string{}, nil
		}
		return s.wordsWrittenBack(as, e.Repository.FullName, e.Issue.Title+"\n"+e.Issue.Body, func(ctx context.Context, title, text string) error {
			answered, err := s.gitHubService().UpdateAnIssue(ctx, &protocol.GitHubUpdateAnIssueRequest{Owner: owner, Repo: repo, IssueNumber: e.Issue.Number, Title: structpb.NewStringValue(title), Body: text})
			return wrote(answered.GetSuccess(), answered.GetError(), err)
		}, "#"+strconv.FormatInt(e.Issue.Number, 10))
	case "issue_comment":
		if !wordsMoved(e.Action) {
			return []string{}, nil
		}
		return s.wordsWrittenBack(as, e.Repository.FullName, "\n"+e.Comment.Body, func(ctx context.Context, _, text string) error {
			answered, err := s.gitHubService().UpdateAnIssueComment(ctx, &protocol.GitHubUpdateAnIssueCommentRequest{Owner: owner, Repo: repo, CommentId: e.Comment.ID, Body: text})
			return wrote(answered.GetSuccess(), answered.GetError(), err)
		}, "#"+strconv.FormatInt(e.Issue.Number, 10)+" comment "+strconv.FormatInt(e.Comment.ID, 10))
	case "pull_request_review_comment":
		if !wordsMoved(e.Action) {
			return []string{}, nil
		}
		return s.wordsWrittenBack(as, e.Repository.FullName, "\n"+e.Comment.Body, func(ctx context.Context, _, text string) error {
			answered, err := s.gitHubService().UpdateAReviewCommentForAPullRequest(ctx, &protocol.GitHubUpdateAReviewCommentForAPullRequestRequest{Owner: owner, Repo: repo, CommentId: e.Comment.ID, Body: text})
			return wrote(answered.GetSuccess(), answered.GetError(), err)
		}, "review comment "+strconv.FormatInt(e.Comment.ID, 10))
	}
	return []string{}, nil
}

// wordsMoved is an action that put words on GitHub or changed them.
func wordsMoved(action string) bool {
	switch action {
	case "opened", "edited", "created", "reopened", "synchronize":
		return true
	}
	return false
}

// wrote is what writing back came to, as one error.
func wrote(success bool, said string, err error) error {
	if err != nil {
		return err
	}
	if !success {
		return errors.New(said)
	}
	return nil
}

// wordsWrittenBack scrubs the title and text of one thing on GitHub and, when
// a fixture took a place, writes both back and writes the line down. The first
// line of words is the title; the rest the body.
func (s *QNTXServer) wordsWrittenBack(ctx context.Context, repo, words string, write func(ctx context.Context, title, text string) error, what string) ([]string, error) {
	scrubbed, found, err := s.scrub(ctx, words)
	if err != nil {
		return nil, errors.Wrapf(err, "%s %s was not checked", repo, what)
	}
	if found == "" {
		return []string{}, nil
	}
	title, text, _ := strings.Cut(scrubbed, "\n")
	if err := write(ctx, title, text); err != nil {
		return nil, errors.Wrapf(err, "%s %s carries %s, and the fixtures were not written back", repo, what, found)
	}
	subject := repo + " " + what
	if err := s.approvalLine(s.nodeActor(), subject, fixturesPredicate, repo, map[string]any{"found": found, "written_back": true}); err != nil {
		return nil, err
	}
	return []string{subject}, nil
}

// pushedWords reads what a push added, line by line, and marks the commit
// failed by the name of each file whose added lines name a person: a commit
// cannot be written back, so it is refused where it stands.
func (s *QNTXServer) pushedWords(ctx context.Context, owner, repo, before, after string) ([]string, error) {
	full := owner + "/" + repo
	var files []*protocol.GitHubCommitsCommitsDiffEntry
	if before == "" || strings.Trim(before, "0") == "" {
		// A branch GitHub has not seen before compares to nothing: its head alone is read.
		got, err := s.gitHubService().GetACommit(ctx, &protocol.GitHubGetACommitRequest{Owner: owner, Repo: repo, Ref: after})
		if err := wrote(got.GetSuccess(), got.GetError(), err); err != nil {
			return nil, errors.Wrapf(err, "the commit %s of %s was not read", after, full)
		}
		files = got.GetFiles()
	} else {
		got, err := s.gitHubService().CompareTwoCommits(ctx, &protocol.GitHubCompareTwoCommitsRequest{Owner: owner, Repo: repo, Basehead: before + "..." + after})
		if err := wrote(got.GetSuccess(), got.GetError(), err); err != nil {
			return nil, errors.Wrapf(err, "%s...%s of %s was not compared", before, after, full)
		}
		files = got.GetFiles()
	}
	named := []string{}
	for _, f := range files {
		_, found, err := s.scrub(ctx, addedLines(f.GetPatch()))
		if err != nil {
			return nil, errors.Wrapf(err, "%s of %s at %s was not checked", f.GetFilename(), full, after)
		}
		if found != "" {
			named = append(named, f.GetFilename()+": "+found)
		}
	}
	if len(named) == 0 {
		return []string{}, nil
	}
	description := strings.Join(named, "; ")
	if len(description) > 140 {
		description = description[:137] + "..."
	}
	answered, err := s.gitHubService().CreateACommitStatus(ctx, &protocol.GitHubCreateACommitStatusRequest{
		Owner: owner, Repo: repo, Sha: after, State: "failure", Context: "fixtures", Description: description,
	})
	if err := wrote(answered.GetSuccess(), answered.GetError(), err); err != nil {
		return nil, errors.Wrapf(err, "%s at %s adds a line that names a person (%s), and the commit was not marked", full, after, description)
	}
	subject := full + "@" + after
	if err := s.approvalLine(s.nodeActor(), subject, fixturesPredicate, full, map[string]any{"found": named, "status": "failure"}); err != nil {
		return nil, err
	}
	return []string{subject}, nil
}

// addedLines is what a patch adds, the lines alone.
func addedLines(patch string) string {
	var added strings.Builder
	for _, line := range strings.Split(patch, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			added.WriteString(line[1:])
			added.WriteByte('\n')
		}
	}
	return added.String()
}
