package auth

import (
	"net/url"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] Work one node hands to whichever offers it is made out to the work: who will do it is」
// 「[Opus 5.6] not known when it is signed.」
func workAudience(name string) string { return "qntx:offered:" + name }

// 「[Opus 5.6] SignWork is this node signing for itself, for one piece of the work called name.」
func (h *Handler) SignWork(name string) (string, error) {
	did, signed, err := h.asserted(workAudience(name), time.Now())
	if err != nil {
		return "", errors.Wrapf(err, "this node did not sign for the %s it hands over", name)
	}
	return url.Values{"client_id": {did}, "client_assertion": {signed}}.Encode(), nil
}

// 「[Opus 5.6] WorkFrom is the did of the node that signed for a piece of the work called name: one」
// 「[Opus 5.6] this node knows, and each signature once.」
func (h *Handler) WorkFrom(name, authorization string) (string, error) {
	form, err := url.ParseQuery(authorization)
	if err != nil {
		return "", errors.Wrapf(err, "who hands %s over did not sign as a node does", name)
	}
	asked, err := h.assertedTo(workAudience(name), form, time.Now())
	if err != nil {
		return "", errors.Wrapf(err, "who hands %s over is no node this one knows", name)
	}
	return asked.GetID(), nil
}
