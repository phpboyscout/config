package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitlab.com/phpboyscout/go/errors"
)

func storeOver(t *testing.T, opts ...StoreOption) *Store {
	t.Helper()

	s, err := NewStore(context.Background(), opts...)
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func fileHolding(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "app.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func mustApply(t *testing.T, s *Store, changes ...Change) {
	t.Helper()

	if _, err := s.Apply(context.Background(), changes...); err != nil {
		t.Fatal(err)
	}
}

func wantInts(t *testing.T, name string, s *Store, want map[string]int) {
	t.Helper()

	for key, value := range want {
		if got := s.View().GetInt(key); got != value {
			t.Errorf("%s store: %s = %d, want %d", name, key, got, value)
		}
	}
}

func TestNested_APromotionStaysPublished(t *testing.T) {
	t.Parallel()

	for name, wrap := range map[string]func(t *testing.T, inner *Store) Backend{
		"nested": func(_ *testing.T, inner *Store) Backend {
			return Nested(inner, "inner", NestedPromotable)
		},
		"two deep": func(t *testing.T, inner *Store) Backend {
			middle := storeOver(t, WithBackend(Nested(inner, "inner", NestedPromotable)))

			return Nested(middle, "middle", NestedPromotable)
		},
		"filtered": func(_ *testing.T, inner *Store) Backend {
			return Filtered(Nested(inner, "inner", NestedPromotable), Deny("secret"))
		},
		"constrained": func(_ *testing.T, inner *Store) Backend {
			return Constrained(Nested(inner, "inner", NestedPromotable), Forbid("secret"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			shared, own := fileHolding(t, "a: 1\n"), fileHolding(t, "b: 1\n")
			inner := storeOver(t, WithFiles(OS(), shared))
			outer := storeOver(t, WithBackend(wrap(t, inner)), WithFiles(OS(), own))

			told := 0

			inner.AddObserverFunc(func(Observed) error {
				told++

				return nil
			})

			mustApply(t, outer, Set("a", 2, To(shared)))
			wantInts(t, "inner", inner, map[string]int{"a": 2})

			mustApply(t, outer, Set("b", 2))
			wantInts(t, "outer", outer, map[string]int{"a": 2, "b": 2})

			mustApply(t, outer, Set("a", 3, To(shared)))
			wantInts(t, "inner", inner, map[string]int{"a": 3})

			if told != 0 {
				t.Errorf("the inner store's observers ran %d times during the outer store's writes", told)
			}

			for range 2 {
				if err := inner.Reload(context.Background()); err != nil {
					t.Fatal(err)
				}
			}

			if told != 1 {
				t.Errorf("the inner store's observers ran %d times over two reloads, want once", told)
			}
		})
	}
}

func TestNested_ObserversHearOfAPromotionOnTheInnerStoresNextWrite(t *testing.T) {
	t.Parallel()

	shared := fileHolding(t, "a: 1\n")
	inner := storeOver(t, WithFiles(OS(), shared))
	outer := storeOver(t, WithBackend(Nested(inner, "inner", NestedPromotable)))

	told := 0

	inner.AddObserverFunc(func(Observed) error {
		told++

		return nil
	})

	mustApply(t, outer, Set("a", 2, To(shared)))
	// The same value, so only the promotion is news.
	mustApply(t, inner, Set("a", 2))

	if told != 1 {
		t.Errorf("the inner store's observers ran %d times after its own write, want once", told)
	}

	if err := inner.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}

	if told != 1 {
		t.Errorf("the inner store's observers ran %d times after a reload, want still once", told)
	}
}

func TestNested_APromotionPutBackIsNoNewsToTheInnerStore(t *testing.T) {
	t.Parallel()

	shared := fileHolding(t, "a: 1\n")
	inner := storeOver(t, WithFiles(OS(), shared))
	outer := storeOver(t, WithBackend(Nested(inner, "inner", NestedPromotable)))

	inner.AddObserverFunc(func(Observed) error {
		t.Error("the inner store's observers ran, though its values are what they last knew")

		return nil
	})

	mustApply(t, outer, Set("a", 2, To(shared)))
	mustApply(t, outer, Set("a", 1, To(shared)))

	if err := inner.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// interrupted is a source whose commit does something else first.
type interrupted struct {
	accountable

	during func() error
}

func (i interrupted) Prepare(context.Context, []Edit) (Pending, error) { return i, nil }
func (i interrupted) Commit(context.Context) error                     { return i.during() }

func TestNested_APromotionThatIsRolledBackIsNeverPublished(t *testing.T) {
	t.Parallel()

	shared := fileHolding(t, "a: 1\n")
	inner := storeOver(t, WithFiles(OS(), shared))
	refused := errors.New("refused")
	outer := storeOver(t,
		WithBackend(Nested(inner, "inner", NestedPromotable)),
		WithBackend(accountable{name: "z", discards: new(int), commitErr: refused}))

	if _, err := outer.Apply(context.Background(), Set("a", 2, To(shared)), Set("z.x", 2)); !errors.Is(err, refused) {
		t.Fatalf("Apply() err = %v, want refused", err)
	}

	wantInts(t, "inner", inner, map[string]int{"a": 1})
	wantInts(t, "outer", outer, map[string]int{"a": 1})
	mustApply(t, inner, Set("a", 3))
}

// opaque is a decorator from outside this package, which can't say that what it
// wraps is a store. The inner one isn't locked for an outer write through it.
type opaque struct{ WritableBackend }

func TestNested_AnOuterWriteHoldsTheInnerStore(t *testing.T) {
	t.Parallel()

	shared := fileHolding(t, "a: 1\n")
	inner := storeOver(t, WithFiles(OS(), shared))
	middle := storeOver(t, WithBackend(Nested(inner, "inner", NestedPromotable)))
	outer := storeOver(t,
		WithBackend(Nested(middle, "middle", NestedPromotable)),
		WithBackend(interrupted{
			accountable: accountable{name: "z", discards: new(int)},
			during: func() error {
				for name, s := range map[string]*Store{"inner": inner, "middle": middle} {
					if s.state().mu.TryLock() {
						s.state().mu.Unlock()
						t.Errorf("the %s store could be written to during the outer store's write", name)
					}
				}

				return nil
			},
		}))

	mustApply(t, outer, Set("a", 2, To(shared)), Set("z.x", 2))
	mustApply(t, middle, Set("b", 1, To(shared)))
	mustApply(t, inner, Set("a", 3))
}

func TestNested_APromotionOverAnInnerStoreThatMoved(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		during func(inner *Store, shared string) error
		want   map[string]int
	}{
		"by its own write": {
			during: func(inner *Store, _ string) error {
				_, err := inner.Apply(context.Background(), Set("c", 5))

				return err
			},
			want: map[string]int{"a": 2, "c": 5},
		},
		"by reading somebody else's": {
			during: func(inner *Store, shared string) error {
				if err := os.WriteFile(shared, []byte("a: 7\nc: 6\n"), 0o600); err != nil {
					return err
				}

				return inner.Reload(context.Background())
			},
			want: map[string]int{"a": 7, "c": 6},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			shared := fileHolding(t, "a: 1\nc: 1\n")
			inner := storeOver(t, WithFiles(OS(), shared))
			outer := storeOver(t,
				WithBackend(opaque{Nested(inner, "inner", NestedPromotable).(WritableBackend)}),
				WithBackend(interrupted{
					accountable: accountable{name: "z", discards: new(int)},
					during:      func() error { return tt.during(inner, shared) },
				}))

			mustApply(t, outer, Set("a", 2, To(shared)), Set("z.x", 2))
			wantInts(t, "inner", inner, tt.want)

			// The outer store hasn't read what moved, so it may not write over it.
			_, err := outer.Apply(context.Background(), Set("c", 9, To(shared)))
			if !errors.Is(err, ErrConflict) {
				t.Errorf("Apply() err = %v, want ErrConflict", err)
			}

			if err := outer.Reload(context.Background()); err != nil {
				t.Fatal(err)
			}

			wantInts(t, "outer", outer, tt.want)
			mustApply(t, outer, Set("c", 9, To(shared)))
		})
	}
}

