package config_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

type secretDocument struct{ values map[string]any }

func (secretDocument) ID() string { return "secrets" }

func (secretDocument) Capabilities() config.Capabilities { return config.Capabilities{Sensitive: true} }

func (s secretDocument) Load(context.Context, []config.Layer) ([]config.Layer, error) {
	return []config.Layer{{Source: config.Source{Kind: "secrets", Name: "secrets"}, Values: s.values}}, nil
}

func TestApply_ASecretsDottedKeyIsGuarded(t *testing.T) {
	t.Parallel()

	for name, values := range map[string]map[string]any{
		"at the top": {"db.password": "s3cret"},
		"nested":     {"db": map[string]any{"password.old": "s3cret"}},
		"a parent":   {"db.password": map[string]any{"value": "s3cret"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys, err := config.Dir(t.TempDir())
			require.NoError(t, err)
			require.NoError(t, fsys.WriteFile("app.yaml", []byte("x: 1\n"), 0o600))

			store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "app.yaml"), config.WithBackend(secretDocument{values}))
			require.NoError(t, err)

			path := map[string]string{"at the top": "db.password", "nested": "db.password.old", "a parent": "db.password"}[name]

			_, err = store.Apply(t.Context(), config.Set(path, "rotated"))
			require.ErrorIs(t, err, config.ErrSensitiveLeak)
			require.NotContains(t, err.Error(), "s3cret")

			_, err = store.Apply(t.Context(), config.Set("db.passwords", "fine"), config.Set("other", "fine"))
			require.NoError(t, err)
		})
	}
}
