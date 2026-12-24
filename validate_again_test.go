package config_test

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config"
)

// rejected builds a store whose first load fails validation.
func rejected(t *testing.T, opts ...config.StoreOption) *config.Store {
	t.Helper()

	store, err := config.NewStore(t.Context(), opts...)
	if !errors.Is(err, config.ErrInvalidConfig) {
		t.Fatalf("NewStore error = %v, want ErrInvalidConfig", err)
	}

	return store
}

func failing(store *config.Store, paths ...string) []string {
	var keys []string
	for _, e := range store.Validate(paths...).Errors {
		keys = append(keys, e.Key)
	}

	slices.Sort(keys)

	return keys
}

func TestValidate_AsksWhatTheLoadAsked(t *testing.T) {
	t.Setenv("AGAIN_LEVEL", "bad")

	yaml := func(body string) config.StoreOption {
		return config.WithReaders(config.NamedSource{Name: "test", Content: []byte(body)})
	}

	inner := storeWith(t, "level: bad")

	for name, store := range map[string]*config.Store{
		"the store's own schema": rejected(t, yaml("level: bad"), config.WithSchema(&stubSchema{name: "own"})),
		"a constraint on the environment": rejected(t, yaml("level: good"),
			config.WithBackend(config.Constrained(config.NewEnvBackend("AGAIN"), config.MustMatch(&stubSchema{name: "env"})))),
		"a constraint on a nested store": rejected(t,
			config.WithBackend(config.Constrained(config.Nested(inner, "inner"), config.MustMatch(&stubSchema{name: "nested"})))),
	} {
		if got := failing(store); !slices.Equal(got, []string{"level"}) {
			t.Errorf("%s: Validate() names %v, want level", name, got)
		}
	}
}

func TestValidate_APathLimitsEveryKindOfFailure(t *testing.T) {
	t.Parallel()

	const body = "cache:\n  ttl: bad\ncached: bad\nserver:\n  port: bad\n"

	source := config.Constrained(
		config.NewReaderBackend("test", []byte(body)), config.MustMatch(&stubSchema{name: "source"}))

	for name, store := range map[string]*config.Store{
		"constraint": rejected(t, config.WithBackend(source)),
		"schema": rejected(t, config.WithReaders(config.NamedSource{Name: "test", Content: []byte(body)}),
			config.WithSchema(&stubSchema{name: "own"})),
	} {
		for path, want := range map[string][]string{
			"cache":       {"cache.ttl"},
			"Cache.TTL":   {"cache.ttl"},
			"server.port": {"server.port"},
			"absent":      nil,
			"":            {"cache.ttl", "cached", "server.port"},
		} {
			if got := failing(store, path); !slices.Equal(got, want) {
				t.Errorf("%s: Validate(%q) names %v, want %v", name, path, got, want)
			}
		}
	}
}

func TestValidate_ForgetsWhatAWritePutRight(t *testing.T) {
	t.Parallel()

	fsys, err := config.Dir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if err := fsys.WriteFile("app.yaml", []byte("level: bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	store := rejected(t, config.WithFiles(fsys, "app.yaml"),
		config.WithSchema(&stubSchema{name: "own"}))

	if _, err := store.Apply(t.Context(), config.Set("level", "good")); err != nil {
		t.Fatal(err)
	}

	if got := failing(store); got != nil {
		t.Errorf("Validate() names %v after the value was put right", got)
	}
}

// warnsOfEverything warns about each key it is shown, under its own name.
type warnsOfEverything struct{ name string }

func (w warnsOfEverything) Validate(snap *config.Snapshot, _ string, r *config.ValidationResult) {
	for _, key := range snap.Keys() {
		r.AddWarning(config.ValidationError{Key: key, Contributor: w.name})
	}
}

func TestValidate_ReturnsTheWarningsWithinAPath(t *testing.T) {
	t.Parallel()

	store := storeWith(t, "cache: {ttl: 1}\nserver: {port: 2}",
		config.WithSchema(warnsOfEverything{"own"}), config.WithSchemaAt("cache", warnsOfEverything{"mounted"}))

	warned := func(paths ...string) []string {
		var found []string
		for _, w := range store.Validate(paths...).Warnings {
			found = append(found, w.Contributor+" "+w.Key)
		}

		slices.Sort(found)

		return found
	}

	if got := warned("server"); !slices.Equal(got, []string{"own server.port"}) {
		t.Errorf("Validate(server) warns of %v", got)
	}

	if got := warned("cache"); !slices.Contains(got, "own cache.ttl") || !slices.Contains(got, "mounted cache.ttl") || slices.Contains(got, "own server.port") {
		t.Errorf("Validate(cache) warns of %v", got)
	}
}

// shouts objects to every key, spelling it in capitals.
type shouts struct{}

func (shouts) Validate(snap *config.Snapshot, _ string, r *config.ValidationResult) {
	for _, key := range snap.Keys() {
		r.AddError(config.ValidationError{Key: strings.ToUpper(key)})
	}
}

func TestValidate_APathMatchesAKeyHoweverTheSchemaSpellsIt(t *testing.T) {
	t.Parallel()

	store := rejected(t, config.WithSchema(shouts{}),
		config.WithReaders(config.NamedSource{Name: "test", Content: []byte("cache: {ttl: 1}\nserver: {port: 2}")}))

	if got := failing(store, "cache"); !slices.Equal(got, []string{"CACHE.TTL"}) {
		t.Errorf("Validate(cache) names %v, want CACHE.TTL", got)
	}
}

func TestValidate_IsSafeDuringAReload(t *testing.T) {
	t.Parallel()

	store := storeWith(t, "level: good", config.WithSchema(warnsOfEverything{"own"}))

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 50 {
				_ = store.Reload(t.Context())
			}
		})
		wg.Go(func() {
			for range 50 {
				_ = store.Validate()
			}
		})
	}

	wg.Wait()
}
