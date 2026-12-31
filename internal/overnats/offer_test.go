package overnats

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	errors "github.com/teranos/sacred-error"
)

// "but i dont want nodes to matter"
//
// 「[Opus 5.6] Work is done once, by one of the nodes that offer it, and what became of it is told.」
func TestWorkIsDoneByOneOfTheNodesThatOfferIt(t *testing.T) {
	askerDID, askerKey := aKey(1)
	oneDID, oneKey := aKey(2)
	otherDID, otherKey := aKey(3)
	url := onNATS(t, askerKey, oneKey, otherKey)
	asker := linked(t, url, askerDID, askerKey)

	_, err := asker.HandOver(context.Background(), "mail", "signed", []byte("a mail"))
	require.ErrorIs(t, err, ErrNobody, "nobody offers it, and that is said at once")

	var done atomic.Int64
	for _, link := range []*Link{linked(t, url, oneDID, oneKey), linked(t, url, otherDID, otherKey)} {
		require.Error(t, link.Offer("mail", nil), "a node is a service first")
		require.NoError(t, link.Serve("v1.2.3", nil))
		require.NoError(t, link.Offer("mail", func(_ context.Context, authorization string, handed []byte) ([]byte, error) {
			done.Add(1)
			if authorization != "signed" {
				return nil, errors.New("nobody signed\nfor this")
			}
			return append([]byte("sent: "), handed...), nil
		}))
		require.NoError(t, link.conn.Flush())
	}
	answered, err := asker.HandOver(context.Background(), "mail", "signed", []byte("a mail"))
	require.NoError(t, err)
	assert.Equal(t, "sent: a mail", string(answered))
	assert.EqualValues(t, 1, done.Load(), "one node did it")

	_, err = asker.HandOver(context.Background(), "mail", "", []byte("a mail"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nobody signed\nfor this", "the error is that node's own, whole")
}

// 「[Opus 5.6] What no message of NATS holds is refused by the node that has it, not lost on the way.」
func TestWorkLargerThanNATSTakesIsRefused(t *testing.T) {
	did, key := aKey(1)
	link := linked(t, onNATS(t, key), did, key)
	require.NoError(t, link.Serve("v1.2.3", nil))
	require.NoError(t, link.Offer("mail", func(context.Context, string, []byte) ([]byte, error) { return nil, nil }))
	_, err := link.HandOver(context.Background(), "mail", "signed", make([]byte, link.conn.MaxPayload()+1))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "maximum payload exceeded")
}
