package config

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gitlab.com/phpboyscout/go/errors"
)

var (
	// ErrNoSources is returned when a Store is built with nothing to read.
	ErrNoSources = errors.NewSentinel("config.no_sources", "config: no sources configured")

	// ErrInvalidConfig is returned when a candidate configuration fails schema
	// validation. The previous configuration, if any, is retained.
	ErrInvalidConfig = errors.NewSentinel("config.invalid_config", "config: configuration is not valid")
)

// Store is the sole owner of configuration I/O.
//
// Nothing else reads, writes or watches a configuration source. That single
// rule is what removes the need for coordination between components: there is
// no protocol between a reader and a writer because there is only one of each,
// and it is this.
//
// Access is serialised internally. Concurrent loads and writes cannot
// interleave, so a reader never observes a partially applied change, and two
// writers cannot both decide to write and then overwrite one another.
type Store struct {
	// ref is an atomic value because a zero Store is usable, so its first use
	// may come from two goroutines. It holds a *storeRef.
	ref atomic.Value
}

// storeRef keeps fmt away from the state, as print.go explains.
type storeRef struct{ *store }

// state returns the shared state, creating it for a zero Store.
func (s *Store) state() *store {
	if s == nil {
		return nil
	}

	if ref, ok := s.ref.Load().(*storeRef); ok {
		return ref.store
	}

	s.ref.CompareAndSwap(nil, &storeRef{&store{unadopted: map[string]bool{}}})

	ref, _ := s.ref.Load().(*storeRef)

	return ref.store
}

// store is a Store's state, and does its work.
type store struct {
	// mu serialises everything that mutates state: loading, and later,
	// applying changes. It is deliberately a plain mutex rather than a
	// read-write lock — reads do not take it at all, because they go through
	// the snapshot pointer instead.
	mu sync.Mutex

	// born orders stores by age, for [Store.holdNested].
	born uint64

	backends []Backend
	// requireFirst makes the first backend mandatory. A base file that has
	// gone missing is a broken installation; a missing overlay is normal.
	requireFirst bool

	// loaded records which backend produced which layers, in precedence
	// order. The snapshot alone cannot answer that: a backend's layers may be
	// named after something other than the backend itself, and a backend that
	// contributed nothing has no layer to be found by. Both matter — the first
	// for rebuilding after a write, the second for routing a new key at a file
	// that does not exist yet.
	loaded []backendLayers

	// unadopted names the backends whose last read differed from what is
	// published and was then rejected. See noteReread.
	unadopted map[string]bool

	// unannounced is the configuration observers last knew, while an outer
	// store's promotion has moved this one past it without telling them.
	unannounced *Snapshot

	// current is read without the lock. Readers load the pointer and work
	// against an immutable snapshot, so a reload swapping it cannot disturb a
	// read already in progress.
	current atomic.Pointer[Snapshot]
	version atomic.Uint64

	notifier notifier

	// schema, when set, is checked against every candidate before it is
	// published. A configuration that does not satisfy it never becomes live.
	schema Schema

	// validators are the contributions registered with WithSchemaAt, in
	// registration order. Fixed at construction — see WithSchemaAt.
	validators []mounted

	// keys is fixed at construction, so every layer, lookup and write in the
	// Store agrees on it. Spec 0015 D1.
	keys keyCase

	life lifecycle
}

// backendLayers pairs a backend with what it contributed.
type backendLayers struct {
	backend Backend
	layers  []Layer

	// spellings pairs with layers by index.
	spellings []keySpelling
}

// newBackendLayers normalises what a backend returned, refusing a layer whose
// keys collide.
func (s *store) newBackendLayers(backend Backend, layers []Layer) (backendLayers, error) {
	normalisedLayers, spellings, err := normalised(layers, s.keys)
	if err != nil {
		return backendLayers{}, err
	}

	return backendLayers{backend: backend, layers: normalisedLayers, spellings: spellings}, nil
}

// StoreOption configures a Store.
type StoreOption func(*Store)

// WithBackend appends a backend. Backends are read in the order they are
// added, and later ones take precedence.
func WithBackend(b Backend) StoreOption {
	return func(s *Store) {
		s.state().backends = append(s.state().backends, b)
	}
}

// WithFiles appends a file backend per path, in precedence order — the first
// is the base and the last wins.
func WithFiles(filesystem FS, paths ...string) StoreOption {
	return func(s *Store) {
		for _, p := range paths {
			s.state().backends = append(s.state().backends, NewFileBackend(filesystem, p))
		}
	}
}

// WithReaders appends in-memory sources, in precedence order.
//
// Compiled-in defaults belong here: they contribute a layer like any other, so
// they take part in precedence and provenance rather than being a special
// case that has to be remembered.
func WithReaders(sources ...NamedSource) StoreOption {
	return func(s *Store) {
		for _, src := range sources {
			s.state().backends = append(s.state().backends, NewReaderBackend(src.Name, src.Content))
		}
	}
}

// NamedSource is in-memory configuration with an identity for provenance.
type NamedSource struct {
	Name    string
	Content []byte
}

// WithEnv appends an environment backend reading variables under a prefix.
//
// Add it after the file sources: environment variables are expected to
// override what is on disk, and precedence follows the order backends are
// added.
func WithEnv(prefix string, opts ...EnvOption) StoreOption {
	return func(s *Store) {
		s.state().backends = append(s.state().backends, NewEnvBackend(prefix, opts...))
	}
}

// WithSchema validates every candidate configuration before it is published.
//
// Validation is fail-closed and applies to the resolved configuration rather
// than to any single layer, because a layer can be legitimately incomplete on
// its own — a base file may omit a key that an overlay supplies, and judging
// it alone would reject a perfectly valid setup.
//
// A reload that fails validation leaves the previous configuration in place:
// running on the last known good values is better than running on values the
// application has said it cannot use.
func WithSchema(schema Schema) StoreOption {
	return func(s *Store) {
		s.state().schema = schema
	}
}

// RequireFirstSource makes the first backend mandatory: if it is missing, the
// Store fails to load rather than starting up with a hole in its
// configuration.
func RequireFirstSource() StoreOption {
	return func(s *Store) {
		s.state().requireFirst = true
	}
}

// NewStore builds a Store and performs its first load.
//
// Construction and loading are deliberately not separable. A Store that exists
// but has not loaded is a state every caller would have to handle and most
// would forget to.
//
// A configuration that loads and parses but violates the schema is returned
// *alongside* ErrInvalidConfig rather than discarded. The usual
// `if err != nil { return }` still fails fast, so a service refuses to start on
// a bad config exactly as before. But a tool whose job is to repair
// configuration needs a Store to repair it through, and returning nil would
// make one missing key unfixable by the surface designed to fix it — see D15.
// Such a caller checks for ErrInvalidConfig specifically and proceeds:
//
//	s, err := config.NewStore(ctx, opts...)
//	if err != nil && !errors.Is(err, config.ErrInvalidConfig) {
//	    return err // genuinely unusable: no sources, unreadable, unparseable
//	}
//
// Every other failure — no sources, a source that cannot be read, one that
// cannot be parsed — still returns nil, because there is no configuration to
// hand back.
func NewStore(ctx context.Context, opts ...StoreOption) (*Store, error) {
	out := &Store{}

	for _, opt := range opts {
		opt(out)
	}

	s := out.state()
	s.born = storesBorn.Add(1)

	if len(s.backends) == 0 {
		return nil, s.abandon(ErrNoSources)
	}

	// Two backends answering to the same ID is a routing hazard, not a
	// diagnostic nuisance: a write routed at one could be prepared against the
	// other. adoptBackend already rejects this at runtime; construction must
	// too, or the same collision that is refused on AddLayer is accepted when
	// the sources are declared up front.
	if err := ensureUniqueIDs(s.backends); err != nil {
		return nil, s.abandon(err)
	}

	// Composition is a tree, so a store cannot appear in the graph twice.
	if err := ensureTree(s, s.backends); err != nil {
		return nil, s.abandon(err)
	}

	if err := bindKeyCase(s.keys, s.backends); err != nil {
		return nil, s.abandon(err)
	}

	// Here rather than in WithSchemaAt, because options run in argument order
	// and WithCaseSensitiveKeys may come after it.
	for i := range s.validators {
		s.validators[i].at = s.keys.path(s.validators[i].at)
	}

	if err := s.Reload(ctx); err != nil {
		if errors.Is(err, ErrInvalidConfig) {
			return out, err
		}

		return nil, s.abandon(err)
	}

	return out, nil
}

