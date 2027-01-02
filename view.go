package config

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/cast"
)

// View is a typed read surface over one snapshot.
//
// A View performs no I/O. It resolves values from the snapshot it was built
// with, so what it returns cannot change underneath a caller — a sequence of
// reads through one View is coherent even if the Store publishes a new
// snapshot midway.
//
// Views are cheap: taking one is a pointer copy, not a load.
type View struct {
	snap *Snapshot
	// prefix scopes a derived view to a subtree. Every path is qualified with
	// it before resolution, so a scoped view stays live against the snapshot
	// rather than holding a detached copy of the subtree.
	prefix string
}

// NewView returns a typed view over a snapshot.
func NewView(snap *Snapshot) *View {
	return &View{snap: snap}
}

// View returns a typed read surface over the Store's current snapshot.
func (s *Store) View() *View {
	return s.state().View()
}

func (s *store) View() *View {
	return NewView(s.Snapshot())
}

// With runs fn against a view pinned to one snapshot.
//
// Individual reads are always coherent, but a sequence of them can straddle a
// reload — read the host from one snapshot and the port from the next, and you
// connect to the new host on the old port. With closes that window for a block
// of related reads.
//
// It is scoped to a closure rather than handed out as a handle because a handle
// can be kept indefinitely: it would pin parsed configuration in memory and
// serve values that quietly grew arbitrarily old.
func (s *Store) With(fn func(*View) error) error {
	return s.state().With(fn)
}

func (s *store) With(fn func(*View) error) error {
	return fn(s.View())
}

// Snapshot returns the snapshot this view reads from.
func (v *View) Snapshot() *Snapshot { return v.pinned() }

// CaseSensitiveKeys reports whether this view compares keys exactly. See
// [KeyCaseReporter].
func (v *View) CaseSensitiveKeys() bool { return v.pinned().CaseSensitiveKeys() }

func (v *View) keys() keyCase { return v.pinned().keyCase() }

// qualify prepends the view's prefix to a path.
func (v *View) qualify(path string) string {
	if v == nil {
		return path
	}

	return joinPath(v.prefix, path)
}

// Sub returns a view scoped to a subtree.
//
// The result stays live against the same snapshot rather than holding a
// detached copy: every read is resolved through the full path, so a scoped
// view cannot serve values that the rest of the configuration has moved past.
// Returns nil when the key is absent, so `if sub != nil` guards behave.
func (v *View) Sub(key string) *View {
	full := v.qualify(key)
	if !v.pinned().Has(full) {
		return nil
	}

	return &View{snap: v.pinned(), prefix: v.keys().path(full)}
}

// Get returns the raw value at a path.
func (v *View) Get(path string) any {
	got, _ := v.pinned().Get(v.qualify(path))

	return got
}

// Has reports whether a path is present.
//
// A key whose value is an empty container is present: emptiness is a value.
func (v *View) Has(path string) bool { return v.pinned().Has(v.qualify(path)) }

// IsSet is an alias for Has.
//
// The incumbent distinguished "present in a file" from "present anywhere",
// because its file layer and its environment layer were different kinds of
// thing. Here every source is a layer, so there is one honest answer and two
// names for it, kept for familiarity.
func (v *View) IsSet(path string) bool { return v.Has(path) }

// SectionExists reports whether a path holds a mapping.
//
// An empty path asks about the view's own root, which is a mapping whenever
// there is any configuration at all — that is what lets a caller check a
// scoped view without special-casing the top level.
func (v *View) SectionExists(path string) bool {
	if v == nil || v.snap == nil {
		return false
	}

	if v.qualify(path) == "" {
		return len(v.pinned().state().values) > 0
	}

	got, ok := v.pinned().Get(v.qualify(path))
	if !ok {
		return false
	}

	_, isMap := asStringMap(got)

	return isMap
}

// Origin reports which layer supplied the effective value at a path.
func (v *View) Origin(path string) (Source, bool) { return v.pinned().Origin(v.qualify(path)) }

// DefinedIn lists every layer defining a path, lowest precedence first.
func (v *View) DefinedIn(path string) []Source { return v.pinned().DefinedIn(v.qualify(path)) }

// Shadowed returns what [View.DefinedIn] returns.
//
// Deprecated: use DefinedIn. The list includes the winning layer, which the name
// did not say (spec 0014).
func (v *View) Shadowed(path string) []Source { return v.DefinedIn(path) }

// Explain describes where a value came from and what else defines it.
//
// This is the question every configuration debugging session starts with, and
// the one a merge-eager library cannot answer at all.
func (v *View) Explain(path string) string {
	full := v.qualify(path)

	value, ok := v.pinned().Get(full)
	if !ok {
		return fmt.Sprintf("%s is not set", full)
	}

	src, hasOrigin := v.pinned().Origin(full)
	if !hasOrigin {
		return fmt.Sprintf("%s is a subtree assembled from %s",
			full, joinSources(v.pinned().DefinedIn(full)))
	}

	out := fmt.Sprintf("%s = %v (from %s)", full, value, src)

	if all := v.pinned().DefinedIn(full); len(all) > 1 {
		out += fmt.Sprintf("; also defined in %s", joinSources(all[:len(all)-1]))
	}

	return out
}

func joinSources(sources []Source) string {
	parts := make([]string, 0, len(sources))
	for _, s := range sources {
		parts = append(parts, s.String())
	}

	return strings.Join(parts, ", ")
}

