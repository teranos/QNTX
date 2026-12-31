package services

import (
	"context"
	"encoding/json"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] A node that has no way to mail hands its mail to one that has: that one says who it is」
// 「[Opus 5.6] from, sends it, and keeps a record of it as of its own.」

// 「[Opus 5.6] handedMail is a mail between two nodes.」
type handedMail struct {
	To      string        `json:"to"`
	Subject string        `json:"subject"`
	Bodies  []MailBody    `json:"bodies"`
	Inline  []InlineImage `json:"inline,omitempty"`
}

// 「[Opus 5.6] HandedTransport is mail handed over whole; what comes back is the id it was sent under.」
type HandedTransport func(ctx context.Context, mail []byte) (messageID []byte, err error)

// 「[Opus 5.6] Send hands m over.」
func (hand HandedTransport) Send(ctx context.Context, m OutgoingMail) (string, error) {
	mail, err := json.Marshal(handedMail{To: m.To, Subject: m.Subject, Bodies: m.Bodies.All(), Inline: m.Inline})
	if err != nil {
		return "", errors.Wrapf(err, "the mail to %s did not encode", m.To)
	}
	id, err := hand(ctx, mail)
	return string(id), err
}

// 「[Opus 5.6] SendHanded sends what the node called by its did handed over, and attests it under that did.」
func (s *MailServer) SendHanded(ctx context.Context, did string, mail []byte) ([]byte, error) {
	var handed handedMail
	if err := json.Unmarshal(mail, &handed); err != nil {
		return nil, errors.Wrapf(err, "the mail %s handed over did not read", did)
	}
	bodies, err := mailBodies("the mail "+did+" handed over", handed.Bodies)
	if err != nil {
		return nil, err
	}
	to, err := AddressRecipient(did, handed.To).Address()
	if err != nil {
		return nil, err
	}
	w, err := s.wiring()
	if err != nil {
		return nil, err
	}
	id, _, err := s.deliver(ctx, w, did, NodeSource, "handed", OutgoingMail{From: w.from.String(), To: to.String(),
		Subject: handed.Subject, Bodies: bodies, Inline: handed.Inline})
	return []byte(id), err
}
