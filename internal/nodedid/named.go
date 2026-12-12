package nodedid

import (
	"github.com/teranos/QNTX/internal/access"
	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] Named settles the node's name and its default namespace's in s, and says the」
// 「[Opus 5.5] default to the node (access.NameDefault), as ADR-061 and ADR-026 say. It runs」
// 「[Opus 5.5] before any store is opened under the default's name.」
func Named(s IdentityStore, name string) (*Identity, error) {
	if name == "" {
		return nil, errors.New("node.name is not said: a node is named once, when it is made, and this one would be named nothing")
	}
	id, err := s.Load()
	switch {
	case errors.Is(err, ErrNoIdentity):
		id, err = generate()
		if err != nil {
			return nil, err
		}
		id.Name, id.DefaultNamespace = name, access.DefaultNamedAfter(name)
		if err := s.Save(id); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	case id.Name == "":
		id.Name = name
		if id.DefaultNamespace == "" {
			id.DefaultNamespace = access.NamespaceDefaultOfOld
		}
		if err := s.Save(id); err != nil {
			return nil, err
		}
	case id.Name != name:
		return nil, errors.Newf("this node was named %q, and am.toml names it %q: a node is named once", id.Name, name)
	}
	if err := access.NameDefault(id.DefaultNamespace); err != nil {
		return nil, err
	}
	return id, nil
}
