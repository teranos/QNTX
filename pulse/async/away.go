package async

// "i am disconnected"
// "right, so it should jus tbe one loop. and Pulse as the resource aware owner right?"
//
// 「[Opus 5.5] A job that asked something of another node, and reached nobody there, has not failed:」
// 「[Opus 5.5] the other node is starting, or the way to it is gone. The job waits, and so do the others」
// 「[Opus 5.5] of its handler, until one of them is answered. On 2026-12-19 q started again in 18」
// 「[Opus 5.5] seconds, and k failed four landings and six of a vault's folders in them.」

import (
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.5] ErrAway is what a job's error is when what it asked did not answer, and would later.」
var ErrAway = errors.New("it does not answer now")

// 「[Opus 5.5] Away is err as it was said, and ErrAway.」
func Away(err error) error { return away{err} }

type away struct{ error }

func (a away) Unwrap() error        { return a.error }
func (a away) Is(target error) bool { return target == ErrAway }

// 「[Opus 5.5] awayFor is how long a handler's jobs wait before one of them asks again.」
var awayFor = 30 * time.Second

// 「[Opus 5.5] wentAway holds the jobs of a handler for awayFor, said in the log the first time.」
func (wp *WorkerPool) wentAway(handler string, why error) {
	wp.mu.Lock()
	_, known := wp.away[handler]
	if wp.away == nil {
		wp.away = map[string]time.Time{}
	}
	wp.away[handler] = time.Now().Add(awayFor)
	wp.mu.Unlock()
	if !known {
		wp.logger.Pulse("Jobs wait until what they ask answers again", "handler", handler, "why", why)
	}
}

// 「[Opus 5.5] answered is a handler's job that ended after its jobs had waited: the rest goes on.」
func (wp *WorkerPool) answered(handler string) {
	wp.mu.Lock()
	_, waited := wp.away[handler]
	delete(wp.away, handler)
	wp.mu.Unlock()
	if waited {
		wp.logger.Pulse("What the jobs ask answers again", "handler", handler)
	}
}

// 「[Opus 5.5] handlersAway is the handlers whose jobs wait for what they ask.」
func (wp *WorkerPool) handlersAway() []string {
	wp.mu.Lock()
	defer wp.mu.Unlock()
	var away []string
	for handler, until := range wp.away {
		if time.Now().Before(until) {
			away = append(away, handler)
		}
	}
	return away
}
