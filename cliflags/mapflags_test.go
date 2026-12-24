package cliflags_test

import (
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
	"gitlab.com/phpboyscout/go/config/cliflags"
)

func TestFlags_AMapFlagStaysAMap(t *testing.T) {
	t.Parallel()

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.StringToString("label", nil, "")
	flags.StringToInt("quota", nil, "")
	flags.StringToInt64("limit", nil, "")
	flags.StringToString("unset", map[string]string{"a": "default"}, "")

	require.NoError(t, flags.Parse([]string{
		"--label", "a=1", "--label", "b=x=y", "--label", "app.io/name=web", "--quota", "cpu=2", "--limit", "ram=9007199254740993",
	}))

	store, err := config.NewStore(t.Context(), cliflags.With(flags))
	require.NoError(t, err)

	view := store.View()
	require.Equal(t, map[string]string{"a": "1", "b": "x=y", "app.io/name": "web"}, view.GetStringMapString("label"))
	require.Equal(t, "1", view.GetString("label.a"))
	require.Equal(t, 2, view.GetInt("quota.cpu"))
	require.Equal(t, int64(9007199254740993), view.GetInt64("limit.ram"))
	require.False(t, view.IsSet("unset"))

	quotas, err := config.Value[map[string]int](view, "quota")
	require.NoError(t, err)
	require.Equal(t, map[string]int{"cpu": 2}, quotas)

	source, ok := view.Origin("label.a")
	require.True(t, ok)
	require.Equal(t, "--label", source.Name)
}

// borrowed is a flag of the caller's own that takes the name of one of pflag's types.
type borrowed struct{ kind, text string }

func (b *borrowed) Type() string          { return b.kind }
func (b *borrowed) String() string        { return b.text }
func (b *borrowed) Set(text string) error { b.text = text; return nil }

// byValue holds one in a flag that isn't a pointer.
type byValue struct{ *borrowed }

func TestFlags_AFlagThatOnlyNamesItselfAMapStaysText(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"stringToString", "stringToInt", "stringToInt64"} {
		flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
		flags.Var(&borrowed{kind: kind}, "quota", "")
		flags.Var(byValue{&borrowed{kind: kind}}, "limit", "")
		require.NoError(t, flags.Parse([]string{"--quota", "plenty", "--limit", "none"}))

		store, err := config.NewStore(t.Context(), cliflags.With(flags))
		require.NoError(t, err)
		require.Equal(t, "plenty", store.View().Get("quota"), kind)
		require.Equal(t, "none", store.View().Get("limit"), kind)
	}
}
