package auth

import (
	"encoding/json"
	"net/http"
	"net/mail"
	"slices"
	"strings"

	"github.com/teranos/QNTX/internal/governance"
)

// How long a display_name, an email and a phone number may be. A phone number
// is at most 15 digits (E.164) once the separators a person typed are gone.
const (
	maxDisplayName = 64
	maxEmail       = 320
	maxPhone       = 64
	maxPhoneDigits = 15
	minPhoneDigits = 3
)

// MaxName is how long a name may be: a person's display_name, and the name an
// agent gives itself (i name).
const MaxName = maxDisplayName

// arrival is what a User chose to say about themselves. Every field is
// optional (ADR-033).
type arrival struct {
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Phone       string `json:"phone"`
}

// Profile is what a User is named and what they have said. Name is set even
// when display_name is empty: the ROOT User is root until it says otherwise
// (ADR-031).
type Profile struct {
	DisplayName    string   `json:"display_name,omitempty"`
	Name           string   `json:"name"`
	EmailAddresses []string `json:"email_addresses,omitempty"`
	PhoneNumbers   []string `json:"phone_numbers,omitempty"`
}

// phoneDigits reduces what a person typed to the number itself: a leading +
// and digits, with spaces, dots, hyphens and parentheses dropped. False is a
// character no phone number carries, or a + anywhere but first.
func phoneDigits(typed string) (string, bool) {
	var number strings.Builder
	for i, c := range typed {
		switch {
		case c >= '0' && c <= '9':
			number.WriteRune(c)
		case c == '+' && i == 0:
			number.WriteRune(c)
		case c == ' ' || c == '-' || c == '.' || c == '(' || c == ')':
		default:
			return "", false
		}
	}
	return number.String(), true
}

// looksLikePhone says whether this reads as a phone number, and what to keep
// of it. Ringing it is the only proof one works; this is what can be known
// without dialling anything.
func looksLikePhone(typed string) (string, bool) {
	number, ok := phoneDigits(typed)
	if !ok {
		return "", false
	}
	digits := len(strings.TrimPrefix(number, "+"))
	if digits < minPhoneDigits || digits > maxPhoneDigits {
		return "", false
	}
	return number, true
}

// looksLikeEmail parses the address per RFC 5322. Delivery is the only proof
// one works; this is the whole of what can be known without sending anything.
func looksLikeEmail(address string) bool {
	parsed, err := mail.ParseAddress(address)
	// ParseAddress takes a display name in front of the angle brackets. An
	// address is the address alone.
	return err == nil && parsed.Address == address
}

// holdsEmail reports whether this address is already one of the User's.
func holdsEmail(u User, address string) bool {
	for _, held := range u.EmailAddresses {
		if strings.EqualFold(held, address) {
			return true
		}
	}
	return false
}

// HandleArrivalStatus says what the caller's User is called.
// GET /auth/user/arrival
func (h *Handler) HandleArrivalStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.writeError(w, r, http.StatusMethodNotAllowed, governance.Say("method-not-allowed"), nil)
		return
	}

	u, _, ok := h.arrivingUser(w, r)
	if !ok {
		return
	}
	h.writeJSON(w, http.StatusOK, profileOf(u))
}

