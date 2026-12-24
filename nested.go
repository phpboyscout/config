package config

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"gitlab.com/phpboyscout/go/errors"
)

// Composition errors.
var (
	// ErrCyclicStore is returned when composing stores would put one store into
	// the graph twice — whether or not that closes a cycle. See [Nested].
	ErrCyclicStore = errors.NewSentinel("config.cyclic_store", "config: store is already present in this graph")

	// ErrDuplicateLayer is returned when two layers in a composed store are
	// indistinguishable: equal in kind, name and document, so nothing can tell
	// them apart. See [Nested].
	ErrDuplicateLayer = errors.NewSentinel("config.duplicate_layer", "config: two layers in the composed store are indistinguishable")
)

// NestedOption configures a nested store. See [NestedPromotable].
type NestedOption func(*nestedConfig)

type nestedConfig struct{ promotable bool }

// NestedPromotable makes a nested store's writable layers valid targets for an
// explicitly named write, without making them candidates for routing.
//
// Without it a nested store is read-only: its layers are read and merged, and a
// write never lands in one. That is the safe default and the usual case — a
// shared organisational base, a team default.
//
// With it, a write that names an inner layer with [To] reaches it, while an
// unpinned write still never does. The asymmetry is the point. Routing prefers
// a writable layer that already defines the key, so a routable nested store
// would mean an ordinary project-scoped edit walking past the project's own file
// and rewriting the shared config every other consumer inherits. Promotion has
// to be deliberate, and naming the target is what makes it so.
func NestedPromotable(c *nestedConfig) { c.promotable = true }

// Nested makes a [Store] a backend of another Store, so one configuration can
// carry another's layers as its own.
//
// The inner store's layers pass through as a contiguous block at the position
// this backend is declared, each keeping its own [Source]. Provenance therefore
// survives the join — a value from the inner store is reported as coming from
// the file it came from, not from the aggregate — and precedence stays exactly
// what the two stores' declaration orders say it is, with nothing interleaved.
//
// The id names this aggregate in errors. It is not a layer name, because an
// aggregate contributes no layer of its own.
//
// A nested store is read-only unless [NestedPromotable] is passed.
//
// Composition forms a tree: a store may appear at most once in a graph, and
// nesting one already reachable is [ErrCyclicStore] at construction. Reads
// recurse to any depth.
//
// A store composed over another does not see writes made directly to the inner
// store until it next reloads. When the outer store is watching, that happens on
// the next tick; when it is not, call [Store.Reload].
func Nested(s *Store, id string, opts ...NestedOption) Backend {
	cfg := nestedConfig{}
	for _, opt := range opts {
		opt(&cfg)
	}

	n := &nested{inner: &storeRef{s.state()}, id: id, promotable: cfg.promotable}
	if cfg.promotable {
		// Writability is a type, not a flag, for the same reason it is on
		// Backend: a read-only aggregate that implemented Prepare would be
		// handed a synthesised writable target by sourceOrder, and a write
		// aimed at a store nobody said could be written to would be routed
		// somewhere it can never land.
		return &nestedWritable{nested: n}
	}

	return n
}

// nested is a Store presented as a Backend.
type nested struct {
	inner      *storeRef
	id         string
	promotable bool

	// version is the inner store's snapshot version at the last Load, so the
	// watch bridge can notice the inner store publishing without registering a
	// callback across the store boundary.
	mu      sync.RWMutex
	version uint64
	guard   leakGuard
	sources []Source
}

func (n *nested) ID() string { return n.id }

// pinOnlyLayers reports whether this backend's layers may be named but never
// routed at. Satisfied by both aggregate types — nestedWritable embeds *nested
// — so the Store asks the behaviour rather than the concrete type, which is
// what stopped working the moment promotable became a second type.
func (n *nested) pinOnlyLayers() bool { return n.promotable }

