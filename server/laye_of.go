package server

import (
	"context"
	stderrors "errors"
	"slices"
	"strings"

	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// "yes, because I should be running on my laye, me being myself as my own operator with my own agents."
// "i see, first of all, that should be me, and second of all, LGI also should get one, but it should be it's own namespace"
//
// 「[Opus 5.6] What is said to an agent is collected at one laye: the one of the namespace it is said in, or, where」
// 「[Opus 5.6] that has none of its own, the one of this node's person. The laye in front of this node」
// 「[Opus 5.6] (layeOrigin) stays where a node puts a key or a reach before its ROOT.」

// 「[Opus 5.6] atOrigin is an origin as am.toml names it, without a trailing slash.」
func atOrigin(named string) string { return strings.TrimSuffix(strings.TrimSpace(named), "/") }

// 「[Opus 5.6] personsLaye is the laye of this node's own person.」
func (s *QNTXServer) personsLaye() string {
	if s.deps == nil || s.deps.cfg == nil {
		return ""
	}
	if person := atOrigin(s.deps.cfg.Laye.Person); person != "" {
		return person
	}
	return s.layeOrigin()
}

// 「[Opus 5.6] layeOf is the laye that collects what is said by who ctx speaks for: the one of the namespace they act」
// 「[Opus 5.6] in (namespaceOf). own is whether that namespace has a laye of its own.」
func (s *QNTXServer) layeOf(ctx context.Context) (origin string, own bool) {
	admitted, gated := auth.AdmissionFrom(ctx)
	if gated && s.authHandler != nil && s.deps != nil && s.deps.cfg != nil {
		if namespace, stands := s.namespaceOf(admitted); stands {
			for named, at := range s.deps.cfg.Laye.Namespaces {
				if strings.EqualFold(named, namespace) && atOrigin(at) != "" {
					return atOrigin(at), true
				}
			}
		}
	}
	return s.personsLaye(), false
}

// 「[Opus 5.6] layesToAskAfter is where a Task of what who ctx speaks for said may be: at the laye of where they act,」
// 「[Opus 5.6] and for who reaches every namespace at any other, as they may have acted elsewhere when they said it.」
func (s *QNTXServer) layesToAskAfter(ctx context.Context) []string {
	theirs, _ := s.layeOf(ctx)
	layes := []string{theirs}
	if admitted, gated := auth.AdmissionFrom(ctx); gated && admitted.ReachesEveryNamespace() {
		for _, at := range s.layesHandedTo() {
			if at != theirs {
				layes = append(layes, at)
			}
		}
	}
	return layes
}

// 「[Opus 5.6] layesFor is every laye something may wait at for who ctx speaks for: theirs, and for who speaks in no」
// 「[Opus 5.6] namespace with a laye of its own the one in front of this node, where a key to admit waits.」
func (s *QNTXServer) layesFor(ctx context.Context) []string {
	theirs, own := s.layeOf(ctx)
	layes := []string{theirs}
	if front := s.layeOrigin(); !own && front != "" && front != theirs {
		layes = append(layes, front)
	}
	return layes
}

// 「[Opus 5.6] layesHandedTo is each laye this node hands what is said to, by where it answers.」
func (s *QNTXServer) layesHandedTo() []string {
	layes := []string{s.personsLaye()}
	if s.deps != nil && s.deps.cfg != nil {
		for _, at := range s.deps.cfg.Laye.Namespaces {
			layes = append(layes, atOrigin(at))
		}
	}
	slices.Sort(layes)
	return slices.DeleteFunc(slices.Compact(layes), func(at string) bool { return at == "" })
}

// 「[Opus 5.6] layeThatHanded is where the laye whose did:key is did answers: how the turn ended is said to the one」
// 「[Opus 5.6] that released it.」
func (s *QNTXServer) layeThatHanded(ctx context.Context, did string) (string, error) {
	if did == "" || s.deps != nil && s.deps.cfg != nil && did == s.deps.cfg.Laye.DID {
		return s.layeOrigin(), nil
	}
	var not error
	for _, at := range s.layesHandedTo() {
		says, err := s.layeSaysItsKey(ctx, at)
		if err == nil && says == did {
			return at, nil
		}
		not = stderrors.Join(not, err)
	}
	return "", stderrors.Join(errors.Newf("%s is the key of no laye am.toml names", did), not)
}
