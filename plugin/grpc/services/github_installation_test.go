package services

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
)

// installedOn is a GitHub where the App is installed on teranos/QNTX and mints
// a token that lasts until expires, and answers anything else with answer.
func installedOn(expires time.Time, answer http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/teranos/QNTX/installation":
			answerJSON(200, `{"id": 7, "app_slug": "the-app"}`)(w, r)
		case "POST /app/installations/7/access_tokens":
			body, _ := json.Marshal(map[string]any{
				"token": "ghs_minted", "expires_at": expires.UTC().Format(time.RFC3339),
				"permissions": map[string]string{"contents": "write"},
			})
			answerJSON(201, string(body))(w, r)
		default:
			answer(w, r)
		}
	}
}

func routesOf(seen *[]seenRequest) []string {
	var routes []string
	for _, r := range *seen {
		routes = append(routes, r.Method+" "+r.Path)
	}
	return routes
}

// An agent the node hosts holds no token and stands in no namespace's shoes
// on GitHub: what it asks is spent as the App's installation where the
// repository is (ADR-048).
func TestACallAsTheInstallationSpendsTheTokenTheAppMints(t *testing.T) {
	s, seen := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"},
		installedOn(time.Now().Add(time.Hour), answerJSON(201, `{"number": 12, "html_url": "https://github.com/teranos/QNTX/pull/12"}`)))

	resp, err := s.CreateAPullRequest(AsInstallation(context.Background()), &protocol.GitHubCreateAPullRequestRequest{
		Owner: "teranos", Repo: "QNTX", Title: "A change", Head: "a-branch", Base: "main",
	})
	require.NoError(t, err)
	require.True(t, resp.Success, resp.Error)
	assert.Equal(t, int64(12), resp.Number)

	assert.Equal(t, []string{
		"GET /repos/teranos/QNTX/installation",
		"POST /app/installations/7/access_tokens",
		"POST /repos/teranos/QNTX/pulls",
	}, routesOf(seen))
	assert.Equal(t, "Bearer the-apps-jwt", (*seen)[0].Header.Get("Authorization"))
	assert.Equal(t, "Bearer ghs_minted", (*seen)[2].Header.Get("Authorization"))
}

// A token still good is spent again: the App is asked once for what lasts an hour.
func TestAnInstallationTokenIsMintedOnceWhileItLasts(t *testing.T) {
	s, seen := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"},
		installedOn(time.Now().Add(time.Hour), answerJSON(200, `[]`)))
	as := AsInstallation(context.Background())

	for range 3 {
		resp, err := s.ListPullRequests(as, &protocol.GitHubListPullRequestsRequest{Owner: "teranos", Repo: "QNTX"})
		require.NoError(t, err)
		require.True(t, resp.Success, resp.Error)
	}
	assert.Equal(t, []string{
		"GET /repos/teranos/QNTX/installation",
		"POST /app/installations/7/access_tokens",
		"GET /repos/teranos/QNTX/pulls",
		"GET /repos/teranos/QNTX/pulls",
		"GET /repos/teranos/QNTX/pulls",
	}, routesOf(seen))
}

// One about to run out is not spent: GitHub would refuse it mid-call.
func TestAnInstallationTokenAboutToExpireIsMintedAgain(t *testing.T) {
	s, seen := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"},
		installedOn(time.Now().Add(30*time.Second), answerJSON(200, `[]`)))
	as := AsInstallation(context.Background())

	for range 2 {
		resp, err := s.ListPullRequests(as, &protocol.GitHubListPullRequestsRequest{Owner: "teranos", Repo: "QNTX"})
		require.NoError(t, err)
		require.True(t, resp.Success, resp.Error)
	}
	assert.Len(t, *seen, 6, "a token with seconds left was spent again: %v", routesOf(seen))
}