// HandleArrive records the display_name and email a User chose. Neither is
// required, and a body with neither is a person who chose to say nothing.
// POST /auth/user/arrive
func (h *Handler) HandleArrive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.writeError(w, r, http.StatusMethodNotAllowed, governance.Say("method-not-allowed"), nil)
		return
	}

	u, route, ok := h.arrivingUser(w, r)
	if !ok {
		return
	}

	var body arrival
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-body-did-not-parse-as-json"), err)
		return
	}

	displayName := strings.TrimSpace(body.DisplayName)
	if refusal, bad := refuseName(u, displayName); bad {
		h.writeError(w, r, http.StatusBadRequest, refusal, nil)
		return
	}

	email := strings.TrimSpace(body.Email)
	if email != "" && len(email) > maxEmail {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-email-is-longer-than-320-characters"), nil)
		return
	}
	if email != "" && !looksLikeEmail(email) {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-email-did-not-parse"), nil)
		return
	}

	typedPhone := strings.TrimSpace(body.Phone)
	if len(typedPhone) > maxPhone {
		h.writeError(w, r, http.StatusBadRequest, governance.Say("the-phone-number-is-longer-than-64"), nil)
		return
	}
	phone := ""
	if typedPhone != "" {
		number, ok := looksLikePhone(typedPhone)
		if !ok {
			h.writeError(w, r, http.StatusBadRequest, governance.Say("the-phone-number-did-not-parse", "typed-phone", typedPhone), nil)
			return
		}
		phone = number
	}

	changed := false
	if displayName != "" {
		u.DisplayName = displayName
		changed = true
	}
	if email != "" && !holdsEmail(u, email) {
		u.EmailAddresses = append(u.EmailAddresses, email)
		changed = true
	}
	if phone != "" && !slices.Contains(u.PhoneNumbers, phone) {
		u.PhoneNumbers = append(u.PhoneNumbers, phone)
		changed = true
	}

	if changed {
		if err := h.users.Put(u); err != nil {
			h.attest(PredicateUnanswered, route, map[string]any{
				"asked": "User store", "doing": "write", "user": u.ID, "error": err.Error(),
			})
			// Past the session gate, so nothing is withheld.
			h.writeError(w, r, http.StatusInternalServerError, governance.Say("user-was-not-written", "id", u.ID), shown{err})
			return
		}
		h.logger.Infow("User said who they are",
			"user", u.ID, "display_name", u.DisplayName, "emails", len(u.EmailAddresses),
			"phones", len(u.PhoneNumbers), "level", u.Level)
		// Settled once, so when it settled is worth going back to.
		if displayName != "" {
			h.attest(PredicateNamed, route, map[string]any{
				"user":         u.ID,
				"display_name": u.DisplayName,
			})
		}
	}

	h.writeJSON(w, http.StatusOK, profileOf(u))
}

// profileOf is what to publish about a User to the User themselves.
func profileOf(u User) Profile {
	return Profile{
		DisplayName:    u.DisplayName,
		Name:           u.Name(),
		EmailAddresses: u.EmailAddresses,
		PhoneNumbers:   u.PhoneNumbers,
	}
}

// refuseName says why this display_name cannot be taken, and whether it is
// refused at all. Empty is never refused — it is a person saying nothing.
func refuseName(u User, displayName string) (string, bool) {
	if displayName == "" {
		return "", false
	}
	if len(displayName) > maxDisplayName {
		return governance.Say("the-display-name-is-longer-than-64"), true
	}

	// "display_name of root cannot be changed anymore when set"
	if u.DisplayName != "" {
		return governance.Say("the-display-name-is-already-set"), true
	}

	// "regardless of root_identity setting it or not, root is never an available display name except for the one root identity user, they dont need to set their display name as root"
	if strings.EqualFold(displayName, RootName) {
		return governance.Say("is-not-available", "root-name", RootName), true
	}
	return "", false
}

// arrivingUser resolves the caller to the User a half-admission reaches, and
// writes the refusal itself when there is none.
func (h *Handler) arrivingUser(w http.ResponseWriter, r *http.Request) (User, string, bool) {
	// A session, and not the half-admission laye leaves behind. A display_name
	// is settled once and can never be taken back, and an admission nobody
	// finished must not leave a permanent mark.
	route, ok := h.presented(r).Admitted()
	if !ok {
		h.writeError(w, r, http.StatusForbidden, governance.Say("no-session"), nil)
		return User{}, "", false
	}

	u, found, err := h.users.ByRoute(route)
	if err != nil {
		h.attest(PredicateUnanswered, route, map[string]any{
			"asked": "User store", "doing": "read", "error": err.Error(),
		})
		h.writeError(w, r, http.StatusInternalServerError, governance.Say("the-user-store-did-not-answer-for", "route", route), shown{err})
		return User{}, "", false
	}
	if !found {
		h.writeError(w, r, http.StatusNotFound, governance.Say("no-user-holds", "route", route), nil)
		return User{}, "", false
	}
	return u, route, true
}
