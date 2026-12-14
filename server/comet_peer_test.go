package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/internal/forge"
	"github.com/teranos/QNTX/server/comet"
)

// "cant k use piggyback on what q offers"
//
// A comet on a peer asks GitHub through the primary: where the branch is, and
// where its archive is kept, which the peer fetches.
func TestAPeersCometAsksGitHubThroughItsPrimary(t *testing.T) {
	archive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("the archive"))
	}))
	t.Cleanup(archive.Close)
	var asked []string
	s := &QNTXServer{primaryGitHub: primaryGitHub{
		get: func(_ context.Context, url string) ([]byte, error) {
			asked = append(asked, url)
			return []byte(`[{"sha":"3a65c998"}]`), nil
		},
		locate: func(_ context.Context, url string) (string, error) {
			asked = append(asked, url)
			return archive.URL + "/legacy.tar.gz/3a65c998?token=signed", nil
		},
		held: true,
	}}
	ground := comet.Source{Owner: "Ground-Institute", Repo: "Ground-Code", Branch: "main"}

	rev, err := cometNode{s}.Latest(context.Background(), ground)
	require.NoError(t, err)
	assert.Equal(t, "3a65c998", rev)

	tarball := filepath.Join(t.TempDir(), "ground.tar.gz")
	require.NoError(t, cometNode{s}.Fetch(context.Background(), ground, rev, tarball))
	fetched, err := os.ReadFile(tarball)
	require.NoError(t, err)
	assert.Equal(t, "the archive", string(fetched))
	assert.Equal(t, []string{
		"https://api.github.com/repos/Ground-Institute/Ground-Code/commits?per_page=1&sha=main",
		"https://api.github.com/repos/Ground-Institute/Ground-Code/tarball/3a65c998",
	}, asked)
}

// "why cant it piggyback on Q like K does?"
//
// 「[Opus 5.5] A plugin build on a peer asks GitHub through the primary as a comet does:」
// 「[Opus 5.5] where its source is, a file it takes as an input, and the archive it builds.」
func TestAPeersPluginBuildAsksGitHubThroughItsPrimary(t *testing.T) {
	archive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("the archive"))
	}))
	t.Cleanup(archive.Close)
	var asked []string
	s := &QNTXServer{primaryGitHub: primaryGitHub{
		get: func(_ context.Context, url string) ([]byte, error) {
			asked = append(asked, url)
			if strings.Contains(url, "/contents/") {
				return []byte(`{"encoding":"base64","content":"aW5wdXQ=\n"}`), nil
			}
			return []byte(`[{"sha":"5ca3dc9c"}]`), nil
		},
		locate: func(_ context.Context, url string) (string, error) {
			asked = append(asked, url)
			return archive.URL + "/legacy.tar.gz/5ca3dc9c?token=signed", nil
		},
		held: true,
	}}
	raven := buildSource{Repo: forge.Repo{Host: forge.GitHub, Path: "sbvh-nl/raven"}, Branch: "raven-holds-telegram-groups-as-rooms"}
	flake := buildSource{Repo: forge.Repo{Host: forge.GitHub, Path: "sbvh-nl/raven"}, Branch: "main", Path: "flake.lock", PathNamed: true}

	rev, err := s.buildRev(context.Background(), raven)
	require.NoError(t, err)
	assert.Equal(t, "5ca3dc9c", rev)

	_, err = s.buildRev(context.Background(), flake)
	require.NoError(t, err)

	work := t.TempDir()
	file, err := s.fetchInput(context.Background(), flake, "5ca3dc9c", work)
	require.NoError(t, err)
	read, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "input", string(read))

	tarball := filepath.Join(work, "raven.tar.gz")
	require.NoError(t, s.fetchCore(context.Background(), raven, "5ca3dc9c", tarball))
	fetched, err := os.ReadFile(tarball)
	require.NoError(t, err)
	assert.Equal(t, "the archive", string(fetched))

	assert.Equal(t, []string{
		"https://api.github.com/repos/sbvh-nl/raven/commits?per_page=1&sha=raven-holds-telegram-groups-as-rooms",
		"https://api.github.com/repos/sbvh-nl/raven/commits?per_page=1&sha=main&path=flake.lock",
		"https://api.github.com/repos/sbvh-nl/raven/contents/flake.lock?ref=5ca3dc9c",
		"https://api.github.com/repos/sbvh-nl/raven/tarball/5ca3dc9c",
	}, asked)
}