// AddLayer contributes configuration from an in-memory source at runtime, at
// the highest precedence.
//
// This is how a tool supplies configuration it computed rather than read: a
// resolved path, a value negotiated with a server, a toggle that applies to
// this run only. It is an ordinary layer, so precedence, provenance, merging
// and shadowing all work on it exactly as they do on a file, and nothing
// special has to be remembered about it.
//
// It is never a write target. An in-memory source has nowhere to persist to, so
// routing skips it — a later write lands in the file beneath and the added
// layer goes on winning, which the plan reports as a shadowed write rather than
// letting the caller believe their edit took effect.
//
// Compiled-in defaults belong in WithReaders at construction instead, where
// they sit at the bottom of the order rather than the top.
//
// The layer survives reloads: it is a source like any other, re-read each time.
// A layer that cannot be parsed is refused and not adopted, because leaving it
// in place would make every later reload fail on content the caller has no way
// to withdraw.
func (s *Store) AddLayer(ctx context.Context, name string, r io.Reader) error {
	return s.state().AddLayer(ctx, name, r)
}

func (s *store) AddLayer(ctx context.Context, name string, r io.Reader) error {
	if s.notifier.insideObserver() {
		return ErrWriteFromObserver
	}

	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("%w: a layer needs a name to appear in provenance", ErrInvalidTarget)
	}

	content, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("config: reading layer %q: %w", name, err)
	}

	if err := s.adoptBackend(newOverrideBackend(name, content)); err != nil {
		return err
	}

	next, changed, err := s.reload(ctx)
	if err != nil {
		// The layer is withdrawn rather than left in place. Reload is
		// fail-closed, so the previous configuration still stands, and a
		// backend that cannot load would otherwise break every reload after
		// this one.
		s.withdrawBackend(name)

		return err
	}

	if !changed {
		return nil
	}

	s.notifier.notify(next)

	return nil
}

// adoptBackend appends a backend at the highest precedence.
func (s *store) adoptBackend(b Backend) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, existing := range s.backends {
		if existing.ID() == b.ID() {
			return fmt.Errorf("%w: a source named %q is already loaded", ErrInvalidTarget, b.ID())
		}
	}

	s.backends = append(append([]Backend(nil), s.backends...), b)

	return nil
}

// withdrawBackend removes one backend by name.
//
// Reinstating the list captured before the layer was adopted would discard any
// layer another goroutine added in between — and that caller was told its
// AddLayer succeeded, so its configuration would silently read back as absent.
// Only the layer that failed is withdrawn.
func (s *store) withdrawBackend(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]Backend, 0, len(s.backends))

	for _, b := range s.backends {
		if b.ID() != name {
			out = append(out, b)
		}
	}

	s.backends = out
}

// Snapshot returns the current configuration.
//
// The returned snapshot is immutable and will not change underneath the
// caller, so a sequence of reads against one snapshot is coherent even if a
// reload lands midway.
func (s *Store) Snapshot() *Snapshot {
	return s.state().Snapshot()
}

func (s *store) Snapshot() *Snapshot {
	return s.current.Load()
}

// Reload re-reads every backend and, on success, publishes a new snapshot.
//
// It is fail-closed: if any source fails to load or parse, the error is
// returned and the previous snapshot is retained. A configuration that is
// partly the old values and partly the new is worse than either, and worse
// than refusing.
func (s *Store) Reload(ctx context.Context) error {
	return s.state().Reload(ctx)
}

func (s *store) Reload(ctx context.Context) error {
	err := s.tryReload(ctx)
	if err != nil {
		s.reportReload(err)
	}

	return err
}

// tryReload is Reload without telling anybody of a failure.
func (s *store) tryReload(ctx context.Context) error {
	// Reloading from an observer cascades exactly as writing does: the reload
	// publishes, which notifies, which reloads again.
	if s.notifier.insideObserver() {
		return ErrWriteFromObserver
	}

	next, changed, err := s.reload(ctx)
	if err != nil || !changed {
		return err
	}

	// Notification happens outside the lock. An observer commonly reacts by
	// writing configuration back, and holding the lock across that call would
	// deadlock the Store against itself.
	s.notifier.notify(next)

	return nil
}

// reportReload tells the OnReloadError callbacks, unless the Store itself
// declined the reload.
func (s *store) reportReload(err error) {
	if errors.Is(err, ErrWriteFromObserver) || s.refusedAsClosed(err) {
		return
	}

	s.notifier.notifyError(err)
}

// reload swaps in a new configuration under the lock, reporting whether
// anything actually changed. The caller notifies, outside the lock.
func (s *store) reload(ctx context.Context) (next *Snapshot, changed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Re-checked under the lock: a reload queued behind Close's barrier must
	// not touch a backend whose client is about to close.
	if s.isClosed() {
		return nil, false, ErrStoreClosed
	}

	loaded, err := s.loadAll(ctx)
	if err != nil {
		// Fail-closed: the previous configuration stands, so observers are not
		// told of a change that did not happen. The rejection travels on the
		// error channel instead.
		return nil, false, err
	}

	// Two indistinguishable layers cannot both be represented — the routing
	// index is keyed by Source — so this is fail-closed too rather than a
	// validation the Store can publish around.
	if err := ensureDistinctLayers(loaded); err != nil {
		return nil, false, err
	}

	if err := s.validate(loaded); err != nil {
		// A running Store keeps its last-known-good configuration: it has one,
		// and swapping in something known to be invalid would be strictly
		// worse than standing still.
		if s.current.Load() != nil {
			return nil, false, err
		}

		// The first load has no last-known-good to fall back on. Publishing the
		// invalid configuration anyway is what keeps it repairable — the
		// alternative is a Store with no snapshot, which cannot be read from or
		// written through, so the config could never be fixed through it (D15).
		// The error still travels, so a caller that wants to fail fast does.
		s.publish(loaded)

		return nil, false, err
	}

	previous := s.announced()
	next = s.publish(loaded)

	// A reload that produced identical configuration is not a change, and
	// telling observers otherwise would have them re-read values they already
	// hold. This also absorbs the noise filesystem notification produces:
	// permission changes, atomic renames and editors writing in several
	// passes all arrive as events and none of them alters configuration.
	return next, !sameConfiguration(previous, next), nil
}

// sameConfiguration reports whether two snapshots resolve identically.
func sameConfiguration(a, b *Snapshot) bool {
	if a == nil || b == nil {
		return false
	}

	return reflect.DeepEqual(a.state().values, b.state().values)
}

