package auth

import (
	"time"

	errors "github.com/teranos/sacred-error"
)

// "AND LAYE OWNS IDENTITY"
// "BUT LAYE DOES NOT REALLY OWN USER, THE QNTX WAY"

// LayeSays is whose a key is, by laye's record in etcd: the person whose
// passkey session said yes to it (/keys/<did>), or, for a session's key, the
// person whose key admitted it (/admitted/<did>). Found false is a key laye
// holds nothing of.
type LayeSays func(did string) (person string, found bool, err error)

// "why is it ag, why isnt it the sender that is wrong"
// "now i denied it"
//
// 「[Opus 5.6] ErrLetInByNobody is LayeSays of a session's key that another key let in at laye, where laye here」
// 「[Opus 5.6] knows no person of that other key. The session asked for nothing on this node: it is refused, and」
// 「[Opus 5.6] is not put before ROOT to admit. On 2026-12-26 an agent on T took a name, and its person was asked」
// 「[Opus 5.6] to make it ROOT on q.」
var ErrLetInByNobody = errors.New("laye let it in by the word of a key it knows no person of")

// SetLayeSays gives the node laye's record of whose a key is, or none.
func (h *Handler) SetLayeSays(says LayeSays) {
	h.layeSays = says
}

// 「[Fable 5.2] keepLayesUserFor keeps laye's id on the node's User for a person a grant of」
// 「[Fable 5.2] this node's speaks for. What the grant admits them as does not change.」
func (h *Handler) keepLayesUserFor(person string) {
	if h.layeUserOf == nil || person == "" {
		return
	}
	user, found, err := h.users.ByRoute(person)
	if err != nil {
		h.logger.Errorw("The User store did not answer for a person laye carried a key of", "error", err)
		return
	}
	if !found {
		user = User{}
	}
	h.keptByLayesUser(user, person)
}

// "laye owns identity, laye owns login, laye owns A2A"
//
// 「[Fable 5.2] LayeUserOf is the User laye keeps for a person, by laye's record of the route」
// 「[Fable 5.2] they are reached by (/routes/<route>): its id, and every route that User holds」
// 「[Fable 5.2] (/users/<id>). Found false is a route laye keeps no User for.」
type LayeUserOf func(route string) (id string, routes []string, found bool, err error)

// 「[Opus 5.5] SetLayeUserOf gives the node laye's record of whose User a route is, or none.」
func (h *Handler) SetLayeUserOf(of LayeUserOf) {
	h.layeUserOf = of
}

// 「[Fable 5.2] keptByLayesUser is the node's User for a person laye carried a key of, with」
// 「[Fable 5.2] the id laye keeps for them written on it the first time it is read. A node」
// 「[Fable 5.2] behind laye reads laye's record on every key laye carries, and nobody logs in」
// 「[Fable 5.2] at the node for it, so this is where the node comes to hold the same human by」
// 「[Fable 5.2] laye's id. Recording never fails the thing it records: an id not read is said.」
func (h *Handler) keptByLayesUser(user User, person string) User {
	// 「[Fable 5.2] An id once kept is not written over, so a User that holds one is not」
	// 「[Fable 5.2] asked about again: no read of etcd for it on every request.」
	if h.layeUserOf == nil || (user.ID != "" && user.AtIssuer != "") {
		return user
	}
	id, routes, found, err := h.layeUserOf(person)
	if err != nil {
		h.logger.Errorw("The User laye keeps for somebody was not read", "user", user.ID, "error", err)
		return user
	}
	if !found {
		return user
	}
	// "and in the future, when you try to login with a root_identity atproto, you get access to the user it belongs to, root in our case"
	// 「[Fable 5.2] laye knows one human by every route they hold; this node may know them by」
	// 「[Fable 5.2] another than the one laye named for this key. Its User reached by any of」
	// 「[Fable 5.2] them is the same human, and the first found is theirs.」
	if user.ID == "" {
		for _, route := range routes {
			held, ok, err := h.users.ByRoute(route)
			if err != nil {
				h.logger.Errorw("The User store did not answer for a route laye's User holds", "error", err)
				return user
			}
			if ok {
				user = held
				break
			}
		}
	}
	if user.ID == "" {
		return user
	}
	return h.keptByTheIssuersUser(user, id)
}

