package services

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

// "because Q should be the one owning this?"
//
// 「[Opus 5.6] A mail of a node that has no way to mail goes out through one that has, as it was」
// 「[Opus 5.6] written, and both keep a record of it. What that one was refused, the first is told.」
func TestAMailIsHandedToANodeThatMails(t *testing.T) {
	const did = "did:key:z6Mkthenodethathandsit"
	out := &sentBox{}
	mails, kept := wiredMail(t, out)
	hands, own := wiredMail(t, HandedTransport(func(ctx context.Context, mail []byte) ([]byte, error) {
		return mails.SendHanded(ctx, did, mail)
	}), tim)

	m := DrawnNodeMail("build.failed", "raven did not build", "nobody set GitHub up")
	m.Inline = []InlineImage{{ContentID: "g", ContentType: "image/png", FileName: "g.png", Data: pngSignature}}
	id, _, err := hands.SendAsNode(context.Background(), tim.ID, m)
	require.NoError(t, err)
	assert.Equal(t, "ses-0001", id)
	require.Len(t, out.sent, 1)
	assert.Equal(t, mailFrom, out.sent[0].From)
	to, err := tim.Address()
	require.NoError(t, err)
	assert.Equal(t, to.String(), out.sent[0].To)
	assert.Equal(t, "raven did not build", out.sent[0].Subject)
	assert.Equal(t, m.Bodies, out.sent[0].Bodies.All())
	assert.Equal(t, m.Inline, out.sent[0].Inline)
	require.Len(t, attested(t, own, PredicateMailSent), 1)
	record := attested(t, kept, PredicateMailSent)
	require.Len(t, record, 1)
	assert.Equal(t, []string{did}, record[0].Subjects)

	out.refuses = errors.New("the account is in the sandbox")
	_, _, err = hands.SendAsNode(context.Background(), tim.ID, m)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the account is in the sandbox")
	require.Len(t, attested(t, own, PredicateMailFailed), 1)
}
