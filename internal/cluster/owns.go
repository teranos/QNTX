package cluster

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"strings"

	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] ownsStand has this node hold every key of what the cluster owns, used here or not,」
// 「[Fable 5.2] so it can be next for any of it with no other node there. What the store lost it is」
// 「[Fable 5.2] given back. One key that is wrong keeps none of the others from being held.」
func (c *Cluster) ownsStand() error {
	there, err := c.Store.Held()
	if err != nil {
		return errors.Wrap(err, "what the cluster owns was not read")
	}
	files, err := os.ReadDir(c.Dir)
	if err != nil {
		return errors.Wrapf(err, "what this node keeps of the cluster in %s was not listed", c.Dir)
	}
	var wrong error
	for _, file := range files {
		name, is := strings.CutPrefix(file.Name(), "of-")
		if !is || strings.HasSuffix(name, ".new") {
			continue
		}
		here, _, err := c.kept(file.Name())
		if err != nil {
			return err
		}
		at := ownsAt + name
		value, is := there[at]
		delete(there, at)
		switch {
		case !is:
			if _, err := c.Store.Swap(map[string]int64{at: 0}, map[string][]byte{at: here}); err != nil {
				return errors.Wrapf(err, "the store lost %s and was not given it back", at)
			}
		case !bytes.Equal(value, here):
			wrong = errors.Newf("%s is not what this node keeps of it, and this node keeps its own", at)
		}
	}
	for at, value := range there {
		name, is := strings.CutPrefix(at, ownsAt)
		if !is {
			continue
		}
		if err := c.takeOwned(name, value); err != nil {
			wrong = err
		}
	}
	return wrong
}

// 「[Fable 5.2] takeOwned keeps the key another node put in the store, once it opens here.」
func (c *Cluster) takeOwned(name string, value []byte) error {
	purpose, err := url.PathUnescape(name)
	if err != nil || url.PathEscape(purpose) != name {
		return errors.Newf("%s%s names nothing the cluster owns", ownsAt, name)
	}
	aead, err := aeadOf(c.key)
	if err != nil {
		return err
	}
	if _, err := openOwn(aead, purpose, value); err != nil {
		return err
	}
	if err := c.keep("of-"+name, value); err != nil {
		return err
	}
	var said ownKept
	if err := json.Unmarshal(value, &said); err != nil {
		return errors.Wrapf(err, "the key of %s did not read", purpose)
	}
	if c.Took != nil {
		c.Took(purpose, said.DID)
	}
	return nil
}