// scripted is an inner source that counts its reads and gives the answer it is
// told to.
type scripted struct {
	accountable

	reads *int
	load  *func() ([]Layer, error)
}

func (s scripted) Load(context.Context, []Layer) ([]Layer, error) {
	*s.reads++

	return (*s.load)()
}

func (s scripted) Prepare(_ context.Context, edits []Edit) (Pending, error) {
	return scriptedWrite{accountable: s.accountable, layers: s.holding(map[string]any{"a": edits[0].Value})}, nil
}

func (s scripted) holding(values map[string]any) []Layer {
	return []Layer{{Source: Source{Kind: SourceFile, Name: s.name, Writable: true}, Values: values}}
}

type scriptedWrite struct {
	accountable

	layers []Layer
}

func (w scriptedWrite) Layers() []Layer { return w.layers }

func TestNested_APromotionReadsTheInnerSourceAgainOnlyIfItsStoreMoved(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		moves     bool
		again     func(s scripted) ([]Layer, error)
		reads     int
		want      map[string]int
		unadopted bool
	}{
		"it hasn't": {
			again: func(s scripted) ([]Layer, error) { return s.holding(map[string]any{"a": 9}), nil },
			want:  map[string]int{"a": 2},
		},
		"it has": {
			moves: true,
			again: func(s scripted) ([]Layer, error) { return s.holding(map[string]any{"a": 9}), nil },
			reads: 1,
			want:  map[string]int{"a": 9},
		},
		"it has, and can't be read": {
			moves: true,
			again: func(scripted) ([]Layer, error) { return nil, errors.New("unreachable") },
			reads: 1,
			want:  map[string]int{"a": 2},
		},
		"it has, and holds what can't be used": {
			moves:     true,
			again:     func(s scripted) ([]Layer, error) { return s.holding(map[string]any{"a": 9, "A": 8}), nil },
			reads:     1,
			want:      map[string]int{"a": 1},
			unadopted: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var load func() ([]Layer, error)

			source := scripted{accountable: accountable{name: "source", discards: new(int)}, reads: new(int), load: &load}
			load = func() ([]Layer, error) { return source.holding(map[string]any{"a": 1}), nil }

			inner := storeOver(t, WithBackend(source))
			during := func() error {
				if tt.moves {
					if err := inner.AddLayer(context.Background(), "moved", strings.NewReader("m: 1\n")); err != nil {
						return err
					}
				}

				*source.reads = 0
				load = func() ([]Layer, error) { return tt.again(source) }

				return nil
			}
			outer := storeOver(t,
				WithBackend(opaque{Nested(inner, "inner", NestedPromotable).(WritableBackend)}),
				WithBackend(interrupted{accountable: accountable{name: "z", discards: new(int)}, during: during}))

			mustApply(t, outer, Set("a", 2, To("source")), Set("z.x", 2))
			wantInts(t, "inner", inner, tt.want)

			if *source.reads != tt.reads {
				t.Errorf("the source was read %d times after the write, want %d", *source.reads, tt.reads)
			}

			if got := inner.state().unadopted["source"]; got != tt.unadopted {
				t.Errorf("unadopted = %v, want %v", got, tt.unadopted)
			}
		})
	}
}
