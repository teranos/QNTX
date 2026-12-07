package server

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/statusline"
)

// "i get to see a live simulated pic of it sent via mail"

const islandRun = "https://github.com/teranos/ios-common/actions/runs/52"

const islandArchive = "https://api.github.com/repos/teranos/ios-common/actions/artifacts/78/zip"

// 「[Opus 5.5] A GitHub whose push ran island-draw, concluding as said, with its artifact named artifact.」
func islandGitHub(t *testing.T, artifact, conclusion string, png string) *scriptedGitHub {
	gh := &scriptedGitHub{
		history:   noHistory(),
		artifacts: map[string]string{"52": artifactsJSON(artifact, islandArchive)},
		zips:      map[string][]byte{islandArchive: zipOf(t, "lock.png", png)},
		commits:   []string{runsJSON(aRunWithID("52", "Island drawn", conclusion, islandRun, benchConcluded))},
	}
	servingZips(t, gh)
	return gh
}

// 「[Opus 5.5] The lock screen a run kept is mailed whole, inline, with the run to open, and a failed run's above all.」
func TestCIWatchMailsTheIslandAsTheLockScreenDrawsIt(t *testing.T) {
	png := "\x89PNG the lock screen"
	gh := islandGitHub(t, "island-locked", "failure", png)
	h := handlerOver(gh, statusline.NewNewsLog())
	var mailed []services.NodeMail
	h.mail = func(_ context.Context, m services.NodeMail) error { mailed = append(mailed, m); return nil }

	if err := h.Execute(context.Background(), jobFor(t, ciStatusAs("did:key:alice"))); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(mailed) != 1 {
		t.Fatalf("%d mails, want 1", len(mailed))
	}
	m := mailed[0]
	if m.Subject != "The island at sky-whisper "+wholeSha[:7] {
		t.Errorf("subject %q", m.Subject)
	}
	if len(m.Inline) != 1 || !bytes.Equal(m.Inline[0].Data, []byte(png)) || m.Inline[0].ContentType != "image/png" {
		t.Fatalf("the picture inline is %+v; wanted the artifact's lock.png", m.Inline)
	}
	html, err := services.BodyOf(m.Bodies, services.MailHTML)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, "cid:"+m.Inline[0].ContentID) || !strings.Contains(html, islandRun) {
		t.Errorf("the html shows no picture or no run")
	}
	text, err := services.BodyOf(m.Bodies, services.MailText)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "concluded failure") || !strings.Contains(text, wholeSha) {
		t.Errorf("text %q says neither how the run concluded nor the commit", text)
	}
}

// 「[Opus 5.5] A run that kept no lock screen mails nothing and downloads nothing.」
func TestCIWatchARunWithoutTheIslandMailsNothing(t *testing.T) {
	gh := islandGitHub(t, "island-drawn", "success", "\x89PNG")
	h := handlerOver(gh, statusline.NewNewsLog())
	mailed := 0
	h.mail = func(context.Context, services.NodeMail) error { mailed++; return nil }

	if err := h.Execute(context.Background(), jobFor(t, ciStatusAs("did:key:alice"))); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if mailed != 0 || len(gh.located) != 0 {
		t.Fatalf("mailed %d, downloaded %v", mailed, gh.located)
	}
}