// validate checks a candidate against the schema without publishing it.
//
// Building a throwaway snapshot is deliberate: validation must see exactly
// what a caller would, including how the layers merge, rather than inspecting
// them individually and hoping the resolved result agrees.
func (s *store) validate(loaded []backendLayers) error {
	errs := s.violations(loaded)
	if len(errs) == 0 {
		return nil
	}

	// Expressed through violations rather than beside it. The two used to build
	// their own candidate snapshot, so a change to how a candidate is assembled
	// had to be made twice — and the failure when it was not would be silent
	// divergence between what a reload rejects and what a write rejects, which
	// is precisely the drift validateChange promises cannot happen.
	result := &ValidationResult{Errors: errs}

	return fmt.Errorf("%w: %s", ErrInvalidConfig, result.Error())
}

// violations resolves a candidate and reports what the schema objects to.
//
// It builds a throwaway snapshot for the same reason validate does: a single
// layer may legitimately be invalid alone and valid once merged — a base
// omitting a key its overlay supplies — so only the resolved result can be
// judged.
func (s *store) violations(loaded []backendLayers) []ValidationError {
	if isNil(s.schema) && len(s.validators) == 0 && !anyConstrained(loaded) {
		return nil
	}

	return s.judge(newSnapshot(0, flatten(loaded), s.keys), loaded, nil).Errors
}

// judge asks everything the Store checks about a configuration, keeping what falls
// within paths. No paths means everything.
func (s *store) judge(snap *Snapshot, loaded []backendLayers, paths []string) *ValidationResult {
	result := &ValidationResult{}

	// Per-source constraints first: they judge what a single backend supplied,
	// which is a question the merged snapshot can no longer answer because it
	// has forgotten which layer a value came from.
	for _, bl := range loaded {
		if c, ok := bl.backend.(sourceConstraint); ok {
			c.constrain(bl.layers, result)
		}
	}

	if !isNil(s.schema) {
		s.schema.Validate(snap, "", result)
	}

	// Neither of those was asked about a path, so what they found is narrowed here.
	result.Errors = withinPaths(result.Errors, paths, s.keys)
	result.Warnings = withinPaths(result.Warnings, paths, s.keys)

	// Registered contributions gate the load exactly as the whole-config schema
	// does. A component that declared configuration it needs and did not get it
	// would otherwise run against a snapshot already known to be wrong, with the
	// failure discoverable only if somebody thought to ask. See D15.
	mounts := validateAgainst(snap, s.validators, paths)
	result.Errors = append(result.Errors, mounts.Errors...)
	result.Warnings = append(result.Warnings, mounts.Warnings...)

	return result
}

func withinPaths(found []ValidationError, paths []string, keys keyCase) []ValidationError {
	return slices.DeleteFunc(found, func(e ValidationError) bool {
		return !withinAny(keys.path(e.Key), paths, keys)
	})
}

// validateChange refuses a write that introduces a schema violation, while
// allowing one that leaves an existing violation untouched.
//
// The asymmetry is the point. Validating the candidate outright would make an
// already-invalid configuration uneditable, so a single missing required key
// would lock the config against the very surface meant to repair it. Comparing
// before against after means a caller is answerable for what their change
// breaks and nothing else.
//
// The candidate is built by the same rebuild-and-merge path a reload uses, so
// validation here and validation after the commit cannot disagree. A separate
// path would drift, and the failure mode is nasty: a write that validates,
// lands, and is then rejected by the reload it triggers, leaving the file
// changed and the process on last-known-good.
func (s *store) validateChange(before, after []backendLayers) error {
	if isNil(s.schema) && len(s.validators) == 0 && !anyConstrained(after) {
		return nil
	}

	introduced, existing := diffViolations(s.violations(before), s.violations(after))
	if len(introduced) == 0 {
		return nil
	}

	var sb strings.Builder

	sb.WriteString("this change would make the configuration invalid:")

	for _, e := range introduced {
		sb.WriteString("\n  " + e.String())
	}

	// Pre-existing violations are reported but explicitly marked as not the
	// caller's doing. Without the distinction they would read as consequences
	// of the change, sending someone to debug an edit that was fine.
	if len(existing) > 0 {
		sb.WriteString("\n\nthe configuration was already invalid before this change, " +
			"and these are unaffected by it:")

		for _, e := range existing {
			sb.WriteString("\n  " + e.String())
		}
	}

	return fmt.Errorf("%w: %s", ErrInvalidConfig, sb.String())
}

// diffViolations splits the violations of a candidate into those the change
// introduced and those that were already there.
//
// Identity is key, message and contributor: the same key can fail for different
// reasons, or in a second source, and a change that swaps one failure for
// another on the same key has introduced something the caller needs to hear
// about.
func diffViolations(before, after []ValidationError) (introduced, existing []ValidationError) {
	identity := func(e ValidationError) string {
		return e.Key + "\x00" + e.Message + "\x00" + e.Contributor
	}

	was := make(map[string]bool, len(before))
	for _, e := range before {
		was[identity(e)] = true
	}

	for _, e := range after {
		if was[identity(e)] {
			existing = append(existing, e)

			continue
		}

		introduced = append(introduced, e)
	}

	return introduced, existing
}

// loadAll reads every backend in order, building the layer list.
//
// The caller must hold the lock.
func (s *store) loadAll(ctx context.Context) ([]backendLayers, error) {
	loaded := make([]backendLayers, 0, len(s.backends))

	for i, backend := range s.backends {
		got, err := backend.Load(ctx, flatten(loaded))
		if err == nil {
			bl, err := s.reread(backend, got)
			if err != nil {
				return nil, err
			}

			loaded = append(loaded, bl)

			continue
		}

		// A missing source is only fatal for the first backend, and only when
		// the caller asked for it to be. Everything else — a parse failure, an
		// unsafe document, a permissions problem — is fatal wherever it
		// happens, because silently dropping a layer changes the effective
		// configuration without telling anyone.
		if errors.Is(err, fs.ErrNotExist) {
			s.noteReread(backend, nil)

			if i == 0 && s.requireFirst {
				return nil, fmt.Errorf("config: required source %s: %w", backend.ID(), err)
			}

			// A source that is not there contributes nothing but is still a
			// candidate for a write: creating it is how a new overlay comes
			// into being.
			loaded = append(loaded, backendLayers{backend: backend})

			continue
		}

		return nil, err
	}

	return loaded, nil
}

// reread builds the layers a backend has just loaded, noting whether they differ
// from the published ones.
func (s *store) reread(backend Backend, layers []Layer) (backendLayers, error) {
	bl, err := s.newBackendLayers(backend, layers)
	if err != nil {
		s.unadopted[backend.ID()] = true

		return backendLayers{}, err
	}

	s.noteReread(backend, bl.layers)

	return bl, nil
}

// noteReread records a backend whose content has moved on from what the Store
// published.
//
// Loading advances a backend's own fingerprint, so if this read is then rejected
// the backend can no longer tell that the Store is behind it. [Store.publish]
// clears the record, because publishing adopts every read.
func (s *store) noteReread(backend Backend, layers []Layer) {
	for _, bl := range s.loaded {
		if bl.backend.ID() == backend.ID() {
			s.unadopted[backend.ID()] = !sameLayers(bl.layers, layers)

			return
		}
	}
}

