package factstore

import (
	"context"
	"time"
)

// runContextKey is the private context.Context key under which a run's
// `context.*` values travel.
type runContextKey struct{}

// WithRunContext returns a copy of ctx carrying values as the run context:
// the map a tln program reads as `context.<key>`, and the one a FactStore
// reads (via [RunContext] / [ContextValue]) to scope its reads and writes —
// e.g. to the tenant the run is for. The map is copied, so the caller may
// reuse or mutate its own map afterwards. A nil or empty map still marks the
// ctx as carrying an (empty) run context, replacing any outer one.
func WithRunContext(ctx context.Context, values map[string]any) context.Context {
	cp := make(map[string]any, len(values))
	for k, v := range values {
		cp[k] = v
	}
	return context.WithValue(ctx, runContextKey{}, cp)
}

// RunContext returns the run context carried by ctx, or nil when none was
// set. The returned map is shared: callers must treat it as read-only.
func RunContext(ctx context.Context) map[string]any {
	if ctx == nil {
		return nil
	}
	m, _ := ctx.Value(runContextKey{}).(map[string]any)
	return m
}

// ContextValue returns one run-context value. ok is false when ctx carries
// no run context or the key is absent — a backend scoping by that key must
// then refuse the operation rather than fall back to a global scope.
func ContextValue(ctx context.Context, key string) (any, bool) {
	v, ok := RunContext(ctx)[key]
	return v, ok
}

// FreshnessContext is the context-aware form of [Freshness]: the same
// last-asserted time, but given the run's ctx so a backend that scopes by
// run context (e.g. a per-tenant store) can answer for the right scope. The
// enrich staleness check prefers it over Freshness when a store implements
// both.
type FreshnessContext interface {
	LastWrittenContext(ctx context.Context, recordID, attribute string) (time.Time, bool)
}
