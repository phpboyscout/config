package config_test

import (
	"context"
	"testing"

	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config"
)

type portShape struct {
	Port int `config:"port"`
}

func constrainedFile(t *testing.T, body string, opts ...config.ConstraintOption) (config.FS, config.Backend) {
	t.Helper()

	fsys, err := config.Dir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if err := fsys.WriteFile("app.yaml", []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	return fsys, config.Constrained(config.NewFileBackend(fsys, "app.yaml"), opts...)
}

func TestConstrained_JudgesEveryValueAWriteSupplies(t *testing.T) {
	t.Parallel()

	shape, err := config.NewSchema(config.WithStructSchema(portShape{}))
	if err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		change config.Change
		want   error
	}{
		"the forbidden key":            {config.Set("credentials.password", "p"), config.ErrForbiddenKey},
		"its section":                  {config.Set("credentials", map[string]any{"password": "p"}), config.ErrForbiddenKey},
		"its section, in caps":         {config.Set("Credentials", map[string]any{"Password": "p"}), config.ErrForbiddenKey},
		"its section, typed":           {config.Set("credentials", map[string]string{"password": "p"}), config.ErrInvalidConfig},
		"a value of the wrong shape":   {config.Set("port", "shouty"), config.ErrInvalidConfig},
		"a value of the right shape":   {config.Set("port", 2), nil},
		"a section with nothing in it": {config.Set("other", map[string]any{"a": 1}), nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys, backend := constrainedFile(t, "port: 1\n", config.Forbid("credentials.**"), config.MustMatch(shape))
			store := guardStore(t, config.WithBackend(backend))

			before, _ := fsys.ReadFile("app.yaml")
			_, err := store.Apply(context.Background(), tc.change)
			after, _ := fsys.ReadFile("app.yaml")

			if !errors.Is(err, tc.want) {
				t.Fatalf("Apply() err = %v, want %v", err, tc.want)
			}

			if refused := string(before) == string(after); refused != (tc.want != nil) {
				t.Errorf("file is now %q", after)
			}

			if err := store.Reload(context.Background()); err != nil {
				t.Errorf("the store cannot reload what it accepted: %v", err)
			}
		})
	}
}

func TestConstrained_AForbiddenValueCanBeRemoved(t *testing.T) {
	t.Parallel()

	for _, path := range []string{"credentials.password", "credentials"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			_, backend := constrainedFile(t, "port: 1\ncredentials:\n  password: p\n", config.Forbid("credentials.**"))

			store, err := config.NewStore(context.Background(), config.WithBackend(backend))
			if !errors.Is(err, config.ErrInvalidConfig) {
				t.Fatalf("NewStore() err = %v, want ErrInvalidConfig", err)
			}

			if _, err := store.Apply(context.Background(), config.Remove(path)); err != nil {
				t.Fatalf("Apply(Remove) err = %v", err)
			}

			if err := store.Reload(context.Background()); err != nil {
				t.Errorf("Reload() err = %v after the repair", err)
			}
		})
	}
}

// A second source breaking the same rule is a new violation, even where the
// first already broke it.
func TestConstrained_AViolationInASecondSourceIsNew(t *testing.T) {
	t.Parallel()

	shape, err := config.NewSchema(config.WithStructSchema(portShape{}))
	if err != nil {
		t.Fatal(err)
	}

	fsys, err := config.Dir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	opts := []config.StoreOption{}

	for name, body := range map[string]string{"broken.yaml": "port: shouty\n", "sound.yaml": "a: 1\n"} {
		if err := fsys.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}

		opts = append(opts, config.WithBackend(
			config.Constrained(config.NewFileBackend(fsys, name), config.MustMatch(shape))))
	}

	store, err := config.NewStore(context.Background(), opts...)
	if !errors.Is(err, config.ErrInvalidConfig) {
		t.Fatalf("NewStore() err = %v, want ErrInvalidConfig", err)
	}

	_, err = store.Apply(context.Background(), config.Set("port", "loud", config.To("sound.yaml")))
	if !errors.Is(err, config.ErrInvalidConfig) {
		t.Errorf("Apply() err = %v, want ErrInvalidConfig", err)
	}

	if _, err = store.Apply(context.Background(), config.Set("a", 2, config.To("sound.yaml"))); err != nil {
		t.Errorf("Apply() of an unrelated key err = %v", err)
	}
}