// Capabilities are the inner store's, reduced to what composition can promise.
//
// Sensitive is true if ANY inner backend is. It answers for the aggregate as a
// whole; which of its layers are sensitive is sensitiveLayer's to say, because
// a plain layer taken for a sensitive one is a place the leak guard lets a
// secret be written.
//
// It reads the inner store's snapshot, so that asking never waits for its lock.
//
// AtomicMultiKey is always false. A write spanning the outer store and an inner
// one spans two stores; nothing can make that indivisible, so it is declared
// rather than pretended.
func (n *nested) Capabilities() Capabilities {
	var caps Capabilities

	for _, bl := range n.inner.published() {
		inner := bl.backend.Capabilities()
		caps.Sensitive = caps.Sensitive || inner.Sensitive
		caps.NativeWatch = caps.NativeWatch || inner.NativeWatch
		caps.PreservesComments = caps.PreservesComments || inner.PreservesComments
	}

	caps.AtomicMultiKey = false

	return caps
}

// Load contributes the inner store's layers.
//
// It reads the inner store's current snapshot rather than reloading it. The
// inner store refreshes itself — on its own Reload, its own Apply, or its own
// watch — and reloading it from here would notify its observers on the outer
// store's schedule and could fail outright when called from inside one.
func (n *nested) Load(_ context.Context, _ []Layer) ([]Layer, error) {
	// Serving the inner's last snapshot forever would freeze this source
	// without a word. Failing the load keeps the outer's last good
	// configuration and reports why. Spec 0013 D12.
	if n.inner.isClosed() {
		return nil, fmt.Errorf("%w: nested store %q", ErrStoreClosed, n.id)
	}

	snap := n.inner.Snapshot()
	if snap == nil {
		return nil, nil
	}

	n.observe(snap)

	out := make([]Layer, 0, len(snap.state().layers))

	for _, l := range snap.state().layers {
		out = append(out, Layer{Source: n.presented(l.Source), Values: cloneMap(l.Values)})
	}

	return out, nil
}

// observe records the inner snapshot this aggregate's layers come from.
func (n *nested) observe(snap *Snapshot) {
	var sources []Source

	for _, bl := range snap.state().loaded {
		for _, src := range bl.sources() {
			sources = append(sources, n.presented(src))
		}
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	n.version, n.guard, n.sources = snap.Version(), snap.state().guard, sources
}

// innerSources is every source of the inner store in precedence order, files that
// aren't there yet included.
func (n *nested) innerSources() []Source {
	n.mu.RLock()
	defer n.mu.RUnlock()

	return n.sources
}

// presented is an inner layer's source as this aggregate contributes it.
//
// A nested layer is never a routing candidate. Writable says whether a layer CAN
// be written to, and routing walks exactly the writable ones, so clearing it for
// a read-only nested store is what keeps an ordinary write forking into the
// outer store's own layers instead of rewriting the shared configuration beneath
// it.
func (n *nested) presented(source Source) Source {
	if !n.promotable {
		source.Writable = false
	}

	return source
}

// sensitiveLayer reports whether one of this aggregate's layers is sensitive in
// the inner store.
func (n *nested) sensitiveLayer(source Source) bool {
	n.mu.RLock()
	defer n.mu.RUnlock()

	for inner := range n.guard.sensitive {
		if n.presented(inner) == source {
			return true
		}
	}

	return false
}

// withheldSensitive reports the sensitive paths filters inside the inner store
// are hiding. Without it an outer write of one would land in a plain layer.
func (n *nested) withheldSensitive() []string {
	n.mu.RLock()
	defer n.mu.RUnlock()

	return slices.Sorted(maps.Keys(n.guard.withheld))
}

// innerVersion reports the inner store's snapshot version as of the last Load.
func (n *nested) innerVersion() uint64 {
	n.mu.RLock()
	defer n.mu.RUnlock()

	return n.version
}

// Watch reports when the inner store's configuration may have moved.
//
// Two things can move it, and only one of them travels the inner store's own
// watch: a foreign change to one of its sources, and the inner store's own
// Apply — which deliberately never reaches a watcher, because a store's writes
// must not come back round through one.
//
// So this polls the inner store's snapshot version alongside. That costs an
// atomic load per tick and, crucially, registers no callback across the store
// boundary: the notification travels the OUTER store's own watch path, on its
// own goroutine, exactly as a file change would. A cross-store observer chain
// would sit outside what ErrWriteFromObserver is built to catch.
//
// The version increments on every publish, changed or not, so a tick can cost a
// reload that resolves to "nothing moved" and notifies nobody. Wasteful, never
// wrong.
func (n *nested) Watch(ctx context.Context, interval time.Duration, onChange func()) (func(), error) {
	if interval <= 0 {
		interval = DefaultPollInterval
	}

	ctx, cancel := context.WithCancel(ctx)
	ticker := time.NewTicker(interval)

	go func() {
		defer ticker.Stop()

		reportedClosed := false

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// Once, so the outer reloads and reports the closed inner
				// rather than waiting for someone to call Reload.
				if n.inner.isClosed() {
					if !reportedClosed {
						reportedClosed = true

						onChange()
					}

					continue
				}

				snap := n.inner.Snapshot()
				if snap == nil {
					continue
				}

				if snap.Version() != n.innerVersion() {
					onChange()
				}
			}
		}
	}()

	var once sync.Once

	return func() { once.Do(cancel) }, nil
}

