package config

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// FilterOption narrows what a filtered backend contributes. See [Filtered].
//
// A function type over an unexported struct rather than an interface: the set
// of rules is closed by this package, and an option a third party defined could
// not be reasoned about by the sensitive-key handling in [Filtered].
type FilterOption func(*filterRules)

// Allow restricts a backend to the keys matching at least one pattern.
//
// With no Allow, every key is permitted unless a [Deny] excludes it. Several
// Allow options, or several patterns in one, union.
func Allow(patterns ...string) FilterOption {
	return func(r *filterRules) { r.allow = append(r.allow, patterns...) }
}

// Deny excludes the keys matching any pattern, and beats [Allow]. Patterns
// match keys in any case.
//
// A caller who has written both has expressed a narrowing intention twice, so
// resolving the overlap the other way would let an Allow re-expose something
// explicitly denied.
func Deny(patterns ...string) FilterOption {
	return func(r *filterRules) { r.deny = append(r.deny, patterns...) }
}

// filterRules is a resolved set of allow and deny patterns.
type filterRules struct {
	allow []string
	deny  []string
}

// empty reports whether the rules would permit everything, so [Filtered] can
// return the backend untouched rather than wrapping it in a no-op.
func (r filterRules) empty() bool { return len(r.allow) == 0 && len(r.deny) == 0 }

// permits reports whether a path survives the rules.
func (r filterRules) permits(segs []string, keys keyCase) bool {
	if segs == nil {
		return false
	}

	if r.denies(segs, keys) {
		return false
	}

	if len(r.allow) == 0 {
		return true
	}

	for _, pattern := range r.allow {
		if matchPattern(pattern, segs, keys) {
			return true
		}
	}

	return false
}

func (r filterRules) denies(segs []string, keys keyCase) bool {
	return slices.ContainsFunc(r.deny, func(pattern string) bool { return matchPattern(pattern, segs, keys) })
}

// matchPattern reports whether a dotted-path pattern matches a split path.
//
// Two wildcards, and the difference between them is the segment boundary:
//
//	db.*   one segment  — db.host, not db.primary.host
//	db.**  any depth    — both
//
// Deliberately not regular expressions. A regexp invites patterns that cross
// segment boundaries in ways that are hard to reason about against a tree, and
// a mistake in one silently widens the filter rather than narrowing it — the
// wrong direction when what it is holding back is a secret.
//
// "**" is terminal: it consumes the rest of the path, so it is only meaningful
// as the last segment. [ValidatePattern] refuses one anywhere else.
//
// In a folded Store both sides are folded: [Filtered] sees the backend's raw
// keys, and the Store folds them afterwards, so a pattern must match every
// spelling of its key.
func matchPattern(pattern string, segs []string, keys keyCase) bool {
	parts := strings.Split(pattern, ".")

	for i, part := range parts {
		if part == "**" {
			// Matches one or more remaining segments, never zero: db.** is
			// "everything under db", and db itself is not under db.
			return len(segs) > i
		}

		if i >= len(segs) {
			return false
		}

		if part != "*" && keys.key(part) != keys.key(segs[i]) {
			return false
		}
	}

	return len(parts) == len(segs)
}

// Filtered bounds which keys a backend contributes, and therefore which it can
// be written to.
//
// A decorator rather than a feature of any one backend, so the same rules apply
// to a secrets manager, a parameter store, a file or a nested store:
//
//	config.WithBackend(config.Filtered(vault, config.Allow("db.**")))
//
// A denied key is simply absent — reads fall through to whatever lower layer
// defines it, and a write routes past this backend to the next writable layer,
// because a backend that defines nothing for a key is correctly skipped by
// routing. Neither needs a special case.
//
// Filtering happens after the backend has fetched and parsed, so it is a
// visibility bound and not a fetch optimisation: a denied key is still read
// from the remote system, still crosses the network, and still sits in memory
// briefly. It is not a security control against the backend itself.
//
// With no options the backend is returned unchanged, so the zero configuration
// costs nothing.
func Filtered(b Backend, opts ...FilterOption) Backend {
	var rules filterRules
	for _, opt := range opts {
		opt(&rules)
	}

	if rules.empty() {
		return b
	}

	f := &filtered{&filteredRef{&filteredState{inner: b, rules: rules}}}

	// The returned value must implement exactly the optional interfaces the
	// inner backend does — the capability-honesty rule the filesystem adapters
	// established. Writable and watchable are the two that change how the Store
	// behaves, so they are the two the type must vary on.
	//
	// SourceKindDeclarer and PollIntervalHinter are implemented unconditionally
	// instead, because their absent-behaviour and their delegate-to-nothing
	// behaviour coincide: an undeclared kind defaults to SourceFile either way,
	// and a zero poll hint is ignored either way. Varying on those too would
	// mean sixteen types to say nothing extra.
	var isWritable, isWatchable bool

	f.write, isWritable = b.(WritableBackend)
	f.watch, isWatchable = b.(WatchableBackend)

	switch {
	case isWritable && isWatchable:
		return &filteredWritableWatchable{filteredWritable{f}}
	case isWritable:
		return &filteredWritable{f}
	case isWatchable:
		return &filteredWatchable{f}
	default:
		return f
	}
}