// refuseUnadopted reports a conflict where a backend holds content the Store has
// read but never published. The caller must hold the lock.
func (s *store) refuseUnadopted(id string) error {
	if s.unadopted[id] {
		return fmt.Errorf("%w: %s", ErrConflict, id)
	}

	return nil
}

func sameLayers(a, b []Layer) bool {
	return slices.EqualFunc(a, b, func(x, y Layer) bool {
		return x.Source == y.Source && reflect.DeepEqual(x.Values, y.Values)
	})
}

// AddObserver registers a component to be told when configuration changes.
func (s *Store) AddObserver(o Observable) { s.state().AddObserver(o) }

func (s *store) AddObserver(o Observable) { s.notifier.addObserver(o) }

// AddObserverFunc registers a function to be told when configuration changes.
func (s *Store) AddObserverFunc(f func(Observed) error) { s.state().AddObserverFunc(f) }

func (s *store) AddObserverFunc(f func(Observed) error) {
	s.notifier.addObserver(ObserverFunc(f))
}

// Observers returns the registered observers, for tests and diagnostics.
func (s *Store) Observers() []Observable {
	return s.state().Observers()
}

func (s *store) Observers() []Observable {
	s.notifier.mu.Lock()
	defer s.notifier.mu.Unlock()

	return append([]Observable(nil), s.notifier.observers...)
}

// OnObserverError registers a callback for observers that failed to react.
//
// Separate from OnReloadError because the two mean different things: a
// rejected reload means the configuration did not change, whereas a failing
// observer means it did and one component could not keep up.
func (s *Store) OnObserverError(f func(error)) { s.state().OnObserverError(f) }

func (s *store) OnObserverError(f func(error)) { s.notifier.addObserveErrorFunc(f) }

// OnReloadError registers a callback for reloads that were rejected. While a
// watch keeps retrying a failed reload, it hears of a failure only when the
// error's text differs from the last.
//
// Rejections travel on their own channel because nothing changed: telling
// observers "configuration changed" when it did not would have them re-read
// values identical to the ones they hold.
func (s *Store) OnReloadError(f func(error)) { s.state().OnReloadError(f) }

func (s *store) OnReloadError(f func(error)) { s.notifier.addErrorFunc(f) }

// publish installs a new snapshot. The caller must hold the lock.
func (s *store) publish(loaded []backendLayers) *Snapshot {
	s.loaded = loaded
	s.unannounced = nil
	clear(s.unadopted)

	flat := flatten(loaded)

	next := newSnapshot(s.version.Add(1), flat, s.keys)
	next.state().guard = s.leakGuard()
	next.state().loaded = loaded
	s.current.Store(next)

	return next
}

// published is what each backend contributed to the current configuration, read
// without the lock.
func (s *store) published() []backendLayers {
	return s.Snapshot().state().loaded
}

// announced is the configuration observers last knew. The caller must hold the
// lock, and ask before publishing.
func (s *store) announced() *Snapshot {
	if s.unannounced != nil {
		return s.unannounced
	}

	return s.current.Load()
}

// validatePromotion refuses a write staged by an outer store that this one would
// refuse directly. The other backends count as last loaded, because that is what
// [Store.adoptPromotion] publishes beside the write.
func (s *store) validatePromotion(ctx context.Context, staged []Pending, ids []string) error {
	defer s.lockUnlessHeld(ctx)()

	candidate := slices.Clone(s.loaded)

	for i, bl := range candidate {
		at := slices.Index(ids, bl.backend.ID())
		if at < 0 {
			continue
		}

		written, err := s.newBackendLayers(bl.backend, staged[at].Layers())
		if err != nil {
			return err
		}

		candidate[i] = written
	}

	return s.validateChange(s.loaded, candidate)
}

// adoptPromotion publishes what an outer store has written through this one, by
// backend ID. It returns nil if this store had moved on from version seen,
// because the outer store hasn't read the rest of what is now published.
//
// Observers aren't told, because the outer store's lock is held and one may
// write back through it. This store's own next reload tells them.
func (s *store) adoptPromotion(ctx context.Context, written map[string]Pending, seen uint64) *Snapshot {
	defer s.lockUnlessHeld(ctx)()

	moved := s.current.Load().Version() != seen
	next := slices.Clone(s.loaded)
	unadopted := maps.Clone(s.unadopted)

	for i, bl := range next {
		id := bl.backend.ID()

		staged, ok := written[id]
		if !ok {
			continue
		}

		layers := staged.Layers()

		// Whoever moved it may have read something newer than this write.
		if moved {
			if read, err := bl.backend.Load(ctx, flatten(next[:i])); err == nil {
				layers = read
			}
		}

		adopted, err := s.newBackendLayers(bl.backend, layers)
		if err != nil {
			unadopted[id] = true

			continue
		}

		next[i] = adopted
	}

	announced := s.announced()
	snap := s.publish(next)
	s.unannounced, s.unadopted = announced, unadopted

	if moved {
		return nil
	}

	return snap
}

// routableOnly narrows the writable targets to those routing may CHOOSE.
//
// Every routable source is writable, but not every writable one is routable: a
// promotable nested store's layers can be written to when named and must never
// be selected on their own, or an ordinary edit of an inherited key would walk
// past the outer store's own layers and rewrite the shared configuration
// beneath it.
//
// Kept as a separate slice rather than a flag on Source, because a layer inside
// a nested store genuinely IS routable — within its own store. It is only
// unroutable as seen from here, which makes it a property of the composition
// rather than of the source.
func routableOnly(order []Source, pinOnly map[Source]bool) []Source {
	var out []Source

	for _, src := range order {
		if src.Writable && !pinOnly[src] {
			out = append(out, src)
		}
	}

	return out
}

// pinOnlyBackend is a backend whose layers may be named as a write target but
// must never be selected by routing.
type pinOnlyBackend interface {
	pinOnlyLayers() bool
}

// pinOnlySources reports the layers that may be named but never routed at.
func pinOnlySources(loaded []backendLayers) map[Source]bool {
	var out map[Source]bool

	for _, bl := range loaded {
		pinOnly, ok := bl.backend.(pinOnlyBackend)
		if !ok || !pinOnly.pinOnlyLayers() {
			continue
		}

		for _, src := range bl.sources() {
			if out == nil {
				out = map[Source]bool{}
			}

			out[src] = true
		}
	}

	return out
}

// WritableTargets returns the layers a change may be pinned to with [To], in
// precedence order.
//
// The contract is "everything To accepts", not "everywhere a write might land".
// Those are the same set today, and they stop being so as soon as a layer can
// be nameable without being routed to — so the list is built from the same
// sources [matchTarget] is given, rather than from anything that reasons about
// where routing would choose to go.
//
// It includes the synthesised entry for a writable backend that has not
// contributed a layer yet, because a write may be aimed at a file that does not
// exist and omitting it would make the list lie about what To accepts.
//
// [Sources] is a different question — what is in this store, readable or not —
// and stays as it is.
func (s *Store) WritableTargets() []Source {
	return s.state().WritableTargets()
}

func (s *store) WritableTargets() []Source {
	return writableOnly(sourceOrder(s.published()))
}

// Sources returns the identity of every backend, in precedence order.
func (s *Store) Sources() []string {
	return s.state().Sources()
}

func (s *store) Sources() []string {
	loaded := s.published()

	out := make([]string, 0, len(loaded))
	for _, bl := range loaded {
		out = append(out, bl.backend.ID())
	}

	return out
}

