package config

import (
	"cmp"
	"context"
	"slices"
	"sync/atomic"
)

// storesBorn counts the Stores constructed.
var storesBorn atomic.Uint64

// heldStores is the context key for the stores a write has already locked.
type heldStores struct{}

// holdNested locks every store beneath the backends a plan writes to, so none of
// them loads or writes through those backends until the write is over. The
// context it returns says which.
//
// Two outer stores can share inner ones, so the order has to be the same for
// everybody. Newest first is, and it agrees with taking the outer store's own
// lock before this: a store is always newer than the ones it nests.
//
// The caller must hold the lock.
func (s *store) holdNested(ctx context.Context, plan *Plan) (context.Context, func()) {
	owners := backendBySource(s.loaded)

	var held []*store

	for _, op := range plan.Operations {
		held = append(held, nestedStores(owners[op.Target])...)
	}

	if len(held) == 0 {
		return ctx, func() {}
	}

	slices.SortFunc(held, func(a, b *store) int { return cmp.Compare(b.born, a.born) })
	held = slices.Compact(held)

	for _, inner := range held {
		inner.mu.Lock()
	}

	return context.WithValue(ctx, heldStores{}, held), func() {
		for _, inner := range held {
			inner.mu.Unlock()
		}
	}
}

// lockUnlessHeld locks the Store and returns its unlock, or does nothing if the
// write ctx belongs to has it locked. A write reaches a store unlocked only
// through somebody else's decorator, which hides the nesting from holdNested.
func (s *store) lockUnlessHeld(ctx context.Context) (unlock func()) {
	if held, _ := ctx.Value(heldStores{}).([]*store); slices.Contains(held, s) {
		return func() {}
	}

	s.mu.Lock()

	return s.mu.Unlock
}