// What names no repository cannot be placed under an installation, and says so
// before GitHub is asked anything.
func TestACallAsTheInstallationThatNamesNoRepositoryIsRefused(t *testing.T) {
	s, seen := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"}, answerJSON(200, `{}`))
	resp, err := s.RateLimit(AsInstallation(context.Background()), &protocol.GitHubRateLimitRequest{})
	require.NoError(t, err)
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Error, "names no repository")
	assert.Empty(t, *seen)
}

// 「[Opus 5.5] installedNowhereNear is a GitHub where the App has one installation, 7, and」
// 「[Opus 5.5] no installation of it sees the repository asked for.」
func installedNowhereNear(expires time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /app/installations":
			answerJSON(200, `[{"id": 7, "app_slug": "the-app"}]`)(w, r)
		case "POST /app/installations/7/access_tokens":
			body, _ := json.Marshal(map[string]any{"token": "ghs_installation", "expires_at": expires.UTC().Format(time.RFC3339)})
			answerJSON(201, string(body))(w, r)
		default:
			answerJSON(404, `{"message": "Not Found"}`)(w, r)
		}
	}
}

// Where the App is not installed the call is refused in GitHub's words, and no
// namespace's token is spent in its place.
func TestACallAsTheInstallationWhereTheAppIsNotInstalledIsRefused(t *testing.T) {
	s, seen := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"}, installedNowhereNear(time.Now().Add(time.Hour)))
	resp, err := s.ListPullRequests(AsInstallation(context.Background()), &protocol.GitHubListPullRequestsRequest{Namespace: "garden", Owner: "elsewhere", Repo: "thing"})
	require.NoError(t, err)
	assert.False(t, resp.Success)
	assert.Contains(t, resp.Error, "no installation of the App was found for elsewhere/thing")
	assert.Contains(t, resp.Error, "Not Found")
	assert.Equal(t, []string{
		"GET /repos/elsewhere/thing/installation",
		"GET /app/installations",
		"POST /app/installations/7/access_tokens",
		"GET /repos/elsewhere/thing",
	}, routesOf(seen))
	for _, r := range *seen {
		assert.NotEqual(t, "Bearer ghp_garden", r.Header.Get("Authorization"), "the namespace's token was spent on %s %s", r.Method, r.Path)
	}
}

// 「That is a renamed repo. Our software can't seemingly handle it when normal
// stuff like that happens」: teranos/ground is Ground-Institute/Ground-Code, the
// 「[Opus 5.5] App is installed there, and git still asked for teranos/ground every two」
// 「[Opus 5.5] minutes and was refused. GitHub follows the old name to the repository, and」
// 「[Opus 5.5] the credential is minted for it under the name it has now.」
func TestARenamedRepositoryIsMintedForUnderTheNameItHasNow(t *testing.T) {
	s, seen := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"}, renamedGround(time.Now().Add(time.Hour)))

	minted, err := s.InstallationToken(context.Background(), "teranos", "ground")
	require.NoError(t, err)
	assert.Equal(t, "ghs_7", minted.Token)
	assert.Equal(t, "the-app", minted.App)

	narrowed := (*seen)[len(*seen)-1]
	assert.Equal(t, "POST /app/installations/7/access_tokens", narrowed.Method+" "+narrowed.Path)
	assert.JSONEq(t, `{"repositories": ["Ground-Code"]}`, narrowed.Body, "the token is narrowed to the repository under the name it has now")

	// 「[Opus 5.5] Asked again by the old name, what was minted is given again: GitHub is」
	// 「[Opus 5.5] not asked where it went every two minutes.」
	asked := len(*seen)
	again, err := s.InstallationToken(context.Background(), "teranos", "ground")
	require.NoError(t, err)
	assert.Equal(t, minted.Token, again.Token)
	assert.Len(t, *seen, asked)
}

