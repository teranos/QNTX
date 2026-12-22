package server

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/pulse/async"
	"github.com/teranos/QNTX/server/statusline"
	errors "github.com/teranos/sacred-error"
)

// builtinExecutor is what a builtin_execute watcher reaches: the daemon's own
// registry, by name. A handler here is compiled into this node, so there is
// nothing to wait for — it is held or the name is wrong.
type builtinExecutor struct {
	registry    *async.HandlerRegistry
	noteFailure func(statusline.HandlerFailure)
}

// ExecuteBuiltin runs the named handler with the attestation as the job's
// payload, in the caller's goroutine. The watcher engine already runs each
// fire on its own, so a handler that waits on a CI run waits there.
func (b *builtinExecutor) ExecuteBuiltin(ctx context.Context, handlerName string, as *types.As) error {
	if b == nil || b.registry == nil {
		return errors.New("no handler registry to reach a built-in through")
	}
	handler := b.registry.Get(handlerName)
	if handler == nil {
		return errors.Wrapf(async.ErrHandlerNotRegistered, "no built-in named %s", handlerName)
	}

	job, err := builtinJob(handlerName, as)
	if err != nil {
		return err
	}

	start := time.Now()
	if err := handler.Execute(ctx, job); err != nil {
		// 「[Opus 5.5] The row reads this the way it reads a scheduled handler's failure:」
		// 「[Opus 5.5] same log, same slot.」
		if b.noteFailure != nil {
			b.noteFailure(statusline.HandlerFailure{
				Handler:     handlerName,
				ExecutionID: job.ID,
				Error:       err.Error(),
				Details:     errors.GetAllDetails(err),
				DurationMs:  int(time.Since(start).Milliseconds()),
			})
		}
		return err
	}
	return nil
}

// 「[Opus 5.5] builtinJob is the job a built-in runs for one attestation: the attestation is its」
// 「[Opus 5.5] payload.」
func builtinJob(handlerName string, as *types.As) (*async.Job, error) {
	payload, err := json.Marshal(as)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to marshal attestation %s for built-in %s", as.ID, handlerName)
	}
	now := time.Now()
	return &async.Job{
		ID:          "builtin:" + handlerName + ":" + as.ID,
		HandlerName: handlerName,
		Payload:     payload,
		Source:      "watcher",
		Status:      async.JobStatusRunning,
		MadeBy:      async.MadeByNoCaller,
		CreatedAt:   now,
		Pulse:       async.NoPulse(),
		Started:     async.At(now),
		Completed:   async.NotYet(),
		UpdatedAt:   now,
	}, nil
}

// 「[Opus 5.5] TakesMany is whether the named built-in takes a batch's rows at once.」
func (b *builtinExecutor) TakesMany(handlerName string) bool {
	if b == nil || b.registry == nil {
		return false
	}
	_, many := b.registry.Get(handlerName).(async.ManyHandler)
	return many
}

// 「[Opus 5.5] ExecuteBuiltinMany hands the rows of a batch to a built-in that takes many, in one」
// 「[Opus 5.5] call and in the order written, in the caller's goroutine.」
func (b *builtinExecutor) ExecuteBuiltinMany(ctx context.Context, handlerName string, ases []*types.As) error {
	if b == nil || b.registry == nil {
		return errors.New("no handler registry to reach a built-in through")
	}
	handler, many := b.registry.Get(handlerName).(async.ManyHandler)
	if !many {
		return errors.Wrapf(async.ErrHandlerNotRegistered, "no built-in named %s takes many", handlerName)
	}
	jobs := make([]*async.Job, 0, len(ases))
	for _, as := range ases {
		job, err := builtinJob(handlerName, as)
		if err != nil {
			return err
		}
		jobs = append(jobs, job)
	}
	if len(jobs) == 0 {
		return nil
	}
	start := time.Now()
	if err := handler.ExecuteMany(ctx, jobs); err != nil {
		if b.noteFailure != nil {
			b.noteFailure(statusline.HandlerFailure{
				Handler:     handlerName,
				ExecutionID: jobs[0].ID + " and the " + strconv.Itoa(len(jobs)-1) + " after it",
				Error:       err.Error(),
				Details:     errors.GetAllDetails(err),
				DurationMs:  int(time.Since(start).Milliseconds()),
			})
		}
		return err
	}
	return nil
}
