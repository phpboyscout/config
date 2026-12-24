package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config"
)

const twoKeys = "a: 1\nb: 1\n"

// One file reached by two names must not lose a change in silence, however the
// second name comes about. go/config#42.
func TestApply_RefusesOneFileUnderTwoNames(t *testing.T) {
	t.Parallel()

	cases := map[string]func(t *testing.T, dir, file string) string{
		"symbolic link": func(t *testing.T, dir, file string) string {
			t.Helper()

			return symlink(t, file, filepath.Join(dir, "link.yaml"))
		},
		"linked directory": func(t *testing.T, dir, file string) string {
			t.Helper()

			return filepath.Join(symlink(t, filepath.Dir(file), filepath.Join(dir, "linked")), filepath.Base(file))
		},
		"another spelling": func(_ *testing.T, _, file string) string {
			return filepath.Dir(file) + "/./" + filepath.Base(file)
		},
	}

	// A nested store offers no target for a file that does not exist yet, so
	// that pairing is absent.
	setups := []struct {
		name           string
		exists, nested bool
	}{
		{name: "existing", exists: true},
		{name: "created"},
		{name: "existing, nested", exists: true, nested: true},
	}

	for name, alias := range cases {
		for _, setup := range setups {
			t.Run(name+", "+setup.name, func(t *testing.T) {
				t.Parallel()

				dir := t.TempDir()
				file := filepath.Join(dir, "conf", "real.yaml")
				must(t, os.MkdirAll(filepath.Dir(file), 0o750))

				if setup.exists {
					must(t, os.WriteFile(file, []byte(twoKeys), 0o600))
				}

				assertRefused(t, file, alias(t, dir, file), setup.exists, setup.nested)
			})
		}
	}
}

func assertRefused(t *testing.T, file, other string, exists, nested bool) {
	t.Helper()

	store := aliasedStore(t, file, other, nested)

	_, err := store.Apply(t.Context(),
		config.Set("a", 2, config.To(file)), config.Set("b", 2, config.To(other)))
	if !errors.Is(err, config.ErrInvalidTarget) {
		t.Fatalf("Apply = %v, want ErrInvalidTarget", err)
	}

	if !strings.Contains(err.Error(), file) || !strings.Contains(err.Error(), other) {
		t.Errorf("the error does not name both paths: %v", err)
	}

	assertRestored(t, file, exists)

	// The refusal must leave the store able to write.
	if _, err := store.Apply(t.Context(), config.Set("a", 3, config.To(file))); err != nil {
		t.Errorf("a later write through one name failed: %v", err)
	}
}

func TestApply_WritesDistinctFilesHoldingTheSameContent(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	first, second := filepath.Join(dir, "one.yaml"), filepath.Join(dir, "two.yaml")

	for _, f := range []string{first, second} {
		must(t, os.WriteFile(f, []byte(twoKeys), 0o600))
	}

	store := aliasedStore(t, first, second, false)
	if _, err := store.Apply(t.Context(),
		config.Set("a", 2, config.To(first)), config.Set("a", 2, config.To(second))); err != nil {
		t.Fatalf("Apply: %v", err)
	}
}

func aliasedStore(t *testing.T, first, second string, nested bool) *config.Store {
	t.Helper()

	opts := []config.StoreOption{config.WithFiles(config.OS(), first, second)}

	if nested {
		inner, err := config.NewStore(t.Context(), config.WithFiles(config.OS(), first))
		must(t, err)

		opts = []config.StoreOption{
			config.WithBackend(config.Nested(inner, "shared", config.NestedPromotable)),
			config.WithFiles(config.OS(), second),
		}
	}

	store, err := config.NewStore(t.Context(), opts...)
	must(t, err)

	return store
}

func assertRestored(t *testing.T, file string, existed bool) {
	t.Helper()

	got, err := os.ReadFile(file)
	if !existed {
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the created file was left behind: %q, %v", got, err)
		}

		return
	}

	if string(got) != twoKeys {
		t.Errorf("the file was not restored: %q, %v", got, err)
	}
}

func symlink(t *testing.T, target, link string) string {
	t.Helper()
	must(t, os.Symlink(target, link))

	return link
}

func must(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}
