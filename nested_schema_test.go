package config

import (
	"os"
	"slices"
	"strings"
	"testing"

	"gitlab.com/phpboyscout/go/errors"
)

func levelSchema(t *testing.T) Schema {
	t.Helper()

	schema, err := NewSchema(WithStructSchema(struct {
		Level string `config:"level" enum:"info,debug"`
		Mode  string `config:"mode" enum:"on,off"`
	}{}))
	if err != nil {
		t.Fatal(err)
	}

	return schema
}

func TestNested_AWriteMustSatisfyTheInnerStore(t *testing.T) {
	t.Parallel()

	for name, wrap := range map[string]func(t *testing.T, inner *Store) Backend{
		"nested": func(_ *testing.T, inner *Store) Backend {
			return Nested(inner, "inner", NestedPromotable)
		},
		"two deep": func(t *testing.T, inner *Store) Backend {
			return Nested(storeOver(t, WithBackend(Nested(inner, "inner", NestedPromotable))), "middle", NestedPromotable)
		},
		"filtered": func(_ *testing.T, inner *Store) Backend {
			return Filtered(Nested(inner, "inner", NestedPromotable), Deny("secret"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			path := fileHolding(t, "level: info\n")
			inner := storeOver(t, WithFiles(OS(), path), WithSchema(levelSchema(t)))
			outer := storeOver(t, WithBackend(wrap(t, inner)))

			_, err := outer.Apply(t.Context(), Set("level", "loud", To(path)))
			if !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), "inner → ") {
				t.Fatalf("Apply error = %v, want ErrInvalidConfig from the inner store", err)
			}

			if held, _ := os.ReadFile(path); string(held) != "level: info\n" {
				t.Errorf("the refused write left %q", held)
			}

			mustApply(t, outer, Set("level", "debug", To(path)))

			if err := inner.Reload(t.Context()); err != nil {
				t.Errorf("inner reload: %v", err)
			}

			if got := inner.View().GetString("level"); got != "debug" {
				t.Errorf("level = %q, want debug", got)
			}
		})
	}
}

func TestNested_AWriteMustSatisfyTheInnerStoresConstraints(t *testing.T) {
	t.Parallel()

	path := fileHolding(t, "level: info\n")
	inner := storeOver(t, WithBackend(Constrained(NewFileBackend(OS(), path), MustMatch(levelSchema(t)))))
	outer := storeOver(t, WithBackend(Nested(inner, "inner", NestedPromotable)))

	_, err := outer.Apply(t.Context(), Set("level", "loud", To(path)))
	if !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), "inner → ") {
		t.Fatalf("Apply error = %v, want ErrInvalidConfig from the inner store", err)
	}

	if held, _ := os.ReadFile(path); string(held) != "level: info\n" {
		t.Errorf("the refused write left %q", held)
	}

	mustApply(t, outer, Set("level", "debug", To(path)))
}

func TestNested_AWriteMayRepairAnInvalidInnerStore(t *testing.T) {
	t.Parallel()

	path := fileHolding(t, "level: loud\nmode: maybe\n")

	inner, err := NewStore(t.Context(), WithFiles(OS(), path), WithSchema(levelSchema(t)))
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewStore error = %v, want ErrInvalidConfig", err)
	}

	outer := storeOver(t, WithBackend(Nested(inner, "inner", NestedPromotable)))

	mustApply(t, outer, Set("level", "info", To(path)))
	mustApply(t, outer, Set("mode", "on", To(path)))
}

func TestNested_AnotherInnerFileCountsTowardsItsSchema(t *testing.T) {
	t.Parallel()

	schema, err := NewSchema(WithStructSchema(struct {
		Level string `config:"level" validate:"required"`
	}{}))
	if err != nil {
		t.Fatal(err)
	}

	base, overlay := fileHolding(t, "level: info\n"), fileHolding(t, "level: debug\n")
	inner := storeOver(t, WithFiles(OS(), base, overlay), WithSchema(schema))
	outer := storeOver(t, WithBackend(Nested(inner, "inner", NestedPromotable)))

	mustApply(t, outer, Remove("level", To(overlay)))

	if _, err := outer.Apply(t.Context(), Remove("level", To(base))); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("Apply error = %v, want ErrInvalidConfig once no file has the key", err)
	}
}

func TestNested_AWriteToTheSecondInnerFileIsJudgedThere(t *testing.T) {
	t.Parallel()

	base, overlay := fileHolding(t, "level: info\n"), fileHolding(t, "level: debug\n")
	inner := storeOver(t, WithFiles(OS(), base, overlay), WithSchema(levelSchema(t)))
	outer := storeOver(t, WithBackend(Nested(inner, "inner", NestedPromotable)))

	if _, err := outer.Apply(t.Context(), Set("level", "loud", To(overlay))); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("Apply error = %v, want ErrInvalidConfig", err)
	}
}

func TestNested_AWriteToTwoInnerFilesIsJudgedInEach(t *testing.T) {
	t.Parallel()

	for _, overlayFirst := range []bool{true, false} {
		base, overlay := fileHolding(t, "level: info\n"), fileHolding(t, "level: debug\n")
		inner := storeOver(t, WithFiles(OS(), base, overlay), WithSchema(levelSchema(t)))
		outer := storeOver(t, WithBackend(Nested(inner, "inner", NestedPromotable)))

		changes := []Change{Set("mode", "on", To(base)), Set("level", "loud", To(overlay))}
		if overlayFirst {
			slices.Reverse(changes)
		}

		if _, err := outer.Apply(t.Context(), changes...); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("overlay first %v: Apply error = %v, want ErrInvalidConfig", overlayFirst, err)
		}
	}
}

func TestNested_ARefusedWriteDiscardsWhatItStaged(t *testing.T) {
	t.Parallel()

	schema, err := NewSchema(WithStructSchema(struct {
		A string `config:"a" enum:"on,off"`
	}{}))
	if err != nil {
		t.Fatal(err)
	}

	source := scripted{accountable: accountable{name: "source", discards: new(int)}, reads: new(int)}
	load := func() ([]Layer, error) { return source.holding(map[string]any{"a": "on"}), nil }
	source.load = &load

	inner := storeOver(t, WithBackend(source), WithSchema(schema))
	outer := storeOver(t, WithBackend(Nested(inner, "inner", NestedPromotable)))

	if _, err := outer.Apply(t.Context(), Set("a", "loud", To("source"))); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Apply() err = %v, want ErrInvalidConfig", err)
	}

	if *source.discards != 1 {
		t.Errorf("the staged write was discarded %d times, want once", *source.discards)
	}
}
