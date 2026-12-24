package config

import "time"

// What a decorator over a Backend forwards so the Store treats the wrapped
// source exactly as it would the bare one. Every interface here behaves the
// same absent as delegated to nothing, which is why Filtered and Constrained
// implement them all rather than varying their type on each. go/config#14.

func innerSourceKind(inner Backend) SourceKind {
	if d, ok := inner.(SourceKindDeclarer); ok {
		return d.SourceKind()
	}

	return SourceFile
}

func innerPollInterval(inner Backend) time.Duration {
	if h, ok := inner.(PollIntervalHinter); ok {
		return h.PollInterval()
	}

	return 0
}

func forwardWatchErrorHandler(inner Backend, fn func(error)) {
	if r, ok := inner.(WatchErrorReporter); ok {
		r.SetWatchErrorHandler(fn)
	}
}

func innerWatchPath(inner Backend) (string, bool) {
	if p, ok := inner.(WatchPathReporter); ok {
		return p.WatchPath()
	}

	return "", false
}

func innerPinOnly(inner Backend) bool {
	p, ok := inner.(pinOnlyBackend)

	return ok && p.pinOnlyLayers()
}

func innerHasConstraint(inner Backend) bool {
	c, ok := inner.(sourceConstraint)

	return ok && c.hasConstraint()
}

func innerConstrain(inner Backend, layers []Layer, r *ValidationResult) {
	if c, ok := inner.(sourceConstraint); ok {
		c.constrain(layers, r)
	}
}

func innerNestedStore(inner Backend) *store {
	if h, ok := inner.(storeHolder); ok {
		return h.nestedStore()
	}

	return nil
}

// sourceLister is a nested store, or a decorator over one, naming the sources
// inside it. Unexported for the reason [sensitiveWithholder] is.
type sourceLister interface {
	innerSources() []Source
}

func innerSources(inner Backend) []Source {
	if l, ok := inner.(sourceLister); ok {
		return l.innerSources()
	}

	return nil
}

func innerWithheldSensitive(inner Backend) []string {
	if w, ok := inner.(sensitiveWithholder); ok {
		return w.withheldSensitive()
	}

	return nil
}

// innerSensitiveLayer reports whether one layer of a backend is sensitive. A
// backend that cannot tell its layers apart answers for all of them.
func innerSensitiveLayer(inner Backend, source Source) bool {
	if l, ok := inner.(layerSensitivity); ok {
		return l.sensitiveLayer(source)
	}

	return inner.Capabilities().Sensitive
}

// pathRefuser is a backend that some keys may not be written to, so routing
// passes over it for them. Unexported for the reason [sensitiveWithholder] is.
type pathRefuser interface {
	refusesPath(path string, value any) bool

	// takesKey reports whether a key is this backend's to hold, given the leaf
	// at or beneath it that a write would set.
	takesKey(key, leaf []string) bool
}

func innerRefusesPath(inner Backend, path string, value any) bool {
	r, ok := inner.(pathRefuser)

	return ok && r.refusesPath(path, value)
}

func innerTakesKey(inner Backend, key, leaf []string) bool {
	r, ok := inner.(pathRefuser)

	return !ok || r.takesKey(key, leaf)
}

func forwardKeyCase(inner Backend, caseSensitive bool) error {
	if b, ok := inner.(KeyCaseBinder); ok {
		return b.BindKeyCase(caseSensitive)
	}

	return nil
}
