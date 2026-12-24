package config_test

import (
	"context"
	"testing"

	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config"
)

// leakGuardFiles is a filesystem holding the inner and outer plain files.
func leakGuardFiles(t *testing.T) config.FS {
	t.Helper()

	fsys, err := config.Dir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"inner.yaml", "outer.yaml"} {
		if err := fsys.WriteFile(name, []byte("a: 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return fsys
}

func guardStore(t *testing.T, opts ...config.StoreOption) *config.Store {
	t.Helper()

	store, err := config.NewStore(context.Background(), opts...)
	if err != nil {
		t.Fatal(err)
	}

	return store
}

func TestLeakGuard_HoldsAcrossANestedStore(t *testing.T) {
	t.Parallel()

	hidden := config.Filtered(secretsBackend(), config.Deny("db.password"))
	section := map[string]any{"password": "leaked"}

	for name, tc := range map[string]struct {
		secrets config.Backend
		nesting []config.NestedOption
		depth   int
		change  config.Change
		refused bool
	}{
		"pinned at the plain inner layer": {
			secrets: secretsBackend(), nesting: []config.NestedOption{config.NestedPromotable}, depth: 1,
			change: config.Set("db.password", "leaked", config.To("inner.yaml")), refused: true,
		},
		"pinned two stores down": {
			secrets: secretsBackend(), nesting: []config.NestedOption{config.NestedPromotable}, depth: 2,
			change: config.Set("db.password", "leaked", config.To("inner.yaml")), refused: true,
		},
		"another key at the plain inner layer": {
			secrets: secretsBackend(), nesting: []config.NestedOption{config.NestedPromotable}, depth: 1,
			change: config.Set("a", 2, config.To("inner.yaml")),
		},
		"hidden inside a read-only store": {
			secrets: hidden, depth: 1, change: config.Set("db.password", "leaked"), refused: true,
		},
		"hidden two stores down": {
			secrets: hidden, depth: 2, change: config.Set("db.password", "leaked"), refused: true,
		},
		"hidden, inside a section": {
			secrets: hidden, depth: 1, change: config.Set("db", section), refused: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := leakGuardFiles(t)
			inner := guardStore(t, config.WithFiles(fsys, "inner.yaml"), config.WithBackend(tc.secrets))

			for range tc.depth - 1 {
				inner = guardStore(t, config.WithBackend(config.Nested(inner, "between", tc.nesting...)))
			}

			outer := guardStore(t, config.WithFiles(fsys, "outer.yaml"),
				config.WithBackend(config.Nested(inner, "inner", tc.nesting...)))

			_, err := outer.Apply(context.Background(), tc.change)
			if got := errors.Is(err, config.ErrSensitiveLeak); got != tc.refused || (!tc.refused && err != nil) {
				t.Fatalf("Apply() err = %v, want refused = %v", err, tc.refused)
			}
		})
	}
}

func TestLeakGuard_JudgesAHiddenSecretByTheLeavesWritten(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		change  config.Change
		refused bool
	}{
		"the leaf":               {config.Set("db.password", "p"), true},
		"the leaf in caps":       {config.Set("DB.Password", "p"), true},
		"its section":            {config.Set("db", map[string]any{"password": "p"}), true},
		"its section in caps":    {config.Set("db", map[string]any{"Password": "p"}), true},
		"its section, typed":     {config.Set("db", map[string]string{"password": "p"}), true},
		"a value over it":        {config.Set("db", "p"), true},
		"a value beneath it":     {config.Set("db.password.old", "p"), true},
		"its section without":    {config.Set("db", map[string]any{"host": "h"}), false},
		"a name that extends it": {config.Set("db.password_hint", "h"), false},
		"removing it":            {config.Remove("db.password"), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := leakGuardFiles(t)
			store := guardStore(t, config.WithFiles(fsys, "outer.yaml"),
				config.WithBackend(config.Filtered(secretsBackend(), config.Deny("db.**"))))

			_, err := store.Apply(context.Background(), tc.change)
			if got := errors.Is(err, config.ErrSensitiveLeak); got != tc.refused || (!tc.refused && err != nil) {
				t.Fatalf("Apply() err = %v, want refused = %v", err, tc.refused)
			}
		})
	}
}
