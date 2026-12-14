package server

import (
	"archive/zip"
	"bytes"
	"context"
	htmltemplate "html/template"
	"io"
	"strconv"
	"strings"

	"github.com/teranos/QNTX/internal/sacred"
	"github.com/teranos/QNTX/internal/sqlclose"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	errors "github.com/teranos/sacred-error"
)

// "only i get to merge any pr"
// "i get to see a live simulated pic of it sent via mail"
//
// 「[Opus 5.5] Every island PR draws the island in an iPhone Simulator in CI, from that PR's code, the lock」
// 「[Opus 5.5] screen too (ios-common island-draw), and keeps the lock screen as an artifact. GitHub tells」
// 「[Opus 5.5] this node the run finished (workflow_run); the node takes the picture and mails it to ROOT,」
// 「[Opus 5.5] whoever pushed and however the run concluded, so the island is seen before it is merged.」

const (
	// 「[Opus 5.5] islandWorkflow is the workflow that draws the island, in the repository it runs in.」
	islandWorkflow = ".github/workflows/island-draw.yml"
	islandArtifact = "island-locked"
	islandFile     = "lock.png"
	islandImageID  = "island-locked"
	islandMailName = "github.island"
	// 「[Opus 5.5] islandZipMost is the most of an island artifact read: one screenshot, zipped.」
	islandZipMost = 16 << 20
)

// 「[Opus 5.5] islandOfRun mails ROOT the lock screen of a finished run of the island's workflow, on its own: GitHub is」
// 「[Opus 5.5] answered without waiting on the mail. What it could not do is said in the node's log.」
func (s *QNTXServer) islandOfRun(run gitHubWorkflowRun) {
	if run.Action != "completed" {
		return
	}
	// 「[Opus 5.5] Every finished run GitHub tells of is said: without it, a run GitHub never told of and one」
	// 「[Opus 5.5] that is not the island's read the same, as nothing in the log.」
	s.logger.Debugw("GitHub says a workflow run finished", "repo", run.Repository.FullName, "workflow", run.WorkflowRun.Path,
		"conclusion", run.WorkflowRun.Conclusion, "run", run.WorkflowRun.HTMLURL)
	if run.WorkflowRun.Path != islandWorkflow {
		return
	}
	sacred.Go("github.island."+strconv.FormatInt(run.WorkflowRun.ID, 10), func() {
		if err := s.mailIsland(s.lifetime(), run, s.mailROOT); err != nil {
			s.logger.Errorw("The island a run drew was not mailed", "run", run.WorkflowRun.HTMLURL, "error", err)
		}
	})
}

// 「[Opus 5.5] mailIsland takes the lock screen a run kept and mails it with send.」
func (s *QNTXServer) mailIsland(ctx context.Context, run gitHubWorkflowRun, send func(context.Context, services.NodeMail) error) error {
	owner, repo, ok := strings.Cut(run.Repository.FullName, "/")
	if !ok {
		return errors.Newf("%s names no owner/repo: %q", run.WorkflowRun.HTMLURL, run.Repository.FullName)
	}
	// 「[Opus 5.5] TODO(forge): A pipeline run's artifacts are a Forge method (Reader), not GitHubService's ListWorkflowRunArtifacts.」
	listed, err := s.gitHubService().ListWorkflowRunArtifacts(services.AsInstallation(ctx), &protocol.GitHubListWorkflowRunArtifactsRequest{
		Owner: owner, Repo: repo, RunId: run.WorkflowRun.ID, PerPage: 100})
	if err != nil {
		return errors.Wrapf(err, "the artifacts of %s were not listed", run.WorkflowRun.HTMLURL)
	}
	if !listed.Success {
		return errors.Newf("the artifacts of %s were not listed: %s", run.WorkflowRun.HTMLURL, listed.Error)
	}
	for _, artifact := range listed.Artifacts {
		if artifact.Name != islandArtifact || artifact.Expired {
			continue
		}
		// 「[Opus 5.5] TODO(forge): Downloading a pipeline run's artifact is a Forge method (Reader), not GitHubService's Artifact.」
		body, err := s.gitHubService().Artifact(ctx, owner, repo, artifact.Id)
		if err != nil {
			return errors.Wrapf(err, "artifact %s of %s was not downloaded", artifact.Name, run.WorkflowRun.HTMLURL)
		}
		zipped, err := io.ReadAll(io.LimitReader(body, islandZipMost))
		if err != nil {
			err = errors.Wrapf(err, "artifact %s of %s stopped downloading after %d bytes", artifact.Name, run.WorkflowRun.HTMLURL, len(zipped))
		}
		if err := sqlclose.With(err, body.Close(), "the download of artifact "+artifact.Name); err != nil {
			return err
		}
		png, err := fileOf(zipped, islandFile)
		if err != nil {
			return errors.Wrapf(err, "artifact %s of %s", artifact.Name, run.WorkflowRun.HTMLURL)
		}
		if err := send(ctx, islandMail(run, png)); err != nil {
			return errors.Wrapf(err, "the island %s drew was not mailed", run.WorkflowRun.HTMLURL)
		}
		s.logger.Infow("Mailed ROOT the island a run drew", "run", run.WorkflowRun.HTMLURL, "branch", run.WorkflowRun.HeadBranch)
		return nil
	}
	return errors.Newf("%s kept no %s to mail", run.WorkflowRun.HTMLURL, islandArtifact)
}

