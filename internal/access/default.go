package access

import (
	"sync"

	"github.com/teranos/QNTX/internal/slug"
	errors "github.com/teranos/sacred-error"
)

// The default namespace is named after its node, once: ADR-026, "The default
// is named after its node".

// NamespaceDefaultOfOld is the name the default namespace was given on a node
// made before its default was named after it, which that node keeps.
const NamespaceDefaultOfOld = "default"

// DefaultNamedAfter is the name the default namespace of a node named name is
// made with.
func DefaultNamedAfter(name string) string {
	return "default-" + slug.Of(name)
}

var (
	defaultMu    sync.RWMutex
	defaultName  string
	defaultNamed bool
)

// NameDefault says once what this node's default namespace is called. A second
// call that names it otherwise is refused: the default gets its name once.
func NameDefault(name string) error {
	if name == "" {
		return errors.New("the default namespace is named nothing")
	}
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultNamed && defaultName != name {
		return errors.Newf("the default namespace is %s, and is not named again as %s", defaultName, name)
	}
	defaultName, defaultNamed = name, true
	return nil
}

// NamespaceDefault is this node's default namespace, as the node named it
// (NameDefault). A node that has not named it has none, and asking for it is a
// program that opened a store before the node was named.
func NamespaceDefault() string {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	if !defaultNamed {
		panic("the default namespace was asked for before the node named it (nodedid.Named)")
	}
	return defaultName
}