// storeHolder is a backend that is, or decorates, a nested Store. A type
// assertion on *nested would miss the promotable variant and every decorator.
type storeHolder interface {
	nestedStore() *store
}

func (n *nested) nestedStore() *store { return n.inner.store }

// nestedStores reports the stores reachable through a backend, including the
// one it wraps, so composition can be checked for a store appearing twice.
func nestedStores(b Backend) []*store {
	inner := innerNestedStore(b)
	if inner == nil {
		return nil
	}

	out := []*store{inner}
	for _, bl := range inner.published() {
		out = append(out, nestedStores(bl.backend)...)
	}

	return out
}

// ensureTree rejects a set of backends that would put one store into the graph
// more than once.
//
// Stricter than refusing cycles: a store appearing twice is not a cycle and
// resolves perfectly well for reads, but it would contribute its layers twice at
// two different precedences, so every value in it would be shadowed by a copy of
// itself and provenance would name a layer that occurs more than once in the
// order. Enforcement is identity alone, which leaves no room for a reachability
// analysis to be subtly wrong.
func ensureTree(self *store, backends []Backend) error {
	seen := map[*store]bool{self: true}

	for _, b := range backends {
		for _, s := range nestedStores(b) {
			if seen[s] {
				return fmt.Errorf("%w: %q", ErrCyclicStore, b.ID())
			}

			seen[s] = true
		}
	}

	return nil
}

// ensureDistinctLayers rejects a layer set containing two indistinguishable
// sources.
//
// Equal in kind, name and document means nothing downstream can tell them
// apart: the routing index is keyed by Source, so one layer's values silently
// overwrite the other's, and shadow detection compares sources for equality. The
// observable result is a wrong plan — a key defined only in the hidden copy is
// invisible to shadow detection, so a write is reported as effective when it is
// not.
//
// Two stores pointed at one file is a composition mistake, and the same file
// resolved twice at two precedences is not something to resolve silently.
func ensureDistinctLayers(loaded []backendLayers) error {
	seen := map[Source]bool{}

	for _, bl := range loaded {
		for _, src := range bl.sources() {
			if seen[src] {
				return fmt.Errorf("%w: %q appears twice", ErrDuplicateLayer, src)
			}

			seen[src] = true
		}
	}

	return nil
}

// nestedWritable is a promotable aggregate: its inner layers can receive a
// write that names them, and never one that merely routes.
type nestedWritable struct{ *nested }

// claim finds the inner backend behind each edit and respells its path, refusing
// what the inner store would refuse to write itself.
func (n *nestedWritable) claim(ctx context.Context, edits []Edit) (map[Source]Backend, []Edit, error) {
	defer n.inner.lockUnlessHeld(ctx)()

	inner := routes{owners: backendBySource(n.inner.loaded)}
	respelt := make([]Edit, len(edits))

	for i, edit := range edits {
		// The layer as the inner store knows it. The aggregate hands its own
		// copy upward unchanged when promotable, so the two agree.
		owner, ok := inner.owners[edit.Target]
		if !ok {
			return nil, nil, fmt.Errorf("%w: %s → %q is not a layer of the nested store",
				ErrInvalidTarget, n.id, edit.Target)
		}

		if err := n.inner.refuseUnadopted(owner.ID()); err != nil {
			return nil, nil, fmt.Errorf("%s → %w", n.id, err)
		}

		if inner.refuses(n.inner.current.Load(), edit.Target,
			Change{Path: edit.Path, Value: edit.Value, Remove: edit.Remove}) {
			return nil, nil, fmt.Errorf("%w: %q is denied by the filter on source %q",
				ErrInvalidTarget, edit.Path, edit.Target)
		}

		// The outer Store saw only the inner's folded keys, so only the inner
		// can say how its sources spell them.
		edit.Path = n.inner.respell(edit.Target, edit.Path)
		respelt[i] = edit
	}

	return inner.owners, respelt, nil
}

