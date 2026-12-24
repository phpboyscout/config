package config_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

// typedValues is a source that supplies Go's own typed lists and maps.
type typedValues struct{ values map[string]any }

func (typedValues) ID() string                        { return "typed" }
func (typedValues) Capabilities() config.Capabilities { return config.Capabilities{} }

func (s typedValues) Load(context.Context, []config.Layer) ([]config.Layer, error) {
	return []config.Layer{{Source: config.Source{Name: "typed"}, Values: s.values}}, nil
}

func TestGet_ATypedListOrMapIsTheCallersOwn(t *testing.T) {
	t.Parallel()

	fresh := func() map[string]any {
		return map[string]any{
			"list":   []string{"a", "b"},
			"map":    map[string]string{"k": "a"},
			"deep":   [][]int{{1, 2}},
			"nested": map[string][]string{"k": {"a"}},
			"within": []any{[]string{"a"}},
			"bytes":  []byte("ab"),
			"mixed":  []map[string]any{{"k": []any{"a", nil}}},
			"none":   []string(nil),
			"no map": map[string]string(nil),
		}
	}

	supplied, file := fresh(), filepath.Join(t.TempDir(), "a.yaml")
	require.NoError(t, os.WriteFile(file, []byte("other: 0\n"), 0o600))

	store, err := config.NewStore(t.Context(), config.WithBackend(typedValues{supplied}),
		config.WithFiles(config.OS(), file))
	require.NoError(t, err)

	spoil := func(get func(string) any) {
		get("list").([]string)[0] = "changed"
		get("map").(map[string]string)["k"] = "changed"
		get("deep").([][]int)[0][0] = 9
		get("nested").(map[string][]string)["k"][0] = "changed"
		get("within").([]any)[0].([]string)[0] = "changed"
		get("mixed").([]map[string]any)[0]["k"].([]any)[0] = "changed"
		get("bytes").([]byte)[0] = 'x'
	}

	spoil(store.View().Get)

	// A write through an outer store merges what this one last loaded, without
	// asking its other sources again.
	outer, err := config.NewStore(t.Context(), config.WithBackend(config.Nested(store, "inner", config.NestedPromotable)))
	require.NoError(t, err)

	spoil(func(key string) any { return supplied[key] })

	_, err = outer.Apply(t.Context(), config.Set("other", 1, config.To(file)))
	require.NoError(t, err)

	for key, want := range fresh() {
		require.Equal(t, want, store.View().Get(key), key)
	}
}
