package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

func emptyDir(t *testing.T) config.FS {
	t.Helper()

	fsys, err := config.Dir(t.TempDir())
	require.NoError(t, err)

	return fsys
}

func write(t *testing.T, fsys config.FS, path, content string) {
	t.Helper()
	require.NoError(t, fsys.WriteFile(path, []byte(content), 0o600))
}

func TestPlan_AValueAboveAParentShadowsTheKey(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		above     string
		effective bool
	}{
		"text at the parent":         {above: "server: off\n"},
		"nothing at the parent":      {above: "server:\n"},
		"a list at the parent":       {above: "server: [a]\n"},
		"text at the grandparent":    {above: "server: {http: off}\n"},
		"the key itself":             {above: "server: {http: {port: 1}}\n"},
		"a neighbour":                {above: "server: {http: {host: a}}\n", effective: true},
		"an empty map at the parent": {above: "server: {http: {}}\n", effective: true},
		"something unrelated":        {above: "client: off\n", effective: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := emptyDir(t)
			write(t, fsys, "base.yaml", "server: {http: {port: 8080}}\n")
			write(t, fsys, "above.yaml", tc.above)

			store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "base.yaml", "above.yaml"))
			require.NoError(t, err)

			base := config.To("base.yaml")

			plan, err := store.Plan(config.Set("server.http.port", 9090, base))
			require.NoError(t, err)
			require.Equal(t, tc.effective, plan.Effective())

			if !tc.effective {
				require.Equal(t, "above.yaml", plan.Operations[0].ShadowedBy[0].Name)
			}

			_, err = store.Apply(t.Context(), config.Set("server.http.port", 9090, base))
			require.NoError(t, err)
			require.Equal(t, tc.effective, store.View().GetInt("server.http.port") == 9090)
		})
	}
}

func TestPlan_AMapAboveAMapShadowsIt(t *testing.T) {
	t.Parallel()

	fsys := emptyDir(t)
	write(t, fsys, "base.yaml", "server: {port: 1}\n")
	write(t, fsys, "above.yaml", "server: {port: 2}\n")

	store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "base.yaml", "above.yaml"))
	require.NoError(t, err)

	plan, err := store.Plan(config.Set("server", map[string]any{"port": 3}, config.To("base.yaml")))
	require.NoError(t, err)
	require.False(t, plan.Effective())
}
