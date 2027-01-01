package auth

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/teranos/QNTX/internal/measure"
	"github.com/teranos/QNTX/internal/named"
	"github.com/teranos/QNTX/internal/overnats"
	errors "github.com/teranos/sacred-error"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// "the statusline of the primary, it needs to be a combination of all the
// peer's statuslines combined"
// The laptop polls one node. What a peer's built-ins left for the person is
// read through the primary, which asks the peer as that person.

// 「[Opus 5.6] AsksOverNATS asks the node of did one GET of path under authorization (internal/overnats).」
type AsksOverNATS interface {
	Ask(ctx context.Context, did, path, authorization string, most int64) (overnats.Answer, error)
}

// 「[Opus 5.6] SetOverNATS has peers asked over NATS from here on.」
func (h *Handler) SetOverNATS(link AsksOverNATS) { h.overNATS = link }

// peerAskTimeout bounds one ask of a peer: the row is polled every second,
// and a peer that is slow must not hold the primary's row past that.
const peerAskTimeout = time.Second

// PeerAnswer is what one peer said to an ask made as the caller.
type PeerAnswer struct {
	Name   string
	Status int
	Body   []byte
	Err    error
}

// Peers is every node nodes.peers declares, by name.
func (h *Handler) Peers() []Client {
	peers := make([]Client, 0, len(h.nodes))
	for _, node := range h.nodes {
		if node.Node {
			peers = append(peers, node)
		}
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].Label < peers[j].Label })
	return peers
}

// AskPeers asks every peer one GET of path as the person admitted here, and
// answers what each said. The person goes as handlePeer carries them: this
// node's signature, for that peer and one request.
func (h *Handler) AskPeers(ctx context.Context, admitted Admission, path string) []PeerAnswer {
	peers := h.Peers()
	answers := make([]PeerAnswer, 0, len(peers))
	for _, peer := range peers {
		// "lease based node presence ?"
		// 「[Opus 5.5] A peer known to hold no presence is away, and is not asked.」
		if h.Present != nil {
			if present, known := h.Present(peer.DID); known && !present {
				continue
			}
		}
		answers = append(answers, h.askPeer(ctx, admitted, h.levelOf(admitted.Identity), peer, peer.Namespaces, peerAsk{path: path}, peerAskTimeout, issuerAnswerBytes))
	}
	return answers
}

// 「[Opus 5.5] AskPeerIn asks one peer one GET of path as the person admitted here, acting」
// 「[Opus 5.5] in namespace there: the signature names that one, so the peer reads where it」
// 「[Opus 5.5] is asked to. It waits as long as within and reads at most most bytes of the」
// 「[Opus 5.5] answer; an answer past that is an error, not an answer cut short.」
//
// 「[Opus 5.6] The level signed is the one admitted here, as carriedFor signs it: a SUPER key」
// 「[Opus 5.6] ROOT minted is SUPER at the peer too.」
func (h *Handler) AskPeerIn(ctx context.Context, admitted Admission, peer Client, namespace, path string, within time.Duration, most int64) PeerAnswer {
	if !peer.Serves(namespace) {
		return PeerAnswer{Name: peer.Label, Err: errors.Newf("%s serves %v, and %s is not one of them", peer.Label, peer.Namespaces, namespace)}
	}
	return h.askPeer(ctx, admitted, Level(admitted.LevelName()), peer, []string{namespace}, peerAsk{path: path}, within, most)
}

// 「[Opus 5.6] AskPeerFor asks one peer for path as the person admitted here, in every」
// 「[Opus 5.6] namespace it serves that they may act in, as carriedFor carries them. A body」
// 「[Opus 5.6] is posted; without one it is a GET.」
func (h *Handler) AskPeerFor(ctx context.Context, admitted Admission, peer Client, path string, body []byte, within time.Duration, most int64) PeerAnswer {
	var namespaces []string
	for _, namespace := range peer.Namespaces {
		if admitted.MayActIn(namespace) {
			namespaces = append(namespaces, namespace)
		}
	}
	return h.askPeer(ctx, admitted, Level(admitted.LevelName()), peer, namespaces, peerAsk{path: path, body: body}, within, most)
}

// 「[Opus 5.6] peerAsk is what a peer is asked: a GET of path, or a POST of body to it.」
type peerAsk struct {
	path string
	body []byte
}

// "what kind of observability do we have over NATS ?"
//
// "like spans or measures or anything"
//
// 「[Opus 5.6] askPeer is one ask as one span, which goes on at the peer, and one measure: how long it」
// 「[Opus 5.6] took, of whom, over NATS or HTTP, and how it ended. The span says the path and never the」
// 「[Opus 5.6] question after it, which is the person's.」
func (h *Handler) askPeer(ctx context.Context, admitted Admission, level Level, peer Client, namespaces []string, what peerAsk, within time.Duration, most int64) PeerAnswer {
	route, question, _ := strings.Cut(what.path, "?")
	ctx, span := otel.Tracer("github.com/teranos/QNTX/server/auth").Start(ctx, "ask "+peer.Label+" "+route,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("url.path", route), attribute.String("server.address", peer.Label)))
	defer span.End()
	began := time.Now()
	answer, way := h.askedPeer(ctx, admitted, level, peer, namespaces, what, within, most)
	outcome := "answered"
	switch {
	case answer.Err != nil:
		outcome = "failed"
		span.SetStatus(codes.Error, strings.ReplaceAll(answer.Err.Error(), "?"+question, ""))
	case answer.Status >= http.StatusBadRequest:
		outcome = "refused"
	}
	span.SetAttributes(attribute.String("network.protocol.name", way),
		attribute.Int("http.response.status_code", answer.Status), attribute.Int("http.response.body.size", len(answer.Body)))
	measure.Took(measure.PeerAskedTook, time.Since(began),
		measure.String(measure.AttrPeer, peer.Label), measure.String(measure.AttrWay, way), measure.String(measure.AttrOutcome, outcome))
	return answer
}

