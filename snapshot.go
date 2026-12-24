package config

import (
	"slices"
)

// Snapshot is an immutable, fully-resolved view of configuration at a point in
// time: the layers that contributed, the values they merge to, and which layer
// supplied each key.
//
// Immutability is the point. A caller holding a snapshot sees a coherent
// configuration for its whole lifetime, so a sequence of related reads cannot
// straddle a reload and observe a mixture of old and new state. Nothing
// mutates a Snapshot after construction; a reload produces a new one.
type Snapshot struct {
	ref *snapshotRef
}

// snapshotRef keeps fmt away from the state, as print.go explains.
type snapshotRef struct{ *snapshotState }

// state is never nil: a nil or zero snapshot reads as empty configuration.
func (s *Snapshot) state() *snapshotState {
	if s == nil || s.ref == nil {
		return &snapshotState{}
	}

	return s.ref.snapshotState
}

type snapshotState struct {
	layers  []Layer
	values  map[string]any
	origin  map[string]Source
	version uint64
	keys    keyCase

	// guard is what the leak guard knew when this snapshot was published, so a
	// store composed over this one can ask without taking its lock.
	guard leakGuard

	// loaded is what each backend contributed, for judging one source by its own
	// rules. Only a published snapshot has it.
	loaded []backendLayers
}

// newSnapshot folds layers into an immutable snapshot.
//
// The layers are cloned on the way in: a snapshot whose contents can be
// changed through a reference the caller kept is not immutable.
func newSnapshot(version uint64, layers []Layer, keys keyCase) *Snapshot {
	owned := make([]Layer, 0, len(layers))

	for _, l := range layers {
		// Cloned, not re-normalised: layers are normalised where they enter the
		// Store, so their keys already match the paths a lookup uses. A snapshot
		// whose contents can be changed through a reference the caller kept is
		// not immutable, which is what the copy is for.
		owned = append(owned, Layer{Source: l.Source, Values: cloneMap(l.Values)})
	}

	values, origin := mergeLayers(owned)

	return &Snapshot{ref: &snapshotRef{&snapshotState{
		layers:  owned,
		values:  values,
		origin:  origin,
		version: version,
		keys:    keys,
	}}}
}

// CaseSensitiveKeys reports whether this snapshot compares keys exactly, as
// built by a Store with [WithCaseSensitiveKeys], rather than folded.
func (s *Snapshot) CaseSensitiveKeys() bool { return s.keyCase().exact() }

// keyCase tolerates a nil snapshot, which reads as folded like every other
// empty configuration.
func (s *Snapshot) keyCase() keyCase {
	if s == nil {
		return keysFolded
	}

	return s.state().keys
}

// Version is a monotonically increasing counter, incremented for every
// snapshot the Store emits. It lets a caller tell whether the configuration it
// is looking at has moved on.
func (s *Snapshot) Version() uint64 {
	if s == nil {
		return 0
	}

	return s.state().version
}

// Get returns the effective value at a dotted path.
func (s *Snapshot) Get(path string) (any, bool) {
	if s == nil {
		return nil, false
	}

	segs := s.state().keys.split(path)
	if len(segs) == 0 {
		return nil, false
	}

	found, ok := lookup(s.state().values, segs)
	if !ok {
		return nil, false
	}

	// A composite is copied on the way out. Returning the snapshot's own map
	// would hand the caller a live reference into published state: mutating what
	// `Get("server")` returned would change what every other reader sees, and
	// inject keys that were never in any source. It is also a data race, and one
	// the race detector cannot see, because the mutation happens in consumer
	// code that the Store never observes.
	//
	// Scalars — the overwhelming majority of reads — cost nothing here.
	return cloneValues(found), true
}

