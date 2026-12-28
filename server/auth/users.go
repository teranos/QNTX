package auth

import (
	"time"

	"github.com/teranos/QNTX/ats/identity"
	"github.com/teranos/QNTX/internal/access"
	errors "github.com/teranos/sacred-error"
)

// What minted a did:key, and the User records, live in internal/access,
// which storage can import without importing the server.
const (
	OriginBrowser = access.OriginBrowser
	OriginDevice  = access.OriginDevice
	RootName      = access.RootName
)

type (
	UserKey     = access.UserKey
	UserAccount = access.UserAccount
	User        = access.User
)

// UserStore is where Users are kept: the system namespace, above the
// namespaces a User lives in (ADR-031). Nil when the backend has none.
type UserStore interface {
	// ByRoute resolves an auth.root_identities entry to the User it reaches.
	// False means no User has been created for it.
	ByRoute(route string) (User, bool, error)
	// List returns every User. How many there are is what decides ROOT.
	List() ([]User, error)
	// Put writes a User whole, replacing what was there.
	Put(u User) error
}

// joinUser records who an admission reached, creating the User the first time a
// route proves itself.

// Creating is not recording. ADR-030 says recording never fails the thing it
// records, and that holds for the key this browser adds — one more place to
// reach someone who already exists.

// It cannot hold for the User itself. Proving a listed route is what creates
// the ROOT User (ADR-031), so a claim that could not write one has claimed
// nothing, and admitting the browser anyway leaves it signed in as nobody.
func (h *Handler) joinUser(route string, matched *SignedBinding, layeDID string) (User, error) {
	u, found, err := h.users.ByRoute(route)
	if err != nil {
		return User{}, errors.Wrapf(err, "failed to read the User %q reaches", route)
	}

	if !found || h.rootReachesOnlyADoor(route, u) {
		u, err = h.reachRoot(route, func(u User) User { return withRoute(u, route, matched) })
		if err != nil {
			return User{}, errors.Wrapf(err, "failed to create the User %q reaches", route)
		}
	}

	// What the provider showed at this login, over whatever it showed last.
	u, pictured := u.WithPicture(route, h.pictureFor(matched))
	// The binding this sign-in proved, kept on its account, so the passkey after
	// it asks about this proof, including on an account joined before bindings.
	u, bound := withBindingKept(u, route, matched)

	// The browser this login came from is one more place the User is reachable.
	if u.HoldsKey(layeDID) && !pictured && !bound {
		return u, nil
	}
	if !u.HoldsKey(layeDID) {
		u.Keys = append(u.Keys, UserKey{DID: layeDID, Origin: OriginBrowser})
	}
	if err := h.users.Put(u); err != nil {
		// Losing a way to reach a User is not losing the User, and neither is
		// losing a picture. This login stands; the next one writes the key
		// again, and the next ceremony the picture.
		h.logger.Errorw("could not record the key or the picture a User logged in with",
			"user", u.ID, "did", layeDID, "error", err)
	}
	return u, nil
}

// "and i could have my azure as another root identity"
//
// 「[Opus 5.6] rootReachesOnlyADoor is a route that is ROOT's and reaches a public registration:」
// 「[Opus 5.6] the account registered at a door before it was listed. There is one ROOT User, and」
// 「[Opus 5.6] the route joins it. The registration stays at its door.」
func (h *Handler) rootReachesOnlyADoor(route string, reached User) bool {
	return reached.Level == LevelPublicRegistration && h.levelOf(route) == LevelRoot
}

// userFor resolves the User a route reaches, for carrying into a session. A
// route nothing holds gives the zero User — this is a lookup, and failing it is
// not a reason to refuse a login.
func (h *Handler) userFor(route string) User {
	u, found, err := h.users.ByRoute(route)
	if err != nil {
		h.logger.Errorw("could not read the User a session belongs to", "route", route, "error", err)
		return User{}
	}
	if !found {
		h.logger.Warnw("a session was issued for a route no User holds", "route", route)
		return User{}
	}
	return u
}

// joinDeviceKey records the key an authenticator derived for this device.