// 「[Opus 5.5] fileOf is what one file in a zip holds.」
func fileOf(zipped []byte, name string) ([]byte, error) {
	read, err := zip.NewReader(bytes.NewReader(zipped), int64(len(zipped)))
	if err != nil {
		return nil, errors.Wrap(err, "the artifact is not a zip")
	}
	for _, file := range read.File {
		if file.Name != name {
			continue
		}
		opened, err := file.Open()
		if err != nil {
			return nil, errors.Wrapf(err, "failed to open %s in the artifact", name)
		}
		held, err := io.ReadAll(opened)
		if err != nil {
			err = errors.Wrapf(err, "failed to read %s out of the artifact after %d bytes", name, len(held))
		}
		if err := sqlclose.With(err, opened.Close(), name+" in the artifact"); err != nil {
			return nil, err
		}
		return held, nil
	}
	return nil, errors.Newf("the artifact holds no %s", name)
}

// 「[Opus 5.5] islandMail is the lock screen a run drew, said as what it was drawn from, with the pull request and the run.」
func islandMail(run gitHubWorkflowRun, png []byte) services.NodeMail {
	r := run.WorkflowRun
	short := r.HeadSha
	if len(short) > 7 {
		short = short[:7]
	}
	subject := "The island at " + r.HeadBranch + " " + short
	said := "The lock screen of an iPhone Simulator with the island standing, as " + run.Repository.FullName +
		" draws it at " + r.HeadSha + " of " + r.HeadBranch + ". The run concluded " + r.Conclusion + "."
	links := []services.MailLink{}
	for _, pr := range r.PullRequests {
		links = append(links, services.MailLink{Label: "pull request " + strconv.Itoa(pr.Number),
			URL: "https://github.com/" + run.Repository.FullName + "/pull/" + strconv.Itoa(pr.Number)})
	}
	links = append(links, services.MailLink{Label: "the run", URL: r.HTMLURL})

	text := said + "\n"
	page := `<div style="padding:0 8px">` + htmltemplate.HTMLEscapeString(said) + `</div>` +
		`<img src="cid:` + islandImageID + `" alt="the island on the lock screen" style="display:block;width:100%;max-width:402px;height:auto;margin:12px auto">`
	for _, link := range links {
		text += "\n" + link.Label + ":\n" + link.URL + "\n"
		page += `<div style="padding:12px 8px 0"><a href="` + htmltemplate.HTMLEscapeString(link.URL) + `" style="color:inherit">` + htmltemplate.HTMLEscapeString(link.Label) + `</a></div>`
	}
	drawn, err := services.DrawMail(services.MailWindow{Title: subject, TitleAlone: true, Sections: []services.MailSection{{HTML: page, Headless: true}}})
	if err != nil {
		text += "\nThis mail is plain: " + errors.Wrap(err, "the QNTX window did not draw").Error() + "\n"
		drawn = "<pre>" + htmltemplate.HTMLEscapeString(text) + `</pre><img src="cid:` + islandImageID + `" alt="the island on the lock screen">`
	}
	return services.NodeMail{
		Name:    islandMailName,
		Subject: subject,
		Bodies:  []services.MailBody{services.TextBody(text), services.HTMLBody(drawn)},
		Inline:  []services.InlineImage{{ContentID: islandImageID, ContentType: "image/png", FileName: "island-" + short + ".png", Data: png}},
	}
}

// 「[Opus 5.5] mailROOT is the node's own mail to the ROOT User, for what it sends without being asked.」
func (s *QNTXServer) mailROOT(ctx context.Context, m services.NodeMail) error {
	root, found, err := s.authHandler.RootUser()
	if err != nil {
		return errors.Wrap(err, "there is no ROOT User to mail")
	}
	if !found {
		return errors.New("nobody has claimed this node, so there is no ROOT User to mail")
	}
	_, _, err = s.nodeMailer.SendAsNode(ctx, root.ID, m)
	return err
}
