package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	htmltemplate "html/template"
	"io"
	"strconv"

	"github.com/teranos/QNTX/internal/sqlclose"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/server/statusline"
	errors "github.com/teranos/sacred-error"
)

// "i get to see a live simulated pic of it sent via mail"
//
// 「[Opus 5.5] The island's own workflow (ios-common island-draw) locks an iPhone Simulator with the island's」
// 「[Opus 5.5] Live Activity standing and keeps what the lock screen draws as an artifact. A push ci.watch」
// 「[Opus 5.5] waits on whose runs kept one is mailed to ROOT with that picture in it, whatever the run」
// 「[Opus 5.5] concluded: a picture of a failing island is the one most worth seeing.」

const (
	islandArtifact = "island-locked"
	islandFile     = "lock.png"
	islandImageID  = "island-locked"
	islandMailName = "ci.island"
)

// 「[Opus 5.5] mailIslands mails the lock-screen picture of every run of the push that kept one.」
func (h *ciWatchHandler) mailIslands(ctx context.Context, token, repo, branch, sha string, runs []ciRun) error {
	if h.mail == nil {
		return nil
	}
	for _, r := range runs {
		// 「[Opus 5.5] TODO(forge): Forge: the artifacts of a pipeline run.」
		url := githubAPI + "/repos/" + repo + "/actions/runs/" + strconv.FormatInt(r.ID, 10) + "/artifacts?per_page=100"
		out, err := h.get(ctx, token, url)
		if err != nil {
			return errors.Wrapf(err, "ci.watch: asking github for the artifacts of %s", r.URL)
		}
		var listed struct {
			Artifacts []ciArtifact `json:"artifacts"`
		}
		if err := json.Unmarshal(out, &listed); err != nil {
			return errors.Wrapf(err, "ci.watch: github answered for the artifacts of %s with something other than artifacts: %q", r.URL, statusline.FirstN(string(out), 200))
		}
		for _, a := range listed.Artifacts {
			if a.Name != islandArtifact {
				continue
			}
			location, err := h.locate(ctx, token, a.ArchiveURL)
			if err != nil {
				return errors.Wrapf(err, "ci.watch: where github keeps artifact %s of %s", a.Name, r.URL)
			}
			zipped, err := fetchSigned(ctx, location)
			if err != nil {
				return errors.Wrapf(err, "ci.watch: artifact %s of %s", a.Name, r.URL)
			}
			png, err := fileOf(zipped, islandFile)
			if err != nil {
				return errors.Wrapf(err, "ci.watch: artifact %s of %s", a.Name, r.URL)
			}
			if err := h.mail(ctx, islandMail(repo, branch, sha, r, png)); err != nil {
				return errors.Wrapf(err, "ci.watch: the island of %s was not mailed", r.URL)
			}
			h.logger.Infow("ci.watch mailed the island as the lock screen draws it", "run", r.URL, "repo", repo, "branch", branch)
		}
	}
	return nil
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

// 「[Opus 5.5] islandMail is the lock screen of one run, said as what it was drawn from, with the run to open.」
func islandMail(repo, branch, sha string, r ciRun, png []byte) services.NodeMail {
	short := sha
	if len(short) > 7 {
		short = short[:7]
	}
	subject := "The island at " + branch + " " + short
	said := "The lock screen of an iPhone Simulator with the island standing, as " + repo + " draws it at " + sha +
		" of " + branch + ". " + r.Name + " concluded " + r.Conclusion + "."
	text := said + "\n\n" + r.URL + "\n"
	page := `<div style="padding:0 8px">` + htmltemplate.HTMLEscapeString(said) + `</div>` +
		`<img src="cid:` + islandImageID + `" alt="the island on the lock screen" style="display:block;width:100%;max-width:402px;height:auto;margin:12px auto">` +
		`<div style="padding:12px 8px 0"><a href="` + htmltemplate.HTMLEscapeString(r.URL) + `" style="color:inherit">the run</a></div>`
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
