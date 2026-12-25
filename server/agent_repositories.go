package server

import (
	"slices"
	"strings"

	"github.com/teranos/QNTX/internal/slug"
	grpcplugin "github.com/teranos/QNTX/plugin/grpc"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// "Right, so you don’t have access to the right repos?"
//
// 「[Opus 5.6] A namespace's repositories are the ones its plugins were added from: each enabled plugin whose」
// 「[Opus 5.6] record names the namespace it stands in (ADR-046). They are read out of ROOT's own lines, so no」
// 「[Opus 5.6] agent can name itself one.」

// 「[Opus 5.6] repositoriesOf is every repository of namespace, as owner/repo, by name.」
func (s *QNTXServer) repositoriesOf(namespace string) ([]string, error) {
	records, err := s.pluginRecords().Plugins()
	if err != nil {
		return nil, errors.Wrapf(err, "which repositories are %s's was not read", namespace)
	}
	repositories := []string{}
	for _, record := range records {
		stands, named := record.Config[grpcplugin.PluginNamespaceKey]
		if !named || !record.Enabled || strings.TrimSpace(stands) == "" || slug.Of(strings.TrimSpace(stands)) != slug.Of(namespace) {
			continue
		}
		source, err := readGitHubSource(record.Repo)
		if err != nil {
			return nil, errors.Wrapf(err, "the repository of plugin %s in %s was not read", record.Name, namespace)
		}
		if held := source.Owner + "/" + source.Repo; !slices.Contains(repositories, held) {
			repositories = append(repositories, held)
		}
	}
	slices.Sort(repositories)
	return repositories, nil
}

// 「[Opus 5.6] readsRepository is whether who asks is an agent the node runs in a namespace,」
// 「[Opus 5.6] and owner/repo is a repository of that namespace.」
//
// 「[Opus 5.6] Any other token acting there is not its agent, and is minted nothing.」
func (s *QNTXServer) readsRepository(admitted auth.Admission, owner, repo string) (bool, error) {
	if admitted.Grant == nil {
		return false, nil
	}
	for _, agent := range s.namespaceAgents.all() {
		if agent.did != admitted.Grant.DID {
			continue
		}
		repositories, err := s.repositoriesOf(agent.namespace)
		if err != nil {
			return false, err
		}
		// 「[Opus 5.6] GitHub reads a repository's name in any case.」
		return slices.ContainsFunc(repositories, func(held string) bool { return strings.EqualFold(held, owner+"/"+repo) }), nil
	}
	return false, nil
}
