package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

// docs/how-to/read-values.md states both halves.
func TestLists_GivenAsText(t *testing.T) {
	t.Setenv("APP_COMMAS", "a,b,c")
	t.Setenv("APP_SPACES", "a b")

	store, err := config.NewStore(t.Context(), config.WithEnv("APP_"))
	require.NoError(t, err)

	view := store.View()
	require.Equal(t, []string{"a,b,c"}, view.GetStringSlice("commas"))
	require.Equal(t, []string{"a", "b"}, view.GetStringSlice("spaces"))

	list, err := config.Value[[]string](view, "commas")
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b", "c"}, list)
}