// Prepare routes each edit to the inner backend that owns the layer it names,
// and composes their staged writes into one.
//
// It delegates rather than reimplementing: the inner store already knows which
// backend produced which layer, and a second routing pass here could disagree
// with the first.
func (n *nestedWritable) Prepare(ctx context.Context, edits []Edit) (Pending, error) {
	// The inner's backends may hold clients it has already closed.
	if n.inner.isClosed() {
		return nil, fmt.Errorf("%w: nested store %q", ErrStoreClosed, n.id)
	}

	owners, respelt, err := n.claim(ctx, edits)
	if err != nil {
		return nil, err
	}

	grouped := map[string][]Edit{}
	keys := map[string][]string{}
	backends := map[string]WritableBackend{}
	order := []string{}

	for i, edit := range respelt {
		owner := owners[edit.Target]

		writable, ok := owner.(WritableBackend)
		if !ok {
			return nil, fmt.Errorf("%w: %s → %s", ErrNotWritable, n.id, owner.ID())
		}

		id := owner.ID()
		if _, seen := grouped[id]; !seen {
			order = append(order, id)

			backends[id] = writable
		}

		grouped[id] = append(grouped[id], edit)
		keys[id] = append(keys[id], edits[i].Path)
	}

	staged := make([]Pending, 0, len(order))

	for _, id := range order {
		p, err := backends[id].Prepare(ctx, grouped[id])
		if err != nil {
			discardEach(ctx, staged)

			return nil, fmt.Errorf("%s → %s: %w", n.id, id, err)
		}

		staged = append(staged, p)
	}

	if err := n.inner.validatePromotion(ctx, staged, order); err != nil {
		discardEach(ctx, staged)

		return nil, fmt.Errorf("%s → %w", n.id, err)
	}

	return &nestedPending{&nestedPendingRef{&nestedPendingState{aggregate: n, staged: staged, ids: order, keys: keys}}}, nil
}

var errNestedRollback = errors.New("undoing the nested write failed")

// nestedPending is the staged writes of one or more inner backends, presented
// as a single Pending.
//
// The two-phase protocol composes without modification, which is the payoff for
// Pending being an interface: each inner backend keeps its own conflict check
// and its own rollback, and this fans out to them in a fixed order so a failure
// names a stable set.
type nestedPending struct{ *nestedPendingRef }

type nestedPendingRef struct{ *nestedPendingState }

type nestedPendingState struct {
	aggregate *nestedWritable
	staged    []Pending
	ids       []string
	keys      map[string][]string // the paths written, by inner backend ID
	committed []Pending
}

// Layers is what the aggregate will contribute once committed: the inner
// store's layers, with the ones this write touched replaced by their staged
// versions.
func (p *nestedPending) Layers() []Layer {
	written := make(map[string]Pending, len(p.staged))
	for i, staged := range p.staged {
		written[p.ids[i]] = staged
	}

	snap := p.aggregate.inner.Snapshot()
	if snap == nil {
		return nil
	}

	var out []Layer

	for _, bl := range snap.state().loaded {
		layers := bl.layers
		if staged, ok := written[bl.backend.ID()]; ok {
			layers = staged.Layers()
		}

		for _, l := range layers {
			out = append(out, Layer{Source: l.Source, Values: cloneMap(l.Values)})
		}
	}

	return out
}

