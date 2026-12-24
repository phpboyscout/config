package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

func TestNested_AnInnerFileThatIsNotThereYet(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		wrap func(config.Backend) config.Backend
		deep bool
	}{
		"nested":      {wrap: func(b config.Backend) config.Backend { return b }},
		"filtered":    {wrap: func(b config.Backend) config.Backend { return config.Filtered(b, config.Deny("secret")) }},
		"constrained": {wrap: func(b config.Backend) config.Backend { return config.Constrained(b, config.Forbid("secret")) }},
		"two deep":    {wrap: func(b config.Backend) config.Backend { return b }, deep: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := emptyDir(t)
			write(t, fsys, "project.yaml", "a: 1\n")
			write(t, fsys, "shared.yaml", "s: 1\n")

			inner, err := config.NewStore(t.Context(), config.WithFiles(fsys, "global.yaml", "shared.yaml", "user.yaml"))
			require.NoError(t, err)

			if tc.deep {
				inner, err = config.NewStore(t.Context(),
					config.WithBackend(config.Nested(inner, "middle", config.NestedPromotable)))
				require.NoError(t, err)
			}

			store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "project.yaml"),
				config.WithBackend(tc.wrap(config.Nested(inner, "global", config.NestedPromotable))))
			require.NoError(t, err)

			require.Equal(t, []string{"project.yaml", "global.yaml", "shared.yaml", "user.yaml"}, names(store.WritableTargets()))

			_, err = store.Apply(t.Context(), config.Set("b", 2))
			require.NoError(t, err)

			source, _ := store.View().Origin("b")
			require.Equal(t, "project.yaml", source.Name)

			for _, target := range store.WritableTargets() {
				_, err = store.Apply(t.Context(), config.Set("c", target.Name, config.To(target.Name)))
				require.NoError(t, err)
				require.Equal(t, target.Name, store.View().GetString("c"))
			}

			require.Equal(t, "user.yaml", inner.View().GetString("c"))
			require.Len(t, store.WritableTargets(), 4)
		})
	}
}

func TestNested_AWriteToTwoInnerFilesKeepsThemApart(t *testing.T) {
	t.Parallel()

	fsys := emptyDir(t)
	write(t, fsys, "one.yaml", "a: 1\n")
	write(t, fsys, "two.yaml", "b: 1\n")

	inner, err := config.NewStore(t.Context(), config.WithFiles(fsys, "one.yaml", "two.yaml"))
	require.NoError(t, err)

	store, err := config.NewStore(t.Context(), config.WithBackend(config.Nested(inner, "inner", config.NestedPromotable)))
	require.NoError(t, err)

	_, err = store.Apply(t.Context(), config.Set("a", 2, config.To("one.yaml")), config.Set("b", 2, config.To("two.yaml")))
	require.NoError(t, err)

	for key, file := range map[string]string{"a": "one.yaml", "b": "two.yaml"} {
		require.Equal(t, 2, store.View().GetInt(key))

		source, _ := store.View().Origin(key)
		require.Equal(t, file, source.Name)
	}
}

func TestNested_AReadOnlyInnerFileThatIsNotThereYetIsNotOffered(t *testing.T) {
	t.Parallel()

	fsys := emptyDir(t)

	inner, err := config.NewStore(t.Context(), config.WithFiles(fsys, "global.yaml"))
	require.NoError(t, err)

	store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "project.yaml"),
		config.WithBackend(config.Nested(inner, "global")))
	require.NoError(t, err)
	require.Equal(t, []string{"project.yaml"}, names(store.WritableTargets()))
}

func TestNested_AMissingFileInBothStoresIsRefused(t *testing.T) {
	t.Parallel()

	fsys := emptyDir(t)

	inner, err := config.NewStore(t.Context(), config.WithFiles(fsys, "same.yaml"))
	require.NoError(t, err)

	_, err = config.NewStore(t.Context(), config.WithFiles(fsys, "same.yaml"),
		config.WithBackend(config.Nested(inner, "global", config.NestedPromotable)))
	require.ErrorIs(t, err, config.ErrDuplicateLayer)
}

func names(sources []config.Source) []string {
	out := make([]string, 0, len(sources))
	for _, s := range sources {
		out = append(out, s.Name)
	}

	return out
}
