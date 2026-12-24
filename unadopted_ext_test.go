package config_test

import (
	"context"
	"testing"

	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config"
)

// foreignEdit stands in for somebody else editing a source.
func foreignEdit(t *testing.T, fsys config.FS, name, content string) {
	t.Helper()

	if err := fsys.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func twoFiles(t *testing.T) config.FS {
	t.Helper()

	fsys, err := config.Dir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	foreignEdit(t, fsys, "a.yaml", "x: 1\n")
	foreignEdit(t, fsys, "b.yaml", "y: 1\n")

	return fsys
}

// Each case has the Store read somebody else's edit to a.yaml and then reject
// the read, for a reason to do with b.yaml.
func TestStore_ARejectedReadStillConflicts(t *testing.T) {
	t.Parallel()

	shape, err := config.NewSchema(config.WithStructSchema(struct {
		Y int `config:"y"`
	}{}))
	if err != nil {
		t.Fatal(err)
	}

	for name, reject := range map[string]func(*testing.T, config.FS, *config.Store) error{
		"reload, broken syntax": func(t *testing.T, fsys config.FS, s *config.Store) error {
			t.Helper()
			foreignEdit(t, fsys, "b.yaml", "y: [\n")

			return s.Reload(context.Background())
		},
		"reload, fails the schema": func(t *testing.T, fsys config.FS, s *config.Store) error {
			t.Helper()
			foreignEdit(t, fsys, "b.yaml", "y: shouty\n")

			return s.Reload(context.Background())
		},
		"apply, conflict elsewhere": func(t *testing.T, fsys config.FS, s *config.Store) error {
			t.Helper()
			foreignEdit(t, fsys, "b.yaml", "y: 5\n")

			_, err := s.Apply(context.Background(), config.Set("y", 2))

			return err
		},
		"apply, fails the schema": func(t *testing.T, _ config.FS, s *config.Store) error {
			t.Helper()

			_, err := s.Apply(context.Background(), config.Set("y", "shouty"))

			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := twoFiles(t)
			store := guardStore(t, config.WithSchema(shape), config.WithFiles(fsys, "a.yaml", "b.yaml"))

			foreignEdit(t, fsys, "a.yaml", "x: foreign\n")

			if err := reject(t, fsys, store); err == nil {
				t.Fatal("precondition: the read should have been rejected")
			}

			if _, err := store.Apply(context.Background(), config.Set("x", "mine")); !errors.Is(err, config.ErrConflict) {
				t.Errorf("Apply() err = %v, want ErrConflict", err)
			}

			if got := body(t, fsys, "a.yaml"); got != "x: foreign\n" {
				t.Fatalf("a.yaml is now %q", got)
			}

			foreignEdit(t, fsys, "b.yaml", "y: 1\n")

			if err := store.Reload(context.Background()); err != nil {
				t.Fatal(err)
			}

			if _, err := store.Apply(context.Background(), config.Set("x", "mine")); err != nil {
				t.Errorf("Apply() err = %v once the store had reloaded", err)
			}
		})
	}
}

func TestStore_ARejectedReadOfUnchangedSourcesDoesNotConflict(t *testing.T) {
	t.Parallel()

	fsys := twoFiles(t)
	store := guardStore(t, config.WithFiles(fsys, "a.yaml", "b.yaml"))

	foreignEdit(t, fsys, "b.yaml", "y: [\n")

	if err := store.Reload(context.Background()); err == nil {
		t.Fatal("precondition: the reload should fail")
	}

	foreignEdit(t, fsys, "b.yaml", "y: 1\n")

	if _, err := store.Apply(context.Background(), config.Set("x", 2)); err != nil {
		t.Errorf("Apply() err = %v", err)
	}
}

func TestNested_ARejectedReadStillConflicts(t *testing.T) {
	t.Parallel()

	for name, rejectedByInner := range map[string]bool{"inner reload": true, "outer reload": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := twoFiles(t)
			foreignEdit(t, fsys, "outer.yaml", "z: 1\n")

			inner := guardStore(t, config.WithFiles(fsys, "a.yaml", "b.yaml"))
			outer := guardStore(t,
				config.WithBackend(config.Nested(inner, "inner", config.NestedPromotable)),
				config.WithFiles(fsys, "outer.yaml"))

			foreignEdit(t, fsys, "a.yaml", "x: foreign\n")

			store, broken := inner, "b.yaml"

			if !rejectedByInner {
				if err := inner.Reload(context.Background()); err != nil {
					t.Fatal(err)
				}

				store, broken = outer, "outer.yaml"
			}

			foreignEdit(t, fsys, broken, "y: [\n")

			if err := store.Reload(context.Background()); err == nil {
				t.Fatal("precondition: the reload should fail")
			}

			if _, err := outer.Apply(context.Background(), config.Set("x", "mine", config.To("a.yaml"))); !errors.Is(err, config.ErrConflict) {
				t.Errorf("Apply() err = %v, want ErrConflict", err)
			}

			if got := body(t, fsys, "a.yaml"); got != "x: foreign\n" {
				t.Errorf("a.yaml is now %q", got)
			}
		})
	}
}
