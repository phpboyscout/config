package config_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

func sharedInner(t *testing.T, fsys config.FS, path string) *config.Store {
	t.Helper()

	require.NoError(t, fsys.WriteFile(path, []byte("n: 0\n"), 0o600))

	inner, err := config.NewStore(t.Context(), config.WithFiles(fsys, path))
	require.NoError(t, err)

	return inner
}

func TestNested_AnOuterWriteAndTheInnerStoreDoNotRace(t *testing.T) {
	t.Parallel()

	fsys, err := config.Dir(t.TempDir())
	require.NoError(t, err)

	inner := sharedInner(t, fsys, "inner.yaml")
	outer, err := config.NewStore(t.Context(), config.WithBackend(config.Nested(inner, "inner", config.NestedPromotable)))
	require.NoError(t, err)

	target := outer.WritableTargets()[0]

	during(100,
		func(i int) {
			_ = outer.Reload(t.Context())
			_, _ = outer.Apply(t.Context(), config.Set("n", i, config.To(target.Name)))
		},
		func(int) { _ = inner.Reload(t.Context()) },
		func(i int) { _, _ = inner.Apply(t.Context(), config.Set("m", i)) },
	)
}

// readsAnother reads from another store each time it validates.
type readsAnother struct{ read func() }

func (r readsAnother) Validate(*config.Snapshot, string, *config.ValidationResult) { r.read() }

func TestNested_TheInnerStoreCanBeReadDuringAnOuterWrite(t *testing.T) {
	t.Parallel()

	fsys, err := config.Dir(t.TempDir())
	require.NoError(t, err)

	inner := sharedInner(t, fsys, "inner.yaml")

	for name, read := range map[string]func(){
		"Plan":            func() { _, _ = inner.Plan(config.Set("n", 2)) },
		"Sources":         func() { inner.Sources() },
		"WritableTargets": func() { inner.WritableTargets() },
		"View":            func() { inner.View().GetInt("n") },
		"Validate":        func() { _ = inner.Validate() },
		"Snapshot":        func() { inner.Snapshot().Layers() },
		"Observers":       func() { inner.Observers() },
	} {
		outer, err := config.NewStore(t.Context(),
			config.WithBackend(config.Nested(inner, "inner", config.NestedPromotable)),
			config.WithSchema(readsAnother{read}))
		require.NoError(t, err)

		done := make(chan error, 1)

		go func() {
			_, err := outer.Apply(t.Context(), config.Set("n", 1, config.To("inner.yaml")))
			done <- err
		}()

		select {
		case err := <-done:
			require.NoError(t, err, name)
		case <-time.After(10 * time.Second):
			t.Fatalf("%s waited for the write", name)
		}
	}
}