// filtered is the read half of a filtered backend.
type filtered struct{ *filteredRef }

type filteredRef struct{ *filteredState }

type filteredState struct {
	inner Backend
	// write and watch are inner again, nil where it isn't one.
	write WritableBackend
	watch WatchableBackend
	rules filterRules

	// withheld records the sensitive paths this filter removed at the last
	// Load. It exists for the leak guard: a denied key is invisible to the
	// store, so without this a write of that key would route into a plain layer
	// beneath and NOT be refused — the filter would silently re-open the hole
	// ErrSensitiveLeak exists to close.
	//
	// Recorded from real data rather than derived from the rules, so it names
	// only paths the backend genuinely holds. Asking the rules instead would
	// refuse writes to a key nothing owns.
	mu       sync.RWMutex
	withheld []string
	// hidden records every path removed at the last Load, by the layer it came
	// from. Unlike withheld it isn't limited to sensitive layers.
	hidden map[Source][]string

	binding keyCaseBinding
}

// ID and Capabilities are forwarded unchanged, and both matter.
//
// The write path finds a backend by matching a layer's Source.Name against
// ID(), so a decorator that renamed itself would contribute layers no write
// could be routed back to. And the Store reads Capabilities().Sensitive
// directly to build the leak guard's source set, so a decorator returning a
// zero Capabilities would strip the sensitive flag from a secrets backend and
// disarm the guard for every key it owns.
func (f *filtered) ID() string { return f.inner.ID() }

func (f *filtered) Capabilities() Capabilities { return f.inner.Capabilities() }

// SourceKind delegates when the inner backend declares one, and otherwise
// reports the same default the Store would have applied itself.
func (f *filtered) SourceKind() SourceKind { return innerSourceKind(f.inner) }

// PollInterval delegates when the inner backend hints, and otherwise returns
// zero, which the Store reads as "no hint".
func (f *filtered) PollInterval() time.Duration { return innerPollInterval(f.inner) }

// SetWatchErrorHandler forwards, so a filtered file backend's degraded watch is
// still reported.
func (f *filtered) SetWatchErrorHandler(fn func(error)) { forwardWatchErrorHandler(f.inner, fn) }

// WatchPath forwards, so an injected watcher still watches a filtered file.
func (f *filtered) WatchPath() (string, bool) { return innerWatchPath(f.inner) }

// pinOnlyLayers forwards, or a filter would make a promotable nested store
// routable and let an ordinary write rewrite the shared configuration.
func (f *filtered) pinOnlyLayers() bool { return innerPinOnly(f.inner) }

func (f *filtered) sensitiveLayer(s Source) bool { return innerSensitiveLayer(f.inner, s) }

func (f *filtered) hasConstraint() bool { return innerHasConstraint(f.inner) }

func (f *filtered) nestedStore() *store { return innerNestedStore(f.inner) }

func (f *filtered) innerSources() []Source { return innerSources(f.inner) }

// BindKeyCase forwards, then records the mode its patterns match in.
func (f *filtered) BindKeyCase(caseSensitive bool) error {
	if err := forwardKeyCase(f.inner, caseSensitive); err != nil {
		return err
	}

	return f.binding.bind(caseSensitive)
}

// constrain forwards, so a constraint the filter wraps still judges what its
// source supplied. It sees the filtered layers: a key the filter hid was never
// supplied.
func (f *filtered) constrain(layers []Layer, r *ValidationResult) { innerConstrain(f.inner, layers, r) }

func (f *filtered) Load(ctx context.Context, below []Layer) ([]Layer, error) {
	if err := validatePatterns(f.rules.allow, f.rules.deny); err != nil {
		return nil, err
	}

	layers, err := f.inner.Load(ctx, below)
	if err != nil {
		return nil, err
	}

	keys := f.binding.keys()

	// filterValues stringifies non-string keys as it walks, so a collision
	// between them would be decided here, silently, before the Store could
	// refuse it.
	if _, _, err := normalised(layers, keys); err != nil {
		return nil, err
	}

	out, hidden := f.filterLayers(layers)

	var withheld []string

	for source, paths := range hidden {
		if innerSensitiveLayer(f.inner, source) {
			withheld = append(withheld, paths...)
		}
	}

	f.mu.Lock()
	f.withheld, f.hidden = withheld, hidden
	f.mu.Unlock()

	return out, nil
}

// filterLayers applies the rules to each layer, and lists the paths that
// removed from each.
func (f *filtered) filterLayers(layers []Layer) ([]Layer, map[Source][]string) {
	var out []Layer

	hidden := map[Source][]string{}
	keys := f.binding.keys()

	for _, layer := range layers {
		kept, removed := filterValues(layer.Values, f.rules, nil, keys)

		hidden[layer.Source] = append(hidden[layer.Source], removed...)

		// A layer filtered down to nothing is dropped rather than contributed
		// empty: an empty layer still occupies a place in the precedence order
		// and shows up in provenance as a source that defines nothing, which is
		// noise the caller did not ask for.
		if len(kept) == 0 {
			continue
		}

		out = append(out, Layer{Source: layer.Source, Values: kept})
	}

	return out, hidden
}