// Plan routes changes without writing anything.
//
// The result is exactly what Apply would execute, so a dry run cannot drift
// from the real thing the way a separate preview implementation would.
func (s *Store) Plan(changes ...Change) (*Plan, error) {
	return s.state().Plan(changes...)
}

func (s *store) Plan(changes ...Change) (*Plan, error) {
	// One snapshot supplies both, so a write in between can't make the plan
	// preview a target that Apply would not choose.
	snap := s.current.Load()

	return route(snap, routesAmong(snap.state().loaded), changes)
}

// routesAmong gathers what routing chooses between.
func routesAmong(loaded []backendLayers) routes {
	order := sourceOrder(loaded)

	return routes{
		targets:  writableOnly(order),
		routable: routableOnly(order, pinOnlySources(loaded)),
		order:    order,
		owners:   backendBySource(loaded),
	}
}

// Apply routes changes, writes them, and publishes the resulting snapshot.
//
// The snapshot is constructed from the content just written rather than by
// re-reading afterwards. That is what makes a write self-contained: there is
// no round trip through the filesystem, no waiting for a watcher, and no
// window in which the configuration in memory disagrees with the file on disk.
//
// Execution is prepare → verify → commit. Everything expensive or likely to
// fail happens while nothing is visible; commit is a sequence of renames.
//
// Use [Store.ApplyWithReport] to learn exactly what was written to each file.
func (s *Store) Apply(ctx context.Context, changes ...Change) (*Snapshot, error) {
	return s.state().Apply(ctx, changes...)
}

func (s *store) Apply(ctx context.Context, changes ...Change) (*Snapshot, error) {
	report, err := s.ApplyWithReport(ctx, changes...)
	if err != nil {
		return nil, err
	}

	return report.Snapshot, nil
}

// ApplyWithReport is [Store.Apply], and also reports the hashes of each file it
// wrote.
//
// The hashes come from memory, so an edit someone else makes straight after the
// write never appears in them. The report is nil on any error.
func (s *Store) ApplyWithReport(ctx context.Context, changes ...Change) (*WriteReport, error) {
	return s.state().ApplyWithReport(ctx, changes...)
}

func (s *store) ApplyWithReport(ctx context.Context, changes ...Change) (*WriteReport, error) {
	if s.notifier.insideObserver() {
		return nil, ErrWriteFromObserver
	}

	if s.isClosed() {
		return nil, ErrStoreClosed
	}

	report, changed, err := s.apply(ctx, changes)
	if err != nil {
		return nil, err
	}

	// A write that resolved to the configuration already published is not a
	// change, and announcing it as one is how an observer that reacts by
	// writing gets stuck: its write lands, notifies, runs the observer, which
	// asks for the same write again, with nothing anywhere to say the value had
	// already settled. Reload has always filtered this; Apply had not, so the
	// two disagreed about what counts as a change.
	//
	// The file may still have been rewritten — comments reflowed, a key moved
	// into the layer that should own it — and that write is real. It just did
	// not alter the resolved configuration, which is what observers react to.
	if !changed {
		return report, nil
	}

	// Exactly one notification per logical change, however many sources it
	// touched — and delivered outside the lock, because an observer reacting
	// by writing configuration back is the ordinary case, not an exotic one.
	s.notifier.notify(report.Snapshot)

	return report, nil
}

func (s *store) apply(ctx context.Context, changes []Change) (*WriteReport, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.isClosed() {
		return nil, false, ErrStoreClosed
	}

	current := s.current.Load()

	plan, err := route(current, routesAmong(s.loaded), changes)
	if err != nil {
		return nil, false, err
	}

	ctx, release := s.holdNested(ctx, plan)
	defer release()

	pending, order, err := s.prepare(ctx, plan)
	if err != nil {
		return nil, false, err
	}

	// The candidate is what the Store will publish once this commits. Building
	// it now means the schema judges the same configuration a reader would see,
	// and it is judged while everything is still staged and abandonable.
	candidate, err := s.rebuild(ctx, pending)
	if err != nil {
		discardAll(ctx, pending)

		return nil, false, err
	}

	if err := s.validateChange(s.loaded, candidate); err != nil {
		discardAll(ctx, pending)

		return nil, false, err
	}

	if err := stageFiles(pending, order); err != nil {
		discardAll(ctx, pending)

		return nil, false, err
	}

	if err := verifyAll(ctx, pending, order); err != nil {
		discardAll(ctx, pending)

		return nil, false, err
	}

	batch := shareBatch(pending)

	if err := s.commitAll(ctx, pending, order, plan); err != nil {
		return nil, false, err
	}

	for _, id := range order {
		promoted(ctx, pending[id])
	}

	previous := s.announced()
	next := s.publish(candidate)

	// Whether the resolved configuration actually moved is decided here, on the
	// same comparison a reload uses, so the two cannot disagree about what
	// counts as a change.
	return &WriteReport{Snapshot: next, Files: batch.written}, !sameConfiguration(previous, next), nil
}

// prepare groups a plan by backend and stages the edits for each.
//
// Grouping matters: a file is read, edited and written once per apply however
// many changes target it. Editing per change would reparse the same document
// repeatedly, and a settings screen saving fifty fields would pay for it.
func (s *store) prepare(ctx context.Context, plan *Plan) (map[string]Pending, []string, error) {
	owners := backendBySource(s.loaded)

	// Grouped by the owning backend rather than by the target's name, so a
	// backend contributing several distinctly-named layers is still prepared
	// once. Its ID is the group key because IDs are unique within a store
	// (ensureUniqueIDs) and because rebuild looks the result up by the same key.
	grouped := map[string][]Edit{}
	backends := map[string]Backend{}
	order := []string{}

	for _, op := range plan.Operations {
		backend, ok := owners[op.Target]
		if !ok {
			// Reachable from a custom backend, not only from a bug here: a
			// layer the Store recorded no owner for cannot be written to.
			// Saying "internal invariant" and nothing else sent the one person
			// who could fix it looking in the wrong codebase.
			return nil, nil, fmt.Errorf(
				"%w: no backend owns the layer %q. A routed target must be a layer "+
					"some backend's Load returned, or the synthesised target of a "+
					"writable backend that returned none",
				ErrInternal, op.Target)
		}

		id := backend.ID()
		if _, seen := grouped[id]; !seen {
			order = append(order, id)

			backends[id] = backend
		}

		grouped[id] = append(grouped[id], Edit{
			Document: op.Target.Document,
			Target:   op.Target,
			Path:     s.respell(op.Target, op.Change.Path),
			Value:    op.Change.Value,
			Remove:   op.Change.Remove,

			CaseSensitive: s.keys.exact(),
		})
	}

	pending := make(map[string]Pending, len(grouped))

	for _, id := range order {
		writable, ok := backends[id].(WritableBackend)
		if !ok {
			discardAll(ctx, pending)

			return nil, nil, fmt.Errorf("%w: %s", ErrNotWritable, id)
		}

		if err := s.refuseUnadopted(id); err != nil {
			discardAll(ctx, pending)

			return nil, nil, err
		}

		staged, err := writable.Prepare(ctx, grouped[id])
		if err != nil {
			discardAll(ctx, pending)

			return nil, nil, err
		}

		pending[id] = staged
	}

	return pending, order, nil
}

// verifyAll checks every source is unchanged before anything is committed.
func verifyAll(ctx context.Context, pending map[string]Pending, order []string) error {
	// Ordered so that a set with more than one stale target always reports the
	// same one, rather than whichever the map happened to yield first.
	for _, id := range order {
		if err := pending[id].Verify(ctx); err != nil {
			return err
		}
	}

	return nil
}