// 「[Opus 5.5] A reading token asked by the old name only reads under the new one, and is」
// 「[Opus 5.5] not what a push is given by either name.」
func TestARenamedRepositorysReadingTokenOnlyReads(t *testing.T) {
	s, seen := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"}, renamedGround(time.Now().Add(time.Hour)))

	_, err := s.ReadingToken(context.Background(), "teranos", "ground")
	require.NoError(t, err)
	narrowed := (*seen)[len(*seen)-1]
	assert.Equal(t, "POST /app/installations/7/access_tokens", narrowed.Method+" "+narrowed.Path)
	assert.JSONEq(t, `{"repositories": ["Ground-Code"], "permissions": {"contents": "read"}}`, narrowed.Body)

	asked := len(*seen)
	for _, name := range [][2]string{{"teranos", "ground"}, {"Ground-Institute", "Ground-Code"}} {
		_, err := s.InstallationToken(context.Background(), name[0], name[1])
		require.NoError(t, err)
	}
	var pushes []string
	for _, r := range (*seen)[asked:] {
		if r.Method == http.MethodPost {
			pushes = append(pushes, r.Body)
		}
	}
	require.NotEmpty(t, pushes, "a push was given the reading token")
	assert.JSONEq(t, `{"repositories": ["Ground-Code"]}`, pushes[0])
}

// 「[Opus 5.5] renamedGround is a GitHub where teranos/ground is now」
// 「[Opus 5.5] Ground-Institute/Ground-Code, which installation 7 of the App holds and」
// 「[Opus 5.5] installation 3 does not see.」
func renamedGround(expires time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/teranos/ground/installation":
			answerJSON(404, `{"message": "Not Found"}`)(w, r)
		case "GET /app/installations":
			answerJSON(200, `[{"id": 3, "app_slug": "the-app"}, {"id": 7, "app_slug": "the-app"}]`)(w, r)
		case "POST /app/installations/3/access_tokens", "POST /app/installations/7/access_tokens":
			body, _ := json.Marshal(map[string]any{
				"token": "ghs_" + r.URL.Path[len("/app/installations/"):len("/app/installations/")+1], "expires_at": expires.UTC().Format(time.RFC3339),
				"permissions": map[string]string{"contents": "write"},
			})
			answerJSON(201, string(body))(w, r)
		case "GET /repos/teranos/ground":
			// 「[Opus 5.5] Installation 3 does not see it; 7 is where it went.」
			if r.Header.Get("Authorization") != "Bearer ghs_7" {
				answerJSON(404, `{"message": "Not Found"}`)(w, r)
				return
			}
			http.Redirect(w, r, "/repositories/1170184511", http.StatusMovedPermanently)
		case "GET /repositories/1170184511":
			answerJSON(200, `{"id": 1170184511, "name": "Ground-Code", "full_name": "Ground-Institute/Ground-Code", "owner": {"login": "Ground-Institute"}}`)(w, r)
		case "GET /repos/Ground-Institute/Ground-Code/installation":
			answerJSON(200, `{"id": 7, "app_slug": "the-app"}`)(w, r)
		default:
			answerJSON(500, `{"message": "not asked for in this test"}`)(w, r)
		}
	}
}

// 「[Opus 5.5] What GitHub answers under the same name is not a rename: a repository the」
// 「[Opus 5.5] App can read and is not installed on is refused as it was.」
func TestARepositoryFoundUnderItsOwnNameIsNotARename(t *testing.T) {
	s, _ := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"}, func(w http.ResponseWriter, r *http.Request) {
		if r.Method+" "+r.URL.Path == "GET /repos/someone/public" {
			answerJSON(200, `{"name": "Public", "full_name": "Someone/Public", "owner": {"login": "Someone"}}`)(w, r)
			return
		}
		installedNowhereNear(time.Now().Add(time.Hour))(w, r)
	})
	_, err := s.InstallationToken(context.Background(), "someone", "public")
	require.Error(t, err)
	assert.ErrorAs(t, err, &NoInstallation{})
}

