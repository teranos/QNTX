package answered

import (
	"context"

	errors "github.com/teranos/sacred-error"
)

// "for this logline we aren't really saying anything, even though QNTX has the
// ability to perfectly compute what to say and can thread logs through"
// 「[Opus 5.5] Held is the Error a request was answered no with, for the layer that opened」
// 「[Opus 5.5] the hold. The line that says no knows why and not the request; the access log」
// 「[Opus 5.5] knows the request and not why. The hold carries the why out, so one line says both.」
type Held struct {
	made errors.Error
	held bool
}

type heldKey struct{}

// 「[Opus 5.5] WithHeld opens a hold on ctx: whatever answers the request no below it is held there.」
func WithHeld(ctx context.Context) (context.Context, *Held) {
	held := &Held{}
	return context.WithValue(ctx, heldKey{}, held), held
}

// 「[Opus 5.5] Hold puts made in the hold ctx carries, and reports whether one was open. The first」
// 「[Opus 5.5] is kept: it is the one whose status was written, and a request is answered once.」
func Hold(ctx context.Context, made errors.Error) bool {
	held, open := ctx.Value(heldKey{}).(*Held)
	if !open {
		return false
	}
	if !held.held {
		held.made, held.held = made, true
	}
	return true
}

// 「[Opus 5.5] Made is the Error held, and false when nothing below answered no through Hold.」
func (h *Held) Made() (errors.Error, bool) {
	if h == nil || !h.held {
		return errors.Error{}, false
	}
	return h.made, true
}
