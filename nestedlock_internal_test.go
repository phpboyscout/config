package config

import (
	"context"
	"slices"
	"testing"
)

func TestHoldNested_EveryOuterStoreLocksInTheSameOrder(t *testing.T) {
	t.Parallel()

	first, second := fileHolding(t, "a: 1\n"), fileHolding(t, "a: 1\n")
	older := storeOver(t, WithFiles(OS(), first))
	newer := storeOver(t, WithFiles(OS(), second))

	for _, nested := range [][]*Store{{older, newer}, {newer, older}} {
		outer := storeOver(t,
			WithBackend(Nested(nested[0], "one", NestedPromotable)),
			WithBackend(Nested(nested[1], "two", NestedPromotable)))

		for _, files := range [][]string{{first, second}, {second, first}} {
			plan, err := outer.Plan(Set("a", 2, To(files[0])), Set("a", 2, To(files[1])))
			if err != nil {
				t.Fatal(err)
			}

			ctx, release := outer.state().holdNested(t.Context(), plan)
			release()

			held, _ := ctx.Value(heldStores{}).([]*store)
			if !slices.Equal(held, []*store{newer.state(), older.state()}) {
				t.Errorf("nested %v, written %v: not locked newest first", nested, files)
			}
		}
	}
}

func TestLockUnlessHeld_LocksAStoreNoWriteHolds(t *testing.T) {
	t.Parallel()

	s := storeOver(t, WithFiles(OS(), fileHolding(t, "a: 1\n"))).state()

	unlock := s.lockUnlessHeld(t.Context())
	if s.mu.TryLock() {
		t.Error("not locked")
	}

	unlock()

	if !s.mu.TryLock() {
		t.Fatal("not unlocked")
	}

	defer s.mu.Unlock()

	s.lockUnlessHeld(context.WithValue(t.Context(), heldStores{}, []*store{s}))()
}

func TestLockUnlessHeld_LocksAStoreAWriteToOthersDoesNotHold(t *testing.T) {
	t.Parallel()

	s := storeOver(t, WithFiles(OS(), fileHolding(t, "a: 1\n"))).state()
	other := storeOver(t, WithFiles(OS(), fileHolding(t, "a: 1\n"))).state()

	defer s.lockUnlessHeld(context.WithValue(t.Context(), heldStores{}, []*store{other}))()

	if s.mu.TryLock() {
		t.Error("not locked")
	}
}

func TestHoldNested_AWriteThatNestsNothingKeepsWhatIsHeld(t *testing.T) {
	t.Parallel()

	file := fileHolding(t, "a: 1\n")
	inner := storeOver(t, WithFiles(OS(), file))
	outer := storeOver(t, WithBackend(Nested(inner, "inner", NestedPromotable)))
	plain := storeOver(t, WithFiles(OS(), fileHolding(t, "a: 1\n")))

	through, err := outer.Plan(Set("a", 2, To(file)))
	if err != nil {
		t.Fatal(err)
	}

	beside, err := plain.Plan(Set("a", 2))
	if err != nil {
		t.Fatal(err)
	}

	ctx, release := outer.state().holdNested(t.Context(), through)
	defer release()

	ctx, releaseNone := plain.state().holdNested(ctx, beside)
	defer releaseNone()

	if held, _ := ctx.Value(heldStores{}).([]*store); !slices.Contains(held, inner.state()) {
		t.Error("the context no longer says the inner store is held")
	}
}
