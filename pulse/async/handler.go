package async

import (
	"context"
	"fmt"
	"sync"
	"time"

	errors "github.com/teranos/sacred-error"
)

// JobHandler defines the interface for executing a specific job type.
// Domain packages implement this interface to handle their job types,
// allowing the async infrastructure to remain decoupled from domain logic.
//
// Design: Dependency Inversion
// - async package defines this abstraction
// - domain packages provide implementations
// - worker pool executes jobs through handlers without knowing domain details
//
// ARCHITECTURE: Generic handler system
// - Handlers identify themselves by name (e.g., "data.batch-import", "ml.inference")
// - Handlers decode their own payload types from job.Payload
// - Infrastructure doesn't know about domain-specific data structures
type JobHandler interface {
	// Execute runs the job and returns any error encountered.
	// The handler should:
	// - Decode job.Payload into handler-specific struct
	// - Update job.Progress as work proceeds
	// - Return nil on success, error on failure
	//
	// Context cancellation: Handlers MUST check ctx.Done() periodically
	// and exit cleanly with checkpointed state when cancelled.
	Execute(ctx context.Context, job *Job) error

	// Name returns the handler name (e.g., "data.batch-import", "ml.inference").
	// Used for handler registration and job routing.
	Name() string
}

// 「[Opus 5.5] ManyHandler is a handler that takes the jobs of a batch written together at once,」
// 「[Opus 5.5] in the order written: one call, where Execute would be called for each.」
type ManyHandler interface {
	ExecuteMany(ctx context.Context, jobs []*Job) error
}

// HandlerRegistry manages job handlers by name.
// Thread-safe for concurrent handler registration and lookup.
//
// ARCHITECTURE: Generic handler registry
//   - Handlers register by name (e.g., "data.batch-import", "ml.inference")
//   - Infrastructure routes jobs by HandlerName, not domain-specific types
//   - Domain packages own handler names and payload structures
//   - Plugin handlers MUST be namespaced as "pluginName/handlerName" (e.g. "duif/route-changed")
//     to prevent collisions when multiple plugins declare the same raw handler name.
type HandlerRegistry struct {
	handlers map[string]JobHandler // Handler name -> handler
	mu       sync.RWMutex
}

// NewHandlerRegistry creates an empty handler registry.
func NewHandlerRegistry() *HandlerRegistry {
	return &HandlerRegistry{
		handlers: make(map[string]JobHandler),
	}
}

// Register adds a handler using its name.
// Panics if a handler is already registered with that name.
func (r *HandlerRegistry) Register(handler JobHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()

	handlerName := handler.Name()
	if _, exists := r.handlers[handlerName]; exists {
		panic(fmt.Sprintf("handler already registered for name: %s", handlerName))
	}
	r.handlers[handlerName] = handler
}

// Replace registers a handler, overwriting any existing handler with the same name.
// Used during plugin hot-restart to update the proxy to the new plugin connection.
func (r *HandlerRegistry) Replace(handler JobHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers[handler.Name()] = handler
}

// Remove deletes a handler by name. No-op if the handler doesn't exist.
func (r *HandlerRegistry) Remove(handlerName string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.handlers, handlerName)
}

// Get retrieves the handler for a handler name.
// Returns nil if no handler is registered.
func (r *HandlerRegistry) Get(handlerName string) JobHandler {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.handlers[handlerName]
}

// Has checks if a handler is registered for a name.
func (r *HandlerRegistry) Has(handlerName string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, exists := r.handlers[handlerName]
	return exists
}

// Names returns all registered handler names.
func (r *HandlerRegistry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	names := make([]string, 0, len(r.handlers))
	for name := range r.handlers {
		names = append(names, name)
	}
	return names
}

// RegistryExecutor adapts a HandlerRegistry to the JobExecutor interface.
// This allows gradual migration: existing code uses JobExecutor,
// new handlers register with the registry.
type RegistryExecutor struct {
	registry *HandlerRegistry
	fallback JobExecutor // Optional: for unregistered job types during migration
}

// NewRegistryExecutor creates an executor backed by a handler registry.
func NewRegistryExecutor(registry *HandlerRegistry, fallback JobExecutor) *RegistryExecutor {
	return &RegistryExecutor{
		registry: registry,
		fallback: fallback,
	}
}

// 「[Fable 5.1] HandlerGrace is how long after a job's creation its handler may still be」
// 「[Fable 5.1] absent and the job put back: plugins register their handlers after the node」
// 「[Fable 5.1] starts taking jobs. Past it, a job with no handler fails.」
const HandlerGrace = time.Hour

// ErrHandlerNotRegistered is returned when no handler exists for a job's handler name.
// The worker uses this to re-queue the job instead of permanently failing it,
// since the handler may not be registered yet (e.g. plugins still loading at boot).
var ErrHandlerNotRegistered = errors.New("handler not registered")

// Execute implements JobExecutor by dispatching to registered handlers.
func (e *RegistryExecutor) Execute(ctx context.Context, job *Job) error {
	if job.HandlerName == "" {
		return errors.New("job missing handler_name")
	}

	handler := e.registry.Get(job.HandlerName)
	if handler != nil {
		return handler.Execute(ctx, job)
	}

	// Try fallback executor for unregistered handler names
	if e.fallback != nil {
		return e.fallback.Execute(ctx, job)
	}

	return errors.Wrapf(ErrHandlerNotRegistered, "%s", job.HandlerName)
}
