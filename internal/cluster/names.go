package cluster

import (
	"encoding/json"
	"slices"
	"strconv"

	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] names is who is in the cluster, signed by the node that names them. N goes up with」
// 「[Fable 5.2] each change, so an older one put back is not taken for the newest.」
type names struct {
	N     int64    `json:"n"`
	Nodes []string `json:"nodes"`
	By    string   `json:"by"`
	Sig   string   `json:"sig"`
}

func (n names) says() []string {
	return append([]string{"cluster-names", strconv.FormatInt(n.N, 10)}, n.Nodes...)
}

func (n names) has(did string) bool { return slices.Contains(n.Nodes, did) }

func readNames(value []byte) (names, error) {
	var said names
	if err := json.Unmarshal(value, &said); err != nil {
		return names{}, errors.Wrap(err, "who is in the cluster did not read")
	}
	if err := signedBy(said.By, said.Sig, said.says()...); err != nil {
		return names{}, errors.Wrapf(err, "who is in the cluster is not the word of %s", said.By)
	}
	return said, nil
}

// 「[Fable 5.2] whoIsIn is who is in the cluster: as this node names it, or as the node whose word」
// 「[Fable 5.2] it takes said last. Each node keeps its own copy, and gives it back to a store that」
// 「[Fable 5.2] lost it.」
func (c *Cluster) whoIsIn(there Kept) (names, error) {
	var own, said names
	copied, is, err := c.kept("names")
	if err != nil {
		return names{}, err
	}
	if is {
		if own, err = readNames(copied); err != nil {
			return names{}, errors.Wrapf(err, "this node's own copy, in %s", c.Dir)
		}
	}
	if there.Revision != 0 {
		if said, err = readNames(there.Value); err != nil {
			return names{}, err
		}
	}
	if len(c.Names) > 0 {
		return c.namesThem(own, said, there)
	}
	if said.N <= own.N {
		if there.Revision == 0 && is {
			if _, err := c.Store.Swap(map[string]int64{namesAt: 0}, map[string][]byte{namesAt: copied}); err != nil {
				return names{}, errors.Wrap(err, "the store lost who is in the cluster and was not given it back")
			}
		}
		return own, nil
	}
	if said.By != own.By && (c.From == nil || !c.From(said.By)) {
		return names{}, errors.Newf("%s says who is in the cluster, and this node does not take that from it", said.By)
	}
	return said, c.keep("names", there.Value)
}

// 「[Fable 5.2] namesThem says who is in the cluster as this node names it, itself among them.」
func (c *Cluster) namesThem(own, said names, there Kept) (names, error) {
	if said.By != "" && said.By != c.DID {
		return names{}, errors.Newf("%s says who is in the cluster, and so does this node: one of them may", said.By)
	}
	nodes := append([]string{c.DID}, c.Names...)
	slices.Sort(nodes)
	nodes = slices.Compact(nodes)
	if said.N >= own.N && slices.Equal(said.Nodes, nodes) {
		return said, c.keep("names", there.Value)
	}
	now := names{N: max(own.N, said.N) + 1, Nodes: nodes, By: c.DID}
	now.Sig = sign(c.Node, now.says()...)
	value, err := json.Marshal(now)
	if err != nil {
		return names{}, errors.Wrap(err, "who is in the cluster did not marshal")
	}
	swapped, err := c.Store.Swap(map[string]int64{namesAt: there.Revision}, map[string][]byte{namesAt: value})
	if err != nil {
		return names{}, errors.Wrap(err, "who is in the cluster was not kept")
	}
	if !swapped {
		return names{}, errors.New("who is in the cluster changed at the same moment: asked again")
	}
	return now, c.keep("names", value)
}

// 「[Fable 5.2] handOn seals the key for each node of the cluster that asked for it and has it from」
// 「[Fable 5.2] no node of the cluster yet. Any node holding the key does this.」
func (c *Cluster) handOn(in names) error {
	var read []string
	for _, did := range in.Nodes {
		if did != c.DID {
			read = append(read, asksAt+did, sealedFor+did)
		}
	}
	if len(read) == 0 {
		return nil
	}
	held, err := c.Store.Read(read...)
	if err != nil {
		return errors.Wrap(err, "who asks for the cluster's key was not read")
	}
	for _, did := range in.Nodes {
		asked, is := held[asksAt+did]
		had := held[sealedFor+did]
		if !is || c.handed(did, had, in) {
			continue
		}
		to, err := askedKey(did, asked.Value)
		if err != nil {
			return err
		}
		value, err := c.sealTo(did, to, c.key)
		if err != nil {
			return err
		}
		if _, err := c.Store.Swap(map[string]int64{sealedFor + did: had.Revision, asksAt + did: asked.Revision}, map[string][]byte{sealedFor + did: value}); err != nil {
			return errors.Wrapf(err, "the cluster's key was not handed to %s", did)
		}
	}
	return nil
}

// 「[Fable 5.2] handed is whether did has this key from a node of the cluster already.」
func (c *Cluster) handed(did string, had Kept, in names) bool {
	var before sealed
	if had.Revision == 0 || json.Unmarshal(had.Value, &before) != nil {
		return false
	}
	return before.ID == idOf(c.key) && in.has(before.By) &&
		signedBy(before.By, before.Sig, "cluster-key", did, before.ID, before.Sealed) == nil
}
