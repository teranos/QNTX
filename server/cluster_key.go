package server

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"time"

	"github.com/teranos/QNTX/internal/access"
	"github.com/teranos/QNTX/internal/cluster"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] joinsEvery is how often a node looks whether the cluster's key reached it, and」
// 「[Fable 5.2] whether a node it names asks for it.」
const joinsEvery = 10 * time.Second

// "The node should cease to be the primary unit that a human or Agent thinks in."
//
// 「[Fable 5.2] standInCluster has this node hold the cluster's key, in the etcd am.toml names.」
// 「[Fable 5.2] A node that names peers makes the key and seals it for each of them; a peer takes」
// 「[Fable 5.2] it from its primary. laye is nobody's cluster: what it signed is no key.」
func (s *QNTXServer) standInCluster(cfg *appcfg.Config, primary func(did string) bool) error {
	if cfg == nil || s.nodeDID == nil {
		return nil
	}
	store := clusterStore(cfg)
	if store == nil {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return errors.Wrap(err, "failed to resolve the home directory the cluster's key is kept under")
	}
	named := make([]string, 0, len(cfg.Nodes.Peers))
	for _, peer := range cfg.Nodes.Peers {
		named = append(named, peer.DID)
	}
	s.cluster = &cluster.Cluster{
		DID: s.nodeDID.DID, Node: s.nodeDID.PrivateKey, Names: named, Store: store,
		From: func(did string) bool { return did != cfg.Laye.DID && primary(did) },
		Dir:  filepath.Join(home, ".qntx", "cluster"),
		Took: func(purpose, did string) {
			s.logger.Infow("This node holds the key of what the cluster owns", "of", purpose, "did", did)
		},
	}
	s.wg.Go("cluster.join", s.joinCluster)
	return nil
}

// 「[Fable 5.2] joinCluster joins until the node stops, and says each change of how that goes once.」
func (s *QNTXServer) joinCluster() {
	said := joinSaid{last: "not asked yet"}
	ticker := time.NewTicker(joinsEvery)
	defer ticker.Stop()
	for {
		err := s.cluster.Join()
		if err == nil {
			err = s.agentsAreTheClusters()
		}
		s.sayJoin(&said, err, time.Now())
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// 「[Fable 5.2] joinSaid is what the join said last, and since when this node holds no key.」
type joinSaid struct {
	last     string
	notSince time.Time
}

// 「[Fable 5.2] sayJoin says how a pass went where that differs from the pass before. A node that」
// 「[Fable 5.2] holds the key again says since when it did not. On q, 2026-12-24, the node said it」
// 「[Fable 5.2] held the key at 22:11:31, did not stand at 22:22:20, and held it again by 22:22:51:」
// 「[Fable 5.2] that last line was the same as the first, the logger writes the same line within」
// 「[Fable 5.2] the hour as its 1st, 4th, 16th (internal/logger/collect.go), and so it was not written.」
func (s *QNTXServer) sayJoin(said *joinSaid, err error, at time.Time) {
	now := ""
	if err != nil {
		now = err.Error()
	}
	if err != nil && said.notSince.IsZero() {
		said.notSince = at
	}
	if now == said.last {
		return
	}
	said.last = now
	switch {
	case err == nil && said.notSince.IsZero():
		s.logger.Infow("This node holds the cluster's key", "names", len(s.cluster.Names))
	case err == nil:
		s.logger.Infow("This node holds the cluster's key", "names", len(s.cluster.Names),
			"not_since", said.notSince.UTC().Format(time.RFC3339))
		said.notSince = time.Time{}
	case errors.Is(err, cluster.ErrNoKey):
		s.logger.Infow("This node asked for the cluster's key, and waits for the node that names it")
	default:
		s.logger.Errorw("This node does not stand in the cluster", "error", err)
	}
}

// 「[Fable 5.2] clustersKey is the key of what purpose names in namespace, the same at every node of」
// 「[Fable 5.2] the cluster; own is the one this node's key gives. system is each node's own, and so」
// 「[Fable 5.2] is a namespace still called default: q's and l's are two, and share only the name.」
func (s *QNTXServer) clustersKey(namespace, purpose string, own ed25519.PrivateKey) (ed25519.PrivateKey, error) {
	if s.cluster == nil || namespace == auth.NamespaceSystem || namespace == access.NamespaceDefaultOfOld {
		return own, nil
	}
	return s.cluster.KeyOf(purpose, own)
}

// 「[Fable 5.2] clustersAgent is the agent of that purpose in namespace, the same one at every node」
// 「[] of the cluster.」
func (s *QNTXServer) clustersAgent(node ed25519.PrivateKey, namespace, purpose, home string) (*rootAgent, error) {
	own, err := access.DeriveKey(node, purpose)
	if err != nil {
		return nil, err
	}
	key, err := s.clustersKey(namespace, purpose, own)
	if err != nil {
		return nil, err
	}
	return agentOf(key, purpose, home)
}

// 「[Fable 5.2] agentsAreTheClusters keeps for the cluster each agent this node held before the」
// 「[Fable 5.2] key reached it. One the cluster knows by another DID is said: two nodes held it.」
func (s *QNTXServer) agentsAreTheClusters() error {
	for purpose, agent := range s.namespaceAgents.all() {
		clusters, err := s.clustersAgent(s.nodeDID.PrivateKey, agent.namespace, purpose, agent.home)
		if err != nil {
			return errors.Wrapf(err, "the agent %s was not kept as the cluster's", purpose)
		}
		if clusters.did != agent.did {
			return errors.Newf("the agent %s is %s in the cluster and %s here, until this node starts again", purpose, clusters.did, agent.did)
		}
	}
	return nil
}