// "its the move of User from QNTX to laye bro, so laye truly owns identity"
//
// 「[Opus 5.5] routeSaid is the route this node knows somebody by, whom laye or this node's」
// 「[Opus 5.5] issuer named by the id it keeps for them. A route is itself. An id is a route」
// 「[Opus 5.5] of the one User here that holds it (AtIssuer), one this node admits: who may」
// 「[Opus 5.5] do what here is still read off the route. An id no User here holds, or one」
// 「[Opus 5.5] whose User no route admits, is handed back as it came, and is nobody. Two」
// 「[Opus 5.5] Users holding one id is an error, and admits neither.」
func (h *Handler) routeSaid(said string) (string, error) {
	if said == "" {
		return said, nil
	}
	if _, found, err := h.users.ByRoute(said); err != nil || found {
		return said, err
	}
	theirs, found, err := h.holdingID(said)
	if err != nil || !found {
		return said, err
	}
	return h.admittedRouteOf(theirs, said), nil
}

// "laye decides who a person is, by one id"
//
// 「[Opus 5.5] routeByID is the route this node knows somebody by whom it was told of by both:」
// 「[Opus 5.5] the id laye keeps for them and the route they came in by. The id decides. A」
// 「[Opus 5.5] route of that User stays the one they came in by, and a route that is another」
// 「[Opus 5.5] User's here, or nobody's, is the id's User's instead. Until a User here holds」
// 「[Opus 5.5] the id, the route is what is known of them, as it was.」
func (h *Handler) routeByID(id, route string) (string, error) {
	if id != "" {
		theirs, found, err := h.holdingID(id)
		if err != nil {
			return "", err
		}
		if found {
			if theirs.Reaches(route) {
				return route, nil
			}
			return h.admittedRouteOf(theirs, id), nil
		}
	}
	return h.routeSaid(route)
}

// 「[Opus 5.5] holdingID is the one User here that holds the id laye keeps for them.」
func (h *Handler) holdingID(id string) (User, bool, error) {
	held, err := h.users.List()
	if err != nil {
		return User{}, false, err
	}
	var theirs *User
	for i := range held {
		if held[i].AtIssuer != id {
			continue
		}
		if theirs != nil {
			return User{}, false, errors.Newf("Users %s and %s both hold the id %s", theirs.ID, held[i].ID, id)
		}
		theirs = &held[i]
	}
	if theirs == nil {
		return User{}, false, nil
	}
	return *theirs, true, nil
}

// 「[Opus 5.5] admittedRouteOf is a route of theirs this node admits, else what was said.」
func (h *Handler) admittedRouteOf(theirs User, said string) string {
	for _, a := range theirs.Accounts {
		if h.levelOf(a.CanonicalID) != "" {
			return a.CanonicalID
		}
	}
	for _, k := range theirs.Keys {
		if h.levelOf(k.DID) != "" {
			return k.DID
		}
	}
	return said
}

// whoLayeSays is the grant a key laye carried stands on when the node holds
// none of its own for it: the person laye's record names, at the level this
// node gives that person. The person is laye's to say; what they may do here
// is the node's, as the device flow decides it (device.go): a person this
// node no longer admits is nobody.
//
// "say it wants to request a grant, like k does"
// "why would i not be able to see q grant requests here on the ag on this machine from q?"
//
// 「[Fable 5.2] A key laye holds nothing of is nobody's yet, so it is put before this」
// 「[Fable 5.2] node's ROOT to admit, as a key that signed to the node itself is」
// 「[Fable 5.2] (unknown_key.go). The name laye carries it under is laye's own, so the key」
// 「[Fable 5.2] is told by its did alone.」
func (h *Handler) whoLayeSays(did string, now time.Time) (TokenInfo, error) {
	if h.layeSays == nil {
		return TokenInfo{}, errors.New("this node reads no record of laye's")
	}
	person, found, err := h.layeSays(did)
	if errors.Is(err, ErrLetInByNobody) {
		return TokenInfo{}, errors.Wrapf(err, "%s is nobody's here", did)
	}
	if err != nil {
		return TokenInfo{}, errors.Wrapf(err, "laye's record of %s was not read", did)
	}
	if !found {
		h.toldUnknown(did, "", now)
		return TokenInfo{}, errors.Newf("laye holds no person for %s", did)
	}
	if person, err = h.routeSaid(person); err != nil {
		return TokenInfo{}, errors.Wrapf(err, "the person laye names for %s was not read", did)
	}
	level := h.levelOf(person)
	if level == "" {
		return TokenInfo{}, errors.Newf("laye says %s is %s, and this node admits %s at no level", did, person, person)
	}
	user, _, err := h.users.ByRoute(person)
	if err != nil {
		return TokenInfo{}, errors.Wrapf(err, "the User laye's %s reaches was not read", person)
	}
	user = h.keptByLayesUser(user, person)
	return TokenInfo{
		Label:               "laye",
		DID:                 did,
		MintedBy:            person,
		MintedByUser:        user.ID,
		MintedByDisplayName: user.Name(),
		Level:               level,
		ClientDID:           did,
	}, nil
}