// 「[Opus 5.5] Where the App's installations could not be listed, whether the repository」
// 「[Opus 5.5] was renamed is not known, and is not said to be no installation.」
func TestARenameNotLearnedIsNotNoInstallation(t *testing.T) {
	s, _ := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/app/installations" {
			answerJSON(502, `{"message": "Bad Gateway"}`)(w, r)
			return
		}
		answerJSON(404, `{"message": "Not Found"}`)(w, r)
	})
	_, err := s.InstallationToken(context.Background(), "teranos", "ground")
	require.Error(t, err)
	assert.NotErrorAs(t, err, &NoInstallation{})
	assert.Contains(t, err.Error(), "renamed")
	assert.Contains(t, err.Error(), "502")
}

// A node that cannot sign as the App is not an App that is not installed, and
// neither is a GitHub that answers anything but 404: each is said as it is.
func TestOnlyGitHubsNotFoundIsTheAppNotInstalled(t *testing.T) {
	keyless, _ := fakeGitHub(t, answerJSON(200, `{}`))
	_, err := keyless.InstallationToken(context.Background(), "teranos", "QNTX")
	require.Error(t, err)
	assert.NotErrorAs(t, err, &NoInstallation{})
	assert.Contains(t, err.Error(), "private_key")

	down, _ := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"}, answerJSON(502, `{"message": "Bad Gateway"}`))
	_, err = down.InstallationToken(context.Background(), "teranos", "QNTX")
	require.Error(t, err)
	assert.NotErrorAs(t, err, &NoInstallation{})
	assert.Contains(t, err.Error(), "502")

	absent, _ := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"}, installedNowhereNear(time.Now().Add(time.Hour)))
	_, err = absent.InstallationToken(context.Background(), "teranos", "QNTX")
	require.Error(t, err)
	assert.ErrorAs(t, err, &NoInstallation{})
}

// GitHubService is asked by the name of an operation and what it takes, as
// JSON, by whatever reaches it without a compiled request in hand.
func TestGitHubServiceIsAskedByOperationName(t *testing.T) {
	s, seen := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"},
		installedOn(time.Now().Add(time.Hour), answerJSON(201, `{"number": 12, "html_url": "https://github.com/teranos/QNTX/pull/12", "draft": true}`)))

	answered, err := s.Ask(AsInstallation(context.Background()), "CreateAPullRequest",
		[]byte(`{"owner": "teranos", "repo": "QNTX", "title": "A change", "head": "a-branch", "base": "main", "draft": true}`))
	require.NoError(t, err)

	var pull struct {
		Success bool   `json:"success"`
		Number  int64  `json:"number,string"`
		HTMLURL string `json:"html_url"`
	}
	require.NoError(t, json.Unmarshal(answered, &pull), "answered %s", answered)
	assert.True(t, pull.Success)
	assert.Equal(t, int64(12), pull.Number)
	assert.Equal(t, "https://github.com/teranos/QNTX/pull/12", pull.HTMLURL)
	assert.JSONEq(t, `{"title": "A change", "head": "a-branch", "base": "main", "draft": true}`, (*seen)[2].Body)
}

