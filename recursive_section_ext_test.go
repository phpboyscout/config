package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

type menu struct {
	Name  string
	Next  *menu
	Aside *struct{ Back *menu }
}

func TestUnmarshalSection_AStructThatHoldsItself(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		file string
		want config.Section[menu]
	}{
		"nothing set": {file: "other: 1\n"},
		"empty":       {file: "menu: {}\n", want: config.Section[menu]{Exists: true}},
		"set two down": {
			file: "menu:\n  next:\n    name: b\n",
			want: config.Section[menu]{Exists: true, Value: menu{Next: &menu{Name: "b"}}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store, err := config.NewStore(t.Context(), config.WithReaders(config.NamedSource{Name: "in", Content: []byte(tc.file)}))
			require.NoError(t, err)

			got, err := config.UnmarshalSection[menu](store.View(), "menu")
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
