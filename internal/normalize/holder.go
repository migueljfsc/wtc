package normalize

import (
	"sync"
	"sync/atomic"
)

// EngineHolder holds the rules in use, so that they can change without a restart. Every
// ingest path (webhook handlers + poller) holds the same one, so an edit re-routes all of
// them at once.
type EngineHolder struct {
	mu sync.RWMutex
	e  *Engine
}

func NewEngineHolder(e *Engine) *EngineHolder { return &EngineHolder{e: e} }

// Use calls fn with the current engine, which stays the current one until fn returns.
// Ingest applies the rules and stores the event in one go.
func (h *EngineHolder) Use(fn func(*Engine) error) error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return fn(h.e)
}

// Load returns the current engine.
func (h *EngineHolder) Load() *Engine {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.e
}

// Swap installs a newly-built engine as the current one, once every Use of the last one
// has returned: whatever comes from the old rules is stored by then.
func (h *EngineHolder) Swap(e *Engine) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.e = e
}

// TagResolverHolder is the tag→sha resolver equivalent of EngineHolder.
type TagResolverHolder struct {
	p atomic.Pointer[TagResolver]
}

func NewTagResolverHolder(t *TagResolver) *TagResolverHolder {
	h := &TagResolverHolder{}
	h.p.Store(t)
	return h
}

// Load returns the current resolver (passed to query.Where per request).
func (h *TagResolverHolder) Load() *TagResolver { return h.p.Load() }

// Swap installs a newly-built resolver.
func (h *TagResolverHolder) Swap(t *TagResolver) { h.p.Store(t) }