// commitAll commits every staged write, undoing those already committed if one
// fails.
//
// This is not cross-source transactionality — that needs a journal — but it
// narrows the window in which a partially applied set can be observed to the
// duration of the renames, and it fails in the safe direction: everything
// likely to go wrong has already happened, the staged files included.
func (s *store) commitAll(ctx context.Context, pending map[string]Pending, order []string, plan *Plan) error {
	// Ordered, not by map iteration. D14 commits sequentially so that a failure
	// leaves an "everything up to N succeeded" prefix; a random order forfeits
	// exactly that property, because which targets committed before the failure
	// would vary between runs and the error could not name a stable set.
	for i, id := range order {
		err := pending[id].Commit(ctx)
		if err == nil {
			continue
		}

		stuck := rollbackAll(ctx, pending, order[:i])
		discardAll(ctx, pending)

		if len(stuck) == 0 && !errors.Is(err, ErrPartialCommit) {
			return err
		}

		return partialCommit(err, order, i, stuck, s.keysBySource(plan))
	}

	return nil
}

// rollbackAll undoes every committed source, returning the ones it couldn't.
func rollbackAll(ctx context.Context, pending map[string]Pending, committed []string) map[string]error {
	stuck := map[string]error{}

	for _, id := range committed {
		if err := undoing(ctx, pending[id].Rollback); err != nil {
			stuck[id] = err
		}
	}

	return stuck
}

// partialCommit accounts for every source in a write that failed at order[at],
// because the caller must never be left guessing what is in which state.
func partialCommit(cause error, order []string, at int, stuck map[string]error, keys map[string][]string) error {
	failed := sourceAndKeys(order[at], keys)

	return accountFor(fmt.Errorf("%w: writing %s failed: %w", ErrPartialCommit, failed, cause), order, at, stuck, keys)
}

// accountFor adds to err the state of every source but the one that failed, at
// order[at]. An at past the end means that every source was written.
func accountFor(err error, order []string, at int, stuck map[string]error, keys map[string][]string) error {
	for i, id := range order {
		name := sourceAndKeys(id, keys)

		switch {
		case i == at:
		case i > at:
			err = fmt.Errorf("%w; %s was never written", err, name)
		case stuck[id] != nil:
			err = fmt.Errorf("%w; %s was written and could not be put back: %w", err, name, stuck[id])
		default:
			err = fmt.Errorf("%w; %s was put back", err, name)
		}
	}

	return err
}

func sourceAndKeys(id string, keys map[string][]string) string {
	return fmt.Sprintf("%s (%s)", id, strings.Join(keys[id], ", "))
}

// keysBySource lists the paths a plan writes, by the ID of the backend it
// writes them to.
func (s *store) keysBySource(plan *Plan) map[string][]string {
	owners := backendBySource(s.loaded)
	keys := map[string][]string{}

	for _, op := range plan.Operations {
		if backend, ok := owners[op.Target]; ok {
			keys[backend.ID()] = append(keys[backend.ID()], op.Change.Path)
		}
	}

	return keys
}

func discardAll(ctx context.Context, pending map[string]Pending) {
	for _, p := range pending {
		_ = undoing(ctx, p.Discard)
	}
}

// undoTimeout is how long one source has to undo its part of a failed write.
const undoTimeout = 10 * time.Second

// undoing runs undo even when ctx is what ended the write, since a source across
// a network can't undo anything with a cancelled one.
func undoing(ctx context.Context, undo func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoTimeout)
	defer cancel()

	return undo(ctx)
}

// rebuild assembles the next layer set: written sources contribute what was
// just staged, and everything else is read again.
//
// The pairing recorded at load is what makes this correct. Matching layers to
// backends by name would work for files and silently drop any backend whose
// layers are named after something else, such as an environment variable.
func (s *store) rebuild(ctx context.Context, pending map[string]Pending) ([]backendLayers, error) {
	next := make([]backendLayers, 0, len(s.loaded))

	for _, bl := range s.loaded {
		if staged, ok := pending[bl.backend.ID()]; ok {
			written, err := s.newBackendLayers(bl.backend, staged.Layers())
			if err != nil {
				return nil, err
			}

			next = append(next, written)

			continue
		}

		// Re-read rather than carried over. A backend whose reading of its own
		// input depends on the keys beneath it must see the keys this write
		// produced — the environment backend resolves a variable name against
		// the existing key space, so a write introducing a second key spelled
		// the same way makes that variable ambiguous.
		//
		// Carrying it over is what let a write validate, land, and then break
		// the reload it triggered, leaving the file changed and the process on
		// last-known-good: the outcome D15 exists to prevent.
		layers, err := bl.backend.Load(ctx, flatten(next))
		if err != nil {
			// Mirrors loadAll: a declared source that is not there contributes
			// nothing but stays a candidate for a write. Failing here instead
			// refused a write routed at a perfectly writable sibling with an
			// error about a file the caller never mentioned — the
			// declared-but-not-yet-created overlay that load-time tolerance
			// exists for. Everything else — a parse failure, an unsafe
			// document, a permissions problem — stays fatal, because silently
			// dropping a layer changes the effective configuration without
			// telling anyone. A required-first source that vanished since load
			// is tolerated the same way: requireFirst guards startup, and a
			// running Store refusing every write over a missing file would
			// leave the one surface able to recreate it unable to.
			if errors.Is(err, fs.ErrNotExist) {
				s.noteReread(bl.backend, nil)

				next = append(next, backendLayers{backend: bl.backend})

				continue
			}

			return nil, err
		}

		reread, err := s.reread(bl.backend, layers)
		if err != nil {
			return nil, err
		}

		next = append(next, reread)
	}

	return next, nil
}

// writableOnly filters a precedence order down to the sources a write may be
// routed at, so the order is walked once rather than once per question.
func writableOnly(order []Source) []Source {
	var out []Source

	for _, src := range order {
		if src.Writable {
			out = append(out, src)
		}
	}

	return out
}

// sourceOrder returns every source in precedence order, including a synthesised
// entry for a writable backend that has not contributed a layer yet.
//
// Routing needs the order rather than only the layers, because a write can be
// aimed at a file that does not exist. Such a target matches nothing in the
// snapshot, so its position — and therefore what outranks it — cannot be
// recovered from the layers alone.
func sourceOrder(loaded []backendLayers) []Source {
	var out []Source

	for _, bl := range loaded {
		out = append(out, bl.sources()...)
	}

	return out
}

// sources is what one backend offers routing: its layers, or a synthesised entry
// for a writable backend that has none yet. A nested store answers for each of its
// own backends.
func (bl backendLayers) sources() []Source {
	layers := make([]Source, 0, len(bl.layers))
	for _, l := range bl.layers {
		layers = append(layers, l.Source)
	}

	if innerNestedStore(bl.backend) != nil {
		inner := innerSources(bl.backend)

		// A filter drops a layer it empties, but the store is still there to write
		// to. The other way round means the inner store has moved since this load.
		if slices.ContainsFunc(layers, func(l Source) bool { return !slices.Contains(inner, l) }) {
			return layers
		}

		return inner
	}

	if _, ok := bl.backend.(WritableBackend); ok && len(layers) == 0 {
		return []Source{synthesisedSource(bl.backend)}
	}

	return layers
}

