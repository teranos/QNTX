package server

import (
	"encoding/json"
	"net/http"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// What carries a push from this node (ADR-048, Its git): a token the node
// mints as the GitHub App, for one repository, when git asks for it.

// TODO(forge): The route is named for GitHub. The credential is the forge's, asked for by the repository's host.
// A route and no sigil, and no tool (routeTool): on the box the agent took the
// sigil as a tool, and the token went into its context and into a command.
// What asks here is git's credential helper (qntx git credential).
const githubCredentialPath = githubPath + "/credential"

// TODO(forge): x-access-token is GitHub's username for an installation token. Another forge says its own, with the credential.
// gitCredentialUser is the username GitHub takes an installation token under
// over HTTPS.
const gitCredentialUser = "x-access-token"

// HandleGitHubCredential mints a short-lived token of the App's installation
// where one repository is, narrowed to it, and says what it may do with
// contents: one that only reads them is refused by GitHub on a push.
//
// 「[Opus 5.6] A namespace's agent is minted one that reads, for a repository of its namespace (repositoriesOf).」
func (g *gitHub) HandleGitHubCredential(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, governance.Say("answers-post-and-this-was-2", "github-credential-path", githubCredentialPath, "method", r.Method))
		return
	}
	var asked struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
	}
	if err := json.NewDecoder(r.Body).Decode(&asked); err != nil {
		writeError(w, http.StatusBadRequest, governance.Say("what-was-sent-is-not-a-json-2", "error", err.Error()))
		return
	}
	if asked.Owner == "" || asked.Repo == "" {
		writeError(w, http.StatusBadRequest, governance.Say("a-credential-is-minted-for-one-repository", "owner", asked.Owner, "repo", asked.Repo))
		return
	}

	// TODO(forge): Minting a short-lived push credential for one repository is a Forge method (Writer), not GitHubService's InstallationToken. The username it is spent under comes from the forge.
	mint := g.gitHubService().InstallationToken
	if admitted, gated := auth.AdmissionFrom(r.Context()); !gated || !admitted.ReachesEveryNamespace() {
		reads, err := g.host.readsRepository(admitted, asked.Owner, asked.Repo)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !reads {
			writeError(w, http.StatusForbidden, governance.Say("no-repository-of-the-namespace", "repository", asked.Owner+"/"+asked.Repo))
			return
		}
		mint = g.gitHubService().ReadingToken
	}
	minted, err := mint(r.Context(), asked.Owner, asked.Repo)
	var notInstalled services.NoInstallation
	switch {
	case err == nil:
	case errors.As(err, &notInstalled):
		// GitHub answers 404 both where the App is not installed and where
		// there is no such repository: its words are given as they came.
		writeError(w, http.StatusNotFound, err.Error())
		return
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respond(w, g.host.log(), http.StatusOK, map[string]any{
		"username":   gitCredentialUser,
		"password":   minted.Token,
		"expires_at": minted.ExpiresAt,
		"app":        minted.App,
		"contents":   minted.Contents,
	})
}