// hidesUnder reports whether this filter is hiding anything beneath a path of
// the layer an edit is for.
func (f *filtered) hidesUnder(target Source, path string) bool {
	section := f.binding.keys().path(path) + "."

	f.mu.RLock()
	defer f.mu.RUnlock()

	for source, paths := range f.hidden {
		if source.Name != target.Name || source.Document != target.Document {
			continue
		}

		if slices.ContainsFunc(paths, func(p string) bool { return strings.HasPrefix(p, section) }) {
			return true
		}
	}

	return false
}

// refusesPath reports whether a Set would give this source a key the filter denies.
func (f *filtered) refusesPath(path string, value any) bool {
	if innerRefusesPath(f.inner, path, value) {
		return true
	}

	keys := f.binding.keys()

	leaves := writtenLeaves(keys, path, value)
	if len(leaves) == 0 {
		leaves = []string{path}
	}

	return slices.ContainsFunc(leaves, func(leaf string) bool {
		return !f.rules.permits(keys.split(leaf), keys)
	})
}

func (f *filtered) takesKey(key, leaf []string) bool {
	keys := f.binding.keys()

	return f.rules.permits(key, keys) && !f.rules.denies(leaf, keys) && innerTakesKey(f.inner, key, leaf)
}

// withheldSensitive reports the sensitive paths this filter is hiding,
// together with any a filter beneath it hid. Only this filter's own would
// leave a secret hidden lower down writable into a plain layer.
func (f *filtered) withheldSensitive() []string {
	f.mu.RLock()
	own := f.withheld
	f.mu.RUnlock()

	return append(innerWithheldSensitive(f.inner), own...)
}

// filterValues walks a value tree, keeping permitted leaves and reporting the
// paths it removed. Parent maps left empty are dropped, so a filtered subtree
// does not linger as an empty map that reads as "defined, but with nothing in
// it".
func filterValues(values map[string]any, rules filterRules, prefix []string, keys keyCase) (map[string]any, []string) {
	if len(values) == 0 {
		return nil, nil
	}

	kept := make(map[string]any, len(values))

	var removed []string

	for key, value := range values {
		path := append(append([]string{}, prefix...), key)

		if nested, isMap := asStringMap(value); isMap && len(nested) > 0 {
			sub, subRemoved := filterValues(nested, rules, path, keys)
			removed = append(removed, subRemoved...)

			if len(sub) > 0 {
				kept[key] = sub
			}

			continue
		}

		if !rules.permits(path, keys) {
			removed = append(removed, keys.key(strings.Join(path, ".")))

			continue
		}

		kept[key] = value
	}

	if len(kept) == 0 {
		return nil, removed
	}

	return kept, removed
}

// The optional-interface combinations. Each embeds the read half by POINTER —
// filtered carries a mutex, so embedding it by value would copy a lock — and
// forwards the one capability it adds, so behaviour cannot drift between them.

type filteredWritable struct {
	*filtered
}

// Prepare refuses a Set to a denied key, for a caller that did not come through
// this package's routing, and any edit that would delete keys the caller can't
// see. The message leaves those keys out, because the filter exists to hide them.
func (f *filteredWritable) Prepare(ctx context.Context, edits []Edit) (Pending, error) {
	for _, e := range edits {
		if !e.Remove && f.refusesPath(e.Path, e.Value) {
			return nil, fmt.Errorf("%w: %q is denied by the filter on source %q", ErrInvalidTarget, e.Path, f.ID())
		}

		if f.hidesUnder(e.Target, e.Path) {
			return nil, fmt.Errorf("%w: the filter on source %q hides keys under %q, so it can't be "+
				"replaced or removed as a whole; change its visible keys one by one",
				ErrInvalidTarget, f.ID(), e.Path)
		}
	}

	staged, err := f.write.Prepare(ctx, edits)
	if err != nil {
		return nil, err
	}

	return &filteredPending{&filteredPendingRef{&filteredPendingState{Pending: staged, filter: f.filtered}}}, nil
}

// filteredPending is a staged write whose layers go through the filter, as they
// do on a load.
type filteredPending struct{ *filteredPendingRef }

type filteredPendingRef struct{ *filteredPendingState }

type filteredPendingState struct {
	Pending

	filter *filtered
}

func (p *filteredPending) Layers() []Layer {
	out, _ := p.filter.filterLayers(p.Pending.Layers())

	return out
}

type filteredWatchable struct {
	*filtered
}

func (f *filteredWatchable) Watch(ctx context.Context, interval time.Duration, onChange func()) (func(), error) {
	return f.watch.Watch(ctx, interval, onChange)
}

type filteredWritableWatchable struct {
	filteredWritable
}

func (f *filteredWritableWatchable) Watch(ctx context.Context, interval time.Duration, onChange func()) (func(), error) {
	return f.watch.Watch(ctx, interval, onChange)
}