// synthesisedSource is the source entry for a writable backend that has not
// contributed a layer yet, so a write can be routed at a target that does not
// exist on disk yet. Its kind is what the backend declares through
// [SourceKindDeclarer], defaulting to [SourceFile] — routing and provenance must
// present an empty Consul prefix or parameter path with its own semantics, not a
// file's. It must be built identically wherever it is needed, or the leak guard
// and the router would key on different structs for the same target.
func synthesisedSource(b Backend) Source {
	kind := SourceFile
	if d, ok := b.(SourceKindDeclarer); ok {
		kind = d.SourceKind()
	}

	return Source{
		Kind:     kind,
		Name:     b.ID(),
		Writable: true,
	}
}

// sensitiveSources reports which sources came from a backend that declares
// itself sensitive, keyed the same way routing sees them, so the leak guard can
// ask "is this source sensitive?" without re-consulting capabilities per change.
//
// A sensitive backend that contributed layers marks each of them. A sensitive
// backend that is writable but empty is marked through its synthesised source —
// the same entry [sourceOrder] routes a write at — so a write landing in an
// empty secrets backend is recognised as sensitive rather than being mistaken
// for a plain layer the leak guard then refuses to write a secret into.
// sensitiveWithheld collects the sensitive paths a backend is hiding but still
// owns, mapped to the source that owns them.
//
// A filtered secrets backend removes a denied key from its layers, so nothing
// in the snapshot records that the key exists — and the leak guard works by
// asking which source DEFINES a key. Without this, denying db.password on Vault
// would make a write of db.password route into the plain file beneath and NOT
// be refused: the filter would silently re-open the hole ErrSensitiveLeak
// exists to close.
//
// Keyed by dotted path rather than by source, because the guard's question is
// about the path. The Source is carried so the refusal can name what owns it.
func (s *store) sensitiveWithheld() map[string]Source {
	var out map[string]Source

	for _, bl := range s.loaded {
		hider, ok := bl.backend.(sensitiveWithholder)
		if !ok || !bl.backend.Capabilities().Sensitive {
			continue
		}

		paths := hider.withheldSensitive()
		if len(paths) == 0 {
			continue
		}

		// The source to blame is one this backend contributed, falling back to
		// the synthesised entry when the filter hid everything it had — which
		// is exactly the case where no layer exists to name.
		owner := synthesisedSource(bl.backend)
		if sources := bl.sources(); len(sources) > 0 {
			owner = sources[0]
		}

		if out == nil {
			out = map[string]Source{}
		}

		for _, path := range paths {
			out[s.keys.path(path)] = owner
		}
	}

	return out
}

// sensitiveWithholder is a backend that withholds keys it owns and considers
// sensitive. Unexported: this is a collaboration between [Filtered] and the
// Store, not a contract for backend authors, and a third-party implementation
// could claim paths it does not own.
type sensitiveWithholder interface {
	withheldSensitive() []string
}

// layerSensitivity is a backend whose layers differ in sensitivity, which only a
// nested store's do. Unexported for the reason [sensitiveWithholder] is.
type layerSensitivity interface {
	sensitiveLayer(source Source) bool
}

// leakGuard is what routing needs to keep a secret out of a plain layer: which
// sources are sensitive, and which sensitive paths a filter is hiding.
type leakGuard struct {
	sensitive map[Source]bool
	withheld  map[string]Source
}

func (s *store) leakGuard() leakGuard {
	return leakGuard{sensitive: s.sensitiveSources(), withheld: s.sensitiveWithheld()}
}

func (s *store) sensitiveSources() map[Source]bool {
	var out map[Source]bool

	mark := func(src Source) {
		if out == nil {
			out = map[Source]bool{}
		}

		out[src] = true
	}

	for _, bl := range s.loaded {
		if !bl.backend.Capabilities().Sensitive {
			continue
		}

		// Synthesised targets included: routing a write to an empty secrets store
		// is still writing into one.
		for _, src := range bl.sources() {
			if innerSensitiveLayer(bl.backend, src) {
				mark(src)
			}
		}
	}

	return out
}

// ensureUniqueIDs rejects a set of backends in which two answer to the same ID,
// mirroring adoptBackend's runtime check so the same collision is refused
// whether the sources are declared at construction or added later.
func ensureUniqueIDs(backends []Backend) error {
	seen := make(map[string]bool, len(backends))

	for _, b := range backends {
		id := b.ID()
		if seen[id] {
			return fmt.Errorf("%w: a source named %q is already loaded", ErrInvalidTarget, id)
		}

		seen[id] = true
	}

	return nil
}

// backendBySource maps every source in the current layer set to the backend
// that produced it, so a write routed at a layer can find its owner.
//
// Built from the pairing recorded at load rather than by matching names against
// ID(), which is what the scan this replaced did. That scan worked only for a
// backend whose layers are named after itself — true of a file, a prefix and a
// bucket, and false of anything contributing layers it did not name, which a
// store aggregate does by design. Such a backend could contribute layers, serve
// reads and be routed at, then fail at apply with ErrInternal blaming the module
// for something the Backend contract permits.
//
// Keyed by the whole Source rather than by name, because two layers may share a
// name while differing in kind and belong to different backends.
func backendBySource(loaded []backendLayers) map[Source]Backend {
	out := make(map[Source]Backend, len(loaded))

	for _, bl := range loaded {
		for _, src := range bl.sources() {
			out[src] = bl.backend
		}
	}

	return out
}

// respell addresses a path at the target layer in that layer's own spelling.
// A target no layer carries, such as a synthesised one, takes the path as given.
//
// The caller must hold the lock.
func (s *store) respell(target Source, path string) string {
	if s.keys.exact() {
		return path
	}

	for _, bl := range s.loaded {
		for i, l := range bl.layers {
			if l.Source == target && i < len(bl.spellings) {
				return respell(path, l.Values, bl.spellings[i])
			}
		}
	}

	return path
}

// Watch begins reacting to changes made outside this process.
//
// The Store's own writes never travel this path: Apply builds the next
// snapshot from what it just wrote and notifies directly, so a write cannot
// come back round through the watcher. That is what makes a
// write-then-react-then-write cascade unrepresentable rather than something to
// be detected and broken.
//
// Every [WatchableBackend] is watched, remote adapters included. Environment
// variables, flags and in-memory sources are not, since nothing outside the
// process changes them.
//
// A watcher that cannot function fails here rather than silently doing
// nothing: an application that believes it will hear about changes and never
// does is worse off than one that knows it must restart.
//
// A reload that fails because a source could not be read is tried again until
// one succeeds, a second later at first and then at up to a minute apart. A
// source that was read and refused waits for its next change instead.
//
// The poll cadence honours a backend's own [PollIntervalHinter] when the caller
// left the default: a backend polling a remote store where every check is a
// billed call declares a slower cadence, and an explicit [WithPollInterval]
// still overrides it. A [WatchableBackend] may implement [PollIntervalHinter]
// directly, just as a filesystem may.
//
// Starting a watch loads every source once more, to find a change made since the
// last load. If there was one, observers hear of it before Watch returns, or about
// a second later if Watch was called from inside an observer.
func (s *Store) Watch(ctx context.Context, opts ...WatchOption) (stop func(), err error) {
	return s.state().Watch(ctx, opts...)
}