// An operation it does not have, and a field the operation does not take, are
// said by name: whoever asks reads what to change.
func TestGitHubServiceSaysWhatItWasAskedThatItDoesNotHave(t *testing.T) {
	s, seen := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"}, answerJSON(200, `{}`))

	_, err := s.Ask(AsInstallation(context.Background()), "OpenAPullRequest", []byte(`{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "OpenAPullRequest")

	_, err = s.Ask(AsInstallation(context.Background()), "CreateAPullRequest", []byte(`{"owner": "teranos", "repo": "QNTX", "tittle": "x"}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tittle")
	assert.Empty(t, *seen)
}

// On the box the agent asked for a credential as a tool, and the token went
// into its context and from there into its transcript. What answers with a
// credential is the node's own to ask: it is not asked by name, and not listed.
func TestWhatAnswersWithACredentialIsNotAskedByName(t *testing.T) {
	s, seen := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"},
		installedOn(time.Now().Add(time.Hour), answerJSON(200, `{}`)))

	_, err := s.Ask(AsInstallation(context.Background()), "CreateAnInstallationAccessTokenForAnApp", []byte(`{"installation_id": 7}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "credential")
	assert.Empty(t, *seen)

	for _, op := range GitHubOperations() {
		assert.NotEqual(t, "CreateAnInstallationAccessTokenForAnApp", op.GetOperation())
	}
}

// What can be asked is listed, each with where it goes on GitHub and what it takes.
func TestGitHubServiceListsWhatCanBeAsked(t *testing.T) {
	var pulls *protocol.GitHubOperation
	for _, op := range GitHubOperations() {
		if op.GetOperation() == "CreateAPullRequest" {
			pulls = op
			break
		}
	}
	require.NotNil(t, pulls, "CreateAPullRequest is not listed")
	assert.Equal(t, http.MethodPost, pulls.Method)
	assert.Equal(t, "/repos/{owner}/{repo}/pulls", pulls.Path)
	assert.Contains(t, pulls.Takes, "title")
	assert.Contains(t, pulls.Takes, "head")
	assert.NotContains(t, pulls.Takes, "namespace", "namespace is GitHubService's own, and an installation spends none")
}

// A plugin built on another machine is its workflow run's artifact, read as
// the App's installation where the repository is. GitHub answers at a signed
// URL, which the client follows.
func TestAnArtifactIsReadAsTheInstallation(t *testing.T) {
	s, seen := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"},
		installedOn(time.Now().Add(time.Hour), func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/teranos/QNTX/actions/artifacts/42/zip":
				http.Redirect(w, r, "/signed/artifact.zip", http.StatusFound)
			case "/signed/artifact.zip":
				_, _ = w.Write([]byte("zip bytes"))
			default:
				http.NotFound(w, r)
			}
		}))

	body, err := s.Artifact(context.Background(), "teranos", "QNTX", 42)
	require.NoError(t, err)
	got, err := io.ReadAll(body)
	require.NoError(t, err)
	require.NoError(t, body.Close())
	assert.Equal(t, "zip bytes", string(got))

	assert.Equal(t, []string{
		"GET /repos/teranos/QNTX/installation",
		"POST /app/installations/7/access_tokens",
		"GET /repos/teranos/QNTX/actions/artifacts/42/zip",
		"GET /signed/artifact.zip",
	}, routesOf(seen))
	assert.Equal(t, "Bearer ghs_minted", (*seen)[2].Header.Get("Authorization"))
}

// An artifact is a download and not an API call: otaripy's artifact, 526,284,574
// bytes, stopped after 207,388,672 at the API's 30 seconds and was never
// installed. One that takes longer than an API call is still read whole.
func TestAnArtifactIsReadPastAnAPICallsTimeout(t *testing.T) {
	s, _ := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"},
		installedOn(time.Now().Add(time.Hour), func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("zip "))
			w.(http.Flusher).Flush()
			time.Sleep(300 * time.Millisecond)
			_, _ = w.Write([]byte("bytes"))
		}))
	s.client.Timeout = 100 * time.Millisecond

	body, err := s.Artifact(context.Background(), "teranos", "QNTX", 42)
	require.NoError(t, err)
	got, err := io.ReadAll(body)
	require.NoError(t, err)
	require.NoError(t, body.Close())
	assert.Equal(t, "zip bytes", string(got))
	assert.Equal(t, githubDownloadTimeout, s.downloads.Timeout)
}

// An artifact GitHub no longer holds is refused in GitHub's words, naming the call.
func TestAnArtifactGitHubRefusesNamesTheCall(t *testing.T) {
	s, _ := fakeGitHubAs(t, gardenApp{gardenTokens: gardenCreds, jwt: "the-apps-jwt"},
		installedOn(time.Now().Add(time.Hour), answerJSON(410, `{"message": "Artifact has expired"}`)))

	_, err := s.Artifact(context.Background(), "teranos", "QNTX", 42)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "GET /repos/teranos/QNTX/actions/artifacts/42/zip")
	assert.Contains(t, err.Error(), "410")
	assert.Contains(t, err.Error(), "Artifact has expired")
}
