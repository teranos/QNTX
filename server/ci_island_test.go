package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/teranos/QNTX/plugin/grpc/services"
)

// "i get to see a live simulated pic of it sent via mail"

// 「[Opus 5.5] islandRun is a workflow_run delivery of the island's workflow, finished, on a pull request.」
func islandRun(t *testing.T, path, action string) gitHubWorkflowRun {
	t.Helper()
	var run gitHubWorkflowRun
	require.NoError(t, json.Unmarshal([]byte(`{"action":"`+action+`","workflow_run":{"id":9,"head_sha":"c0ffeec0ffee",`+
		`"head_branch":"the-island","conclusion":"failure","path":"`+path+`","pull_requests":[{"number":22}],`+
		`"html_url":"https://github.com/teranos/pyre/actions/runs/9"},"repository":{"full_name":"teranos/pyre"}}`), &run))
	return run
}

func lockScreenZip(t *testing.T, png []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("lock.png")
	require.NoError(t, err)
	_, err = w.Write(png)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

// 「[Opus 5.5] The lock screen a run of the island's workflow kept is mailed whole, inline, with the pull request and the」
// 「[Opus 5.5] run to open, a failed run's as well.」
func TestTheIslandARunDrewIsMailed(t *testing.T) {
	png := []byte("\x89PNG the lock screen")
	s, _ := artifactServingServer(t, map[int64][]map[string]any{9: {
		{"id": 41, "name": "island-drawn"},
		{"id": 42, "name": "island-locked"},
	}}, map[int64][]byte{42: lockScreenZip(t, png)})

	var mailed []services.NodeMail
	err := s.mailIsland(context.Background(), islandRun(t, islandWorkflow, "completed"),
		func(_ context.Context, m services.NodeMail) error { mailed = append(mailed, m); return nil })
	require.NoError(t, err)
	require.Len(t, mailed, 1)
	m := mailed[0]
	assert.Equal(t, "The island at the-island c0ffeec", m.Subject)
	require.Len(t, m.Inline, 1)
	assert.Equal(t, png, m.Inline[0].Data)
	assert.Equal(t, "image/png", m.Inline[0].ContentType)
	html := nodeBody(t, m, services.MailHTML)
	assert.Contains(t, html, "cid:"+m.Inline[0].ContentID)
	assert.Contains(t, html, "https://github.com/teranos/pyre/pull/22")
	text := nodeBody(t, m, services.MailText)
	assert.Contains(t, text, "concluded failure")
	assert.Contains(t, text, "https://github.com/teranos/pyre/actions/runs/9")
}

// 「[Opus 5.5] A run that kept no lock screen is said, and nothing is mailed.」
func TestARunThatKeptNoIslandIsSaid(t *testing.T) {
	s, _ := artifactServingServer(t, map[int64][]map[string]any{9: {{"id": 41, "name": "island-drawn"}}}, nil)
	mailed := 0
	err := s.mailIsland(context.Background(), islandRun(t, islandWorkflow, "completed"),
		func(context.Context, services.NodeMail) error { mailed++; return nil })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "kept no island-locked")
	assert.Zero(t, mailed)
}

// 「[Opus 5.5] Only a finished run of the island's own workflow is looked at: every other run asks GitHub nothing.」
func TestOnlyAFinishedRunOfTheIslandsWorkflowIsLookedAt(t *testing.T) {
	s, asked := artifactServingServer(t, nil, nil)
	s.islandOfRun(islandRun(t, ".github/workflows/ci.yml", "completed"))
	s.islandOfRun(islandRun(t, islandWorkflow, "in_progress"))
	assert.Empty(t, asked())
}