func (s *store) Watch(ctx context.Context, opts ...WatchOption) (stop func(), err error) {
	if s.isClosed() {
		return nil, ErrStoreClosed
	}

	cfg := watchConfig{interval: DefaultPollInterval, settle: DefaultSettleInterval}
	for _, opt := range opts {
		opt(&cfg)
	}

	watchable := s.watchableBackends()
	if len(watchable) == 0 {
		return nil, fmt.Errorf("%w: no watchable sources", ErrWatchUnavailable)
	}

	// An injected watcher supplies precisely what the settle window exists to
	// compensate for — it says when to reload, rather than leaving the Store to
	// infer it from a burst of filesystem events. Defaulting it to no window
	// keeps WithWatcher deterministic, which is the whole reason to use one.
	if cfg.watcher != nil && !cfg.settleSet {
		cfg.settle = 0
	}

	// Foreign changes are coalesced; the Store's own writes are not, and never
	// reach here. Apply knows the extent of its batch and notifies directly, so
	// exactly-once for a write is by construction rather than by timing. This
	// window exists only because the filesystem reports that files changed and
	// not that they changed together.
	//
	// A watch event means the sources *may* have changed. The reload decides
	// whether anything actually did, and only notifies observers if so.
	reloads := &watchReloader{store: s, ctx: ctx}
	settle := newSettler(cfg.settle, reloads.changed)

	onChange := settle.trigger

	// Backends watch under a context this watch's stop cancels, so a backend
	// stop that misses something cannot outlive it, nor the Store, whose Close
	// calls every stop. The reload above keeps the caller's ctx: cancelling one
	// already in flight would publish exactly the errors Close waits to avoid.
	// Spec 0013 D14 and R1.
	watchCtx, release := context.WithCancel(ctx)

	// An injected watcher stands in for the whole set, which is how a test
	// drives change detection without a real filesystem.
	if cfg.watcher != nil {
		stop, err := cfg.watcher.Watch(watchCtx, s.watchedPaths(), onChange)
		if err != nil {
			settle.stop()
			release()

			return nil, err
		}

		return s.beginWatch(reloads.changed, func() { settle.stop(); reloads.stop(); stop(); release() })
	}

	stops, err := s.watchEach(watchCtx, cfg, watchable, onChange)
	if err != nil {
		settle.stop()
		release()

		return nil, err
	}

	return s.beginWatch(reloads.changed, func() { settle.stop(); reloads.stop(); stopAll(stops); release() })
}

// watchEach starts every backend's watch, stopping those already started if
// one fails.
func (s *store) watchEach(
	ctx context.Context, cfg watchConfig, watchable []WatchableBackend, onChange func(),
) ([]func(), error) {
	var stops []func()

	for _, b := range watchable {
		if h, ok := b.(WatchErrorReporter); ok {
			// A watch that degrades and cannot fall back is a failure of the
			// hot-reload contract, so it travels on the channel already meant
			// for one. Asked by interface rather than concrete type, so a
			// consumer's own backend can route its watch errors the same way.
			h.SetWatchErrorHandler(s.notifier.notifyError)
		}

		stop, err := b.Watch(ctx, s.watchInterval(cfg, b), onChange)
		if err != nil {
			// One source that cannot be watched makes the set incomplete, and
			// reporting success would leave the caller believing it will hear
			// about sources it never will.
			stopAll(stops)

			return nil, err
		}

		stops = append(stops, stop)
	}

	return stops, nil
}

// beginWatch hands Close a watch's stop, refusing the watch if the Store
// closed while it was being set up. It then checks once, because a watch says
// nothing of a change made between the last load and its own start. Waiting for
// the settle interval first could land in the middle of a later change.
func (s *store) beginWatch(check, stop func()) (func(), error) {
	stopOnce, ok := s.life.track(stop)
	if !ok {
		stop()

		return nil, ErrStoreClosed
	}

	check()

	return stopOnce, nil
}

// watchInterval decides the poll cadence a backend is watched at.
//
// When the caller left the default, a backend may declare its own cadence
// through [PollIntervalHinter] — a remote store where every poll is a billed
// call wants minutes, not the 2-second default suited to a local file. An
// explicit [WithPollInterval] always wins, including one of exactly 2 seconds,
// which is why it is recorded as set rather than compared with the default.
func (s *store) watchInterval(cfg watchConfig, b WatchableBackend) time.Duration {
	if cfg.intervalSet {
		return cfg.interval
	}

	if hinter, ok := b.(PollIntervalHinter); ok {
		if hinted := hinter.PollInterval(); hinted > 0 {
			return hinted
		}
	}

	return cfg.interval
}

// watchedPaths lists the paths of file-backed sources, for an injected watcher
// that expects them.
func (s *store) watchedPaths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []string

	for _, b := range s.backends {
		if p, ok := b.(WatchPathReporter); ok {
			if path, exists := p.WatchPath(); exists {
				out = append(out, path)
			}
		}
	}

	return out
}

func stopAll(stops []func()) {
	for _, stop := range stops {
		stop()
	}
}

// WatchOption configures watching.
type WatchOption func(*watchConfig)

type watchConfig struct {
	interval    time.Duration
	intervalSet bool
	settle      time.Duration
	// settleSet records that the caller chose a window, so an injected watcher
	// can default to none without overriding an explicit choice.
	settleSet bool
	watcher   Watcher
}

// WithPollInterval sets how often a polling watcher checks for changes.
func WithPollInterval(d time.Duration) WatchOption {
	return func(c *watchConfig) {
		c.interval = d
		c.intervalSet = true
	}
}

// WithSettleInterval sets how long a burst of foreign changes is allowed to
// settle before the Store reloads.
//
// A logical configuration change is not always one filesystem event: a deploy
// replacing two overlays produces two, and nothing in the filesystem says they
// were meant as one. Waiting for the burst to settle turns them into a single
// reload, and a single notification.
//
// Zero disables settling, reloading on each report. Tests driving an injected
// watcher usually want that, so the trigger and the reload stay in step
// without waiting on a timer.
//
// This does not make a multi-file change atomic. Writes spaced further apart
// than the window are still seen as separate changes — the guarantee belongs
// to whoever writes the files, by writing them atomically or by keeping
// settings that change together in one file.
func WithSettleInterval(d time.Duration) WatchOption {
	return func(c *watchConfig) { c.settle, c.settleSet = d, true }
}

// WithWatcher supplies a watcher, mainly so tests can drive change detection
// deterministically instead of waiting on a real filesystem.
func WithWatcher(w Watcher) WatchOption {
	return func(c *watchConfig) { c.watcher = w }
}

// watchableBackends returns the backends that can report their own changes.
//
// Asked by interface rather than by concrete type. Reaching into *fileBackend
// for its path and filesystem meant only a backend defined in this package
// could ever be watched, and a consumer supplying its own — the one thing
// WithBackend exists for — was silently omitted while Watch reported success.
func (s *store) watchableBackends() []WatchableBackend {
	// Same reason as Sources: AddLayer reassigns s.backends under the lock.
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []WatchableBackend

	for _, b := range s.backends {
		if w, ok := b.(WatchableBackend); ok {
			out = append(out, w)
		}
	}

	return out
}

// flatten collects every layer in precedence order, discarding which backend
// produced it. The pairing matters when rebuilding after a write; merging only
// needs the order.
func flatten(loaded []backendLayers) []Layer {
	var flat []Layer
	for _, bl := range loaded {
		flat = append(flat, bl.layers...)
	}

	return flat
}

// anyConstrained reports whether any loaded backend carries a source constraint.
func anyConstrained(loaded []backendLayers) bool {
	for _, bl := range loaded {
		if innerHasConstraint(bl.backend) {
			return true
		}
	}

	return false
}