func (p *nestedPending) Verify(ctx context.Context) error {
	// The aggregate's own conflict trap, and it is not redundant with the inner
	// backends' checks.
	//
	// Each inner backend compares against the version IT captured, at the INNER
	// store's load. If the inner store reloaded after the outer store did — the
	// ordinary way it notices a foreign change — those versions are fresh, every
	// inner check passes, and the outer store's write lands on top of a change
	// it never saw. That is the lost update ErrConflict exists to prevent, and
	// it is invisible from inside the inner backends.
	//
	// So the aggregate compares the inner store's snapshot version against the
	// one recorded when this Store loaded it: the same version-at-Load rule the
	// whole family turns on, applied one level up.
	if snap := p.aggregate.inner.Snapshot(); snap != nil {
		if got := snap.Version(); got != p.aggregate.innerVersion() {
			return fmt.Errorf("%w: %s moved from version %d to %d since it was read",
				ErrConflict, p.aggregate.id, p.aggregate.innerVersion(), got)
		}
	}

	for i, staged := range p.staged {
		if err := staged.Verify(ctx); err != nil {
			return p.wrap(i, err)
		}
	}

	return nil
}

// Commit writes each inner backend's staged edits, undoing its own partial work
// if one of them fails.
//
// Rolling back here rather than leaving it to the Store is not belt-and-braces.
// commitAll rolls back the pendings that already SUCCEEDED and discards the rest,
// so a pending that fails midway is never asked to roll back — which is correct
// for a backend whose Commit is all-or-nothing, and wrong for this one, whose
// Commit is several. Without this, an aggregate spanning two inner backends
// would leave the first one's write in place and report failure.
func (p *nestedPending) Commit(ctx context.Context) error {
	for i, staged := range p.staged {
		err := staged.Commit(ctx)
		if err == nil {
			p.committed = append(p.committed, staged)

			continue
		}

		stuck := p.undo(ctx)
		if len(stuck) == 0 && !errors.Is(err, ErrPartialCommit) {
			// The outer store may yet fail to undo its own sources, and its
			// ErrPartialCommit then has to account for these.
			err = fmt.Errorf("%s → writing %s failed: %w", p.aggregate.id, sourceAndKeys(p.ids[i], p.keys), err)

			return accountFor(err, p.ids, i, nil, p.keys)
		}

		return fmt.Errorf("%s → %w", p.aggregate.id, partialCommit(err, p.ids, i, stuck, p.keys))
	}

	return nil
}

func (p *nestedPending) Rollback(ctx context.Context) error {
	stuck := p.undo(ctx)
	if len(stuck) == 0 {
		return nil
	}

	return fmt.Errorf("%s → %w", p.aggregate.id,
		accountFor(errNestedRollback, p.ids, len(p.ids), stuck, p.keys))
}

// undo rolls back every committed inner write, returning the ones it couldn't.
func (p *nestedPending) undo(ctx context.Context) map[string]error {
	stuck := map[string]error{}

	for i, committed := range slices.Backward(p.committed) {
		if err := undoing(ctx, committed.Rollback); err != nil {
			stuck[p.ids[i]] = err
		}
	}

	p.committed = nil

	return stuck
}

func (p *nestedPending) Discard(ctx context.Context) error {
	discardEach(ctx, p.staged)
	p.committed = nil

	return nil
}

// promoted tells every nested store in a committed write what was written
// through it. Called once the whole write has landed, so that nothing published
// has to be taken back.
func promoted(ctx context.Context, p Pending) {
	switch staged := p.(type) {
	case *filteredPending:
		promoted(ctx, staged.Pending)
	case *nestedPending:
		written := make(map[string]Pending, len(staged.staged))

		for i, inner := range staged.staged {
			promoted(ctx, inner)

			written[staged.ids[i]] = inner
		}

		aggregate := staged.aggregate
		if snap := aggregate.inner.adoptPromotion(ctx, written, aggregate.innerVersion()); snap != nil {
			aggregate.observe(snap)
		}
	}
}

// wrap names the path to the failure rather than only its leaf.
//
// A conflict two levels down is reported against a source the caller may never
// have heard of, and "config.yaml changed since it was read" is not actionable
// when the caller pinned a write at "global". The chain is the cost of
// unbounded depth, and stating it is what keeps that cost payable.
func (p *nestedPending) wrap(i int, err error) error {
	return fmt.Errorf("%s → %s: %w", p.aggregate.id, p.ids[i], err)
}

// discardEach abandons staged writes that will not be committed.
func discardEach(ctx context.Context, staged []Pending) {
	for _, p := range staged {
		_ = undoing(ctx, p.Discard)
	}
}