// Enrolment is the moment a biometric and an account can be tied together
// (ADR-030), so it is where the device key lands. The same finger derives the
// same key, which is why enrolling twice is not two keys.
func (h *Handler) joinDeviceKey(route, ownerDID string) {
	if ownerDID == "" {
		return
	}

	u, found, err := h.users.ByRoute(route)
	if err != nil {
		h.logger.Errorw("could not read the User enrolling a device",
			"route", route, "did", ownerDID, "error", err)
		return
	}
	if !found {
		h.logger.Warnw("a device was enrolled for a route no User holds",
			"route", route, "did", ownerDID)
		return
	}
	if u.HoldsKey(ownerDID) {
		return
	}

	u.Keys = append(u.Keys, UserKey{DID: ownerDID, Origin: OriginDevice})
	if err := h.users.Put(u); err != nil {
		h.logger.Errorw("could not record the device key a User enrolled",
			"user", u.ID, "did", ownerDID, "error", err)
	}
}

// userFromThePrimary is the User a route the primary vouched for reaches here.
// On a node nobody owns, a listed route back from the primary is the claim.
func (h *Handler) userFromThePrimary(route string) (User, error) {
	u, found, err := h.users.ByRoute(route)
	if err != nil {
		return User{}, errors.Wrapf(err, "failed to read the User %q reaches", route)
	}
	// An unlisted route reaches the User it already had, or none.
	if h.levelOf(route) != LevelRoot || (found && !h.rootReachesOnlyADoor(route, u)) {
		return u, nil
	}
	return h.reachRoot(route, vouchedBy(h.loginAt, route))
}

// vouchedBy writes a route onto a User as an account the primary proved. No
// binding is kept: the primary's word is the proof, asked again at each login.
func vouchedBy(primary, route string) func(User) User {
	return func(u User) User {
		u.Accounts = append(u.Accounts, UserAccount{Provider: primary, CanonicalID: route})
		return u
	}
}

// reachRoot records a proven route against the User it belongs to, written on
// by onto as the key or the account it is.

// Every route reaching here is listed in auth.root_identities, and listing
// several is how one User is reached from more than one place (ADR-030). A
// Mastodon account and an atproto DID are two routes to one person.
func (h *Handler) reachRoot(route string, onto func(User) User) (User, error) {
	// Read then write, with a network round trip in between. Two routes proving
	// themselves at once would each find no ROOT and each create one, and a node
	// with two ROOT Users has no owner.
	h.creating.Lock()
	defer h.creating.Unlock()

	existing, err := h.users.List()
	if err != nil {
		return User{}, errors.Wrapf(err, "failed to read the Users before recording %q", route)
	}

	for _, held := range existing {
		if held.Level != LevelRoot {
			continue
		}
		u := onto(held)
		if err := h.users.Put(u); err != nil {
			return User{}, errors.Wrapf(err, "failed to add %q to ROOT User %s", route, u.ID)
		}
		h.logger.Infow("route joined to the ROOT User", "user", u.ID, "route", route)
		return u, nil
	}

	// Nobody yet. Proving a listed route is what creates the first User, and
	// the first User is always the ROOT User (ADR-031).
	u := User{Level: LevelRoot, CreatedAt: time.Now().UTC().UnixMilli()}
	u.ID, err = identity.GenerateUserID("user")
	if err != nil {
		return User{}, errors.Wrapf(err, "failed to generate a User id for %q", route)
	}

	u = onto(u)
	if err := h.users.Put(u); err != nil {
		return User{}, errors.Wrapf(err, "failed to write the User created for %q", route)
	}
	h.logger.Infow("ROOT User claimed", "user", u.ID, "level", u.Level, "route", route)
	// The node stopped being claimable. Written here rather than at /setup/claim,
	// because starting a ceremony is not finishing one and only this line means
	// the node has an owner.
	h.attest(PredicateClaimed, u.ID, map[string]any{"route": route, "level": string(u.Level)})
	return u, nil
}

// withBindingKept writes the binding a sign-in just proved onto the account it
// is for, the newest proof over the last, and reports whether there was such
// an account. A did:key route is a key and has no account to write one on.
func withBindingKept(u User, route string, matched *SignedBinding) (User, bool) {
	for i, a := range u.Accounts {
		if a.CanonicalID == route {
			u.Accounts[i].Binding = matched
			return u, true
		}
	}
	return u, false
}

// withRoute writes a route onto a User as the key or the account it is.
func withRoute(u User, route string, matched *SignedBinding) User {
	if matched == nil {
		u.Keys = append(u.Keys, UserKey{DID: route, Origin: OriginBrowser})
		return u
	}

	handle := ""
	if matched.Claim.Handle != nil {
		handle = *matched.Claim.Handle
	}
	u.Accounts = append(u.Accounts, UserAccount{
		Provider:    matched.Claim.Provider,
		CanonicalID: route,
		Handle:      handle,
		Binding:     matched,
	})
	return u
}
