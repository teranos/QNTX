package server

import (
	"context"
	"fmt"
	"time"

	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/plugin/grpc/services"
	"github.com/teranos/QNTX/pulse/async"
	"github.com/teranos/QNTX/pulse/schedule"
	errors "github.com/teranos/sacred-error"
)

// The weekly report on a Pulse schedule (ADR-042), and the one act that sends
// it: gather the week, render it, mail it to the ROOT User.

const (
	reportHandlerName = "report.weekly"
	// Omitted from am.toml, the report is weekly. 0 is never.
	reportDefaultIntervalSeconds = 7 * 24 * 60 * 60
)

// nodeMailer is what sends the node's own mail: the mail service.
type nodeMailer interface {
	SendAsNode(ctx context.Context, userID string, m services.NodeMail) (messageID, attestationID string, err error)
	SendAsNodeTo(ctx context.Context, u services.MailRecipient, m services.NodeMail) (messageID, attestationID string, err error)
	// 「[Opus 5.6] SendHanded sends the mail another node handed over.」
	SendHanded(ctx context.Context, did string, mail []byte) (messageID []byte, err error)
}

// notMailing is the node's mail while it has no mail service, and why: each
// mail asked of it is refused with that.
type notMailing struct{ why error }

func (n notMailing) SendAsNode(context.Context, string, services.NodeMail) (string, string, error) {
	return "", "", n.why
}

func (n notMailing) SendAsNodeTo(context.Context, services.MailRecipient, services.NodeMail) (string, string, error) {
	return "", "", n.why
}

func (n notMailing) SendHanded(context.Context, string, []byte) ([]byte, error) { return nil, n.why }

type reportHandler struct{ server *QNTXServer }

func (h *reportHandler) Name() string { return reportHandlerName }

func (h *reportHandler) Execute(ctx context.Context, _ *async.Job) error {
	_, err := h.server.sendReport(ctx)
	return err
}

// sendReport gathers the week ending now and mails it to the ROOT User.
func (s *QNTXServer) sendReport(ctx context.Context) (*protocol.MailReport, error) {
	root, found, err := s.authHandler.RootUser()
	if err != nil {
		return nil, errors.Wrap(err, "the report has nobody to go to")
	}
	if !found {
		return nil, errors.New("nobody has claimed this node, so there is no ROOT User to report to")
	}

	began := time.Now()
	reader, why := s.sentryReader(ctx)
	r := s.gatherReport(ctx, weekEndingBy(began), reader, why)
	gathered := time.Now()
	mail, err := renderReport(ctx, r, s.drawChart)
	drawn := time.Now()
	if err != nil {
		return nil, errors.Wrap(err, "the report could not be rendered")
	}
	// "now i dont want the node agenty to get it"
	//
	// 「[Fable 5.2] The report goes to the ROOT User and is said nowhere else.」
	messageID, attestationID, err := s.nodeMailer.SendAsNode(ctx, root.ID, mail)
	sent := &protocol.MailReport{To: root.PrimaryEmail(), MessageId: messageID, AttestationId: attestationID}
	if err != nil {
		return sent, errors.Wrapf(err, "the report to the ROOT User %s was not sent", root.ID)
	}
	s.logger.Infow("Weekly report sent", "user", root.ID, "message_id", messageID, "attestation", attestationID,
		"gathered_ms", gathered.Sub(began).Milliseconds(), "drawn_ms", drawn.Sub(gathered).Milliseconds(), "sent_ms", time.Since(drawn).Milliseconds())
	return sent, nil
}

// setupWeeklyReport reads Sentry's settings, registers the report and keeps its
// schedule: a new one runs at once, so a node that starts reporting sends its
// first report on its first tick.
func (s *QNTXServer) setupWeeklyReport(cfg *appcfg.Config) {
	s.sentryEnvironment = cfg.Sentry.Environment
	s.sentryConfig = cfg.Sentry
	if _, why := s.sentryReader(s.ctx); why != nil {
		s.logger.Infow("The weekly report leaves Sentry out until this is so", "reason", why)
	}
	if s.held == nil {
		return
	}
	s.daemon.Registry().Register(&reportHandler{server: s})

	interval := reportDefaultIntervalSeconds
	if cfg.Mail.Report.IntervalSeconds != nil {
		interval = *cfg.Mail.Report.IntervalSeconds
	}
	schedStore := s.held.ServedUniverse().Schedules()
	if interval == 0 {
		s.pauseExistingSchedule(schedStore, reportHandlerName)
		return
	}

	existing, err := schedStore.ListAllScheduledJobs()
	if err != nil {
		s.logger.Errorw("The weekly report is not scheduled: the schedules could not be listed", "error", err)
		return
	}
	for _, j := range existing {
		if j.HandlerName != reportHandlerName || j.State != schedule.StateActive {
			continue
		}
		if j.IntervalSeconds != int32(interval) {
			if err := schedStore.UpdateJobInterval(j.Id, interval); err != nil {
				s.logger.Errorw("The weekly report's interval was not changed", "job_id", j.Id, "interval_seconds", interval, "error", err)
			}
		}
		return
	}

	now := time.Now()
	job := &schedule.Job{
		MadeBy:          string(async.MadeByNoCaller),
		Id:              fmt.Sprintf("SPJ_report_%d", now.Unix()),
		HandlerName:     reportHandlerName,
		IntervalSeconds: int32(interval),
		State:           schedule.StateActive,
		// The ticker compares next_run_at as text in local time.
		NextRunAt: now.Format(time.RFC3339),
	}
	if err := schedStore.CreateJob(job); err != nil {
		s.logger.Errorw("The weekly report is not scheduled", "interval_seconds", interval, "error", err)
		return
	}
	s.logger.Infow("Scheduled the weekly report", "job_id", job.Id, "interval_seconds", interval)
}