// Typed accessors. Each coerces the underlying value, returning the zero value
// when the path is absent or cannot be converted.

// GetString returns a path as a string.
func (v *View) GetString(path string) string { return cast.ToString(v.Get(path)) }

// GetBool returns a path as a bool.
func (v *View) GetBool(path string) bool { return cast.ToBool(v.Get(path)) }

// GetInt returns a path as an int.
func (v *View) GetInt(path string) int { return cast.ToInt(v.Get(path)) }

// GetFloat returns a path as a float64.
func (v *View) GetFloat(path string) float64 { return cast.ToFloat64(v.Get(path)) }

// GetDuration returns a path as a duration.
func (v *View) GetDuration(path string) time.Duration { return cast.ToDuration(v.Get(path)) }

// GetTime returns a path as a time.
func (v *View) GetTime(path string) time.Time { return cast.ToTime(v.Get(path)) }

// GetStringSlice returns a path as a string slice.
func (v *View) GetStringSlice(path string) []string { return cast.ToStringSlice(v.Get(path)) }

// Keys returns every leaf path visible through this view, sorted.
func (v *View) Keys() []string {
	all := v.pinned().Keys()
	if v.prefix == "" {
		return all
	}

	prefix := v.prefix + "."

	var out []string

	for _, k := range all {
		if strings.HasPrefix(k, prefix) {
			out = append(out, strings.TrimPrefix(k, prefix))
		}
	}

	return out
}

// Unmarshal decodes the whole view into a struct.
func (v *View) Unmarshal(target any) error {
	return decodeInto(v.valuesForPrefix(), target, v.keys())
}

// UnmarshalKey decodes a subtree into a struct.
//
// Decoding is a single operation against one snapshot, so a struct populated
// this way is internally consistent by construction — it cannot contain some
// fields from before a reload and some from after.
func (v *View) UnmarshalKey(path string, target any) error {
	// An empty key is the scope the view already describes, which is what a
	// prefix-less binding means. Resolving it as a path found nothing and
	// returned without decoding, so such a binding reported its section present
	// and handed back an untouched target — while Unmarshal on the same view
	// decoded it correctly.
	if strings.TrimSpace(path) == "" {
		return v.Unmarshal(target)
	}

	got, ok := v.pinned().Get(v.qualify(path))
	if !ok {
		return nil
	}

	return decodeInto(got, target, v.keys())
}

func (v *View) valuesForPrefix() any {
	if v.prefix == "" {
		return v.pinned().Values()
	}

	got, _ := v.pinned().Get(v.prefix)

	return got
}

// decodeInto runs the struct decoder with the conversions configuration
// realistically needs: durations and times written as strings, and comma
// separated values arriving as one string.
func decodeInto(input, target any, keys keyCase) error {
	t := reflect.TypeOf(target)
	if t == nil {
		return fmt.Errorf("%w: nil target", ErrInvalidTarget)
	}

	if t.Kind() != reflect.Pointer {
		return fmt.Errorf("%w: target must be a pointer, got %s", ErrInvalidTarget, t)
	}

	if reflect.ValueOf(target).IsNil() {
		return fmt.Errorf("%w: result must be addressable — target pointer is nil", ErrInvalidTarget)
	}

	decoder, err := newDecoder(target, keys)
	if err != nil {
		return fmt.Errorf("config: building decoder: %w", err)
	}

	if err := decoder.Decode(input); err != nil {
		return fmt.Errorf("config: decoding: %w", err)
	}

	return nil
}

func newDecoder(target any, keys keyCase) (*mapstructure.Decoder, error) {
	return mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		Result:           target,
		WeaklyTypedInput: true,
		// structKeysHook has already applied the Store's rule. The default,
		// strings.EqualFold, equates keys the Store holds to be different.
		// Spec 0015 D6.
		MatchName: func(mapKey, fieldName string) bool { return mapKey == fieldName },
		// Configuration arrives as text, so the decoder is told how to read
		// the types a configuration file actually holds. The last hook is the
		// one that future-proofs this: any type implementing
		// encoding.TextUnmarshaler decodes itself, which is how Go models an
		// enum or a domain type — so a consumer's own types work without this
		// module having heard of them.
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			plainErrors(mapstructure.ComposeDecodeHookFunc(
				mapstructure.StringToTimeDurationHookFunc(),
				mapstructure.StringToSliceHookFunc(","),
				mapstructure.StringToNetIPAddrHookFunc(),
				mapstructure.StringToNetIPAddrPortHookFunc(),
				mapstructure.StringToNetIPPrefixHookFunc(),
				mapstructure.StringToIPHookFunc(),
				mapstructure.StringToIPNetHookFunc(),
				mapstructure.StringToURLHookFunc(),
				mapstructure.StringToTimeLocationHookFunc(),
			), always),
			// A caller's own type can have a message worth keeping.
			plainErrors(mapstructure.TextUnmarshallerHookFunc(), quotes),
			structKeysHook(keys),
		),
	})
}

// pinned returns the snapshot this view reads, tolerating a nil view.
//
// Every Snapshot method already guards a nil receiver, so a view over nothing
// reads as empty configuration. Reaching the field directly was the one step
// that did not, which made a derived view of a missing key — the documented way
// to ask for an optional section — crash instead of reading as absent.
func (v *View) pinned() *Snapshot {
	if v == nil {
		return nil
	}

	return v.snap
}