// 「[Opus 5.6] The ways a peer is asked. Unasked is one that was signed for nobody.」
const (
	overNATS = "nats"
	overHTTP = "http"
	unasked  = "none"
)

// 「[Opus 5.6] askedPeer is what the peer answered, and the way it was asked.」
func (h *Handler) askedPeer(ctx context.Context, admitted Admission, level Level, peer Client, namespaces []string, what peerAsk, within time.Duration, most int64) (PeerAnswer, string) {
	answer := PeerAnswer{Name: peer.Label}
	person, err := named.TextOf("the person asking", admitted.Identity)
	if err != nil {
		answer.Err = errors.Wrapf(err, "nobody to carry to %s", peer.Label)
		return answer, unasked
	}
	carriedAs, err := h.carriedSignature(person.String(), admitted.DisplayName, level, peer, namespaces, time.Now())
	if err != nil {
		answer.Err = errors.Wrapf(err, "this node did not sign to carry you to %s", peer.Label)
		return answer, unasked
	}
	return h.askedAs(ctx, carriedAs, peer, what, within, most)
}

// "The primary carries a request for a peer to it: the peer decides who is in."
//
// 「[Opus 5.5] AskPeerAsNode asks one peer one GET of path as this node itself, signed by its own」
// 「[Opus 5.5] key for the peer's origin: nobody is carried, and the peer's gate decides whether」
// 「[Opus 5.5] this node reaches it. A refusal is answered as the peer made it.」
func (h *Handler) AskPeerAsNode(ctx context.Context, peer Client, path string, within time.Duration, most int64) PeerAnswer {
	signed, err := h.SignedAsNode(peer.Origin.String())
	if err != nil {
		return PeerAnswer{Name: peer.Label, Err: errors.Wrapf(err, "this node did not sign to ask %s", peer.Label)}
	}
	answer, _ := h.askedAs(ctx, signed, peer, peerAsk{path: path}, within, most)
	return answer
}

// 「[Opus 5.5] askedAs is what the peer answered to what, asked under carriedAs, and the way it」
// 「[Opus 5.5] was asked.」
func (h *Handler) askedAs(ctx context.Context, carriedAs string, peer Client, what peerAsk, within time.Duration, most int64) (PeerAnswer, string) {
	answer, path := PeerAnswer{Name: peer.Label}, what.path
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	// 「[Opus 5.6] NATS carries a GET and no body: a POST sent over it would be answered as」
	// 「[Opus 5.6] the GET of its path, and nothing would be written.」
	if h.overNATS != nil && what.body == nil {
		over, err := h.overNATS.Ask(ctx, peer.DID, path, carriedAs, most)
		switch {
		// 「[Opus 5.6] It was handed to nobody, so the signature is unspent and goes over HTTP.」
		case errors.Is(err, overnats.ErrNowhere):
		case err != nil:
			answer.Err = errors.Wrapf(err, "%s did not answer", peer.Label)
			return answer, overNATS
		case int64(len(over.Body)) > most:
			answer.Err = errors.Newf("%s answered %s with more than %d bytes", peer.Label, path, most)
			return answer, overNATS
		default:
			answer.Status, answer.Body = over.Status, over.Body
			return answer, overNATS
		}
	}
	method, sent := http.MethodGet, io.Reader(nil)
	if what.body != nil {
		method, sent = http.MethodPost, bytes.NewReader(what.body)
	}
	req, err := http.NewRequestWithContext(ctx, method, peer.Origin.String()+path, sent)
	if err != nil {
		answer.Err = errors.Wrapf(err, "%s is not a path %s answers", path, peer.Label)
		return answer, overHTTP
	}
	req.Header.Set("Authorization", carriedAs)
	if what.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		answer.Err = errors.Wrapf(err, "%s did not answer", peer.Label)
		return answer, overHTTP
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, most+1))
	if closeErr := resp.Body.Close(); closeErr != nil {
		answer.Err = errors.Wrapf(closeErr, "the answer of %s did not close", peer.Label)
		return answer, overHTTP
	}
	if readErr != nil {
		answer.Err = errors.Wrapf(readErr, "the answer of %s did not read", peer.Label)
		return answer, overHTTP
	}
	if int64(len(body)) > most {
		answer.Err = errors.Newf("%s answered %s with more than %d bytes", peer.Label, path, most)
		return answer, overHTTP
	}
	answer.Status, answer.Body = resp.StatusCode, body
	return answer, overHTTP
}

// CarriedAs is the Authorization one request carrying the person admitted
// here to peer goes with, for a client that speaks to the peer itself: a
// fresh signature each time it is asked, since the peer spends each once.
func (h *Handler) CarriedAs(admitted Admission, peer Client) (string, error) {
	person, err := named.TextOf("the person asking", admitted.Identity)
	if err != nil {
		return "", errors.Wrapf(err, "nobody to carry to %s", peer.Label)
	}
	carriedAs, err := h.carriedSignature(person.String(), admitted.DisplayName, h.levelOf(person.String()), peer, peer.Namespaces, time.Now())
	return carriedAs, errors.Wrapf(err, "this node did not sign to carry you to %s", peer.Label)
}