// Has reports whether a path resolves to a value.
//
// A key whose value is an empty map or empty sequence is present: emptiness is
// a value, not an absence, and code may require a parent to exist while it
// holds nothing.
func (s *Snapshot) Has(path string) bool {
	if s == nil {
		return false
	}

	segs := s.state().keys.split(path)
	if len(segs) == 0 {
		return false
	}

	// Deliberately not Get: presence is a question about the tree's shape, and
	// answering it through Get would deep-copy a subtree only to discard it.
	// This is the module's hottest predicate — IsSet, Sub and the per-field
	// probe behind UnmarshalSection all land here — so the copy is worth
	// avoiding rather than inheriting.
	_, ok := lookup(s.state().values, segs)

	return ok
}

// Origin returns the layer that supplied the effective value at a path.
//
// This is the question no merge-eager configuration library can answer, and
// the reason provenance is recorded during the fold rather than reconstructed
// afterwards.
//
// Provenance is defined for leaves — scalars, and containers that are empty.
// A populated subtree is assembled from however many layers contributed to it,
// so naming one source for it would be dishonest; Origin reports not-found and
// [Snapshot.DefinedIn] answers what the caller actually wants to know.
func (s *Snapshot) Origin(path string) (Source, bool) {
	if s == nil {
		return Source{}, false
	}

	// The recorded provenance can't tell "a.b" from b under a, so it answers only
	// for a key that can't be read by its path.
	value, held := lookup(s.state().values, s.state().keys.split(path))
	if !held {
		src, ok := s.state().origin[s.state().keys.path(path)]

		return src, ok
	}

	if m, isMap := asStringMap(value); isMap && len(m) > 0 {
		return Source{}, false
	}

	defined := s.DefinedIn(path)
	if len(defined) == 0 {
		return Source{}, false
	}

	return defined[len(defined)-1], true
}

// DefinedIn returns every layer that defines a path, in precedence order —
// lowest first, so the last entry is the one in effect.
//
// "Which file do I edit?" and "why is my edit not taking effect?" are the same
// question asked from two directions, and both need the full list rather than
// just the winner.
func (s *Snapshot) DefinedIn(path string) []Source {
	if s == nil {
		return nil
	}

	segs := s.state().keys.split(path)
	if len(segs) == 0 {
		return nil
	}

	var found []Source

	for _, layer := range s.state().layers {
		if _, ok := lookup(layer.Values, segs); ok {
			found = append(found, layer.Source)
		}
	}

	return found
}

// Shadowed returns what [Snapshot.DefinedIn] returns.
//
// Deprecated: use DefinedIn. The list includes the winning layer, which the name
// did not say (spec 0014).
func (s *Snapshot) Shadowed(path string) []Source { return s.DefinedIn(path) }

// Layers returns the contributing layers in precedence order, lowest first.
// The slice is a copy; the layers' values are not exposed for mutation.
func (s *Snapshot) Layers() []Layer {
	if s == nil {
		return nil
	}

	out := make([]Layer, 0, len(s.state().layers))

	for _, l := range s.state().layers {
		out = append(out, Layer{Source: l.Source, Values: cloneMap(l.Values)})
	}

	return out
}

// Values returns the merged configuration as a map. The result is a copy, so
// mutating it cannot affect the snapshot.
func (s *Snapshot) Values() map[string]any {
	if s == nil {
		return map[string]any{}
	}

	return cloneMap(s.state().values)
}

// Keys returns every leaf path in the snapshot, sorted.
//
// Keys whose value is an empty container are included. Excluding them would
// make enumeration disagree with the getters, which is the class of
// inconsistency this design exists to remove.
func (s *Snapshot) Keys() []string {
	if s == nil {
		return nil
	}

	keys := make([]string, 0, len(s.state().origin))
	for k := range s.state().origin {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	return keys
}

// lookup walks a value tree by path segments.
func lookup(values map[string]any, segs []string) (any, bool) {
	var current any = values

	for _, seg := range segs {
		m, ok := asStringMap(current)
		if !ok {
			return nil, false
		}

		current, ok = m[seg]
		if !ok {
			return nil, false
		}
	}

	return current, true
}
