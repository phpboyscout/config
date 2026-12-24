package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

func TestOrigin_ALiteralDottedKeyIsNotTheSourceOfANestedOne(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		below, above string
		source       string
	}{
		"text beside text":          {below: "a: {b: low}\n", above: "a.b: high\n", source: "below.yaml"},
		"a section beside text":     {below: "a: {b: low}\n", above: "a.b: {c: high}\n", source: "below.yaml"},
		"text beside a section":     {below: "a: {b: {c: low}}\n", above: "a.b: high\n"},
		"the other way up":          {below: "a.b: low\n", above: "a: {b: high}\n", source: "above.yaml"},
		"only the literal key":      {below: "z: 1\n", above: "a.b: high\n", source: "above.yaml"},
		"both nested":               {below: "a: {b: low}\n", above: "a: {b: high}\n", source: "above.yaml"},
		"nothing in both":           {below: "a: {b: {}}\n", above: "a: {b: {}}\n", source: "above.yaml"},
		"text replaced by an empty": {below: "a: {b: low}\n", above: "a: {b: {}}\n", source: "above.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := emptyDir(t)
			write(t, fsys, "below.yaml", tc.below)
			write(t, fsys, "above.yaml", tc.above)

			store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "below.yaml", "above.yaml"))
			require.NoError(t, err)

			source, ok := store.View().Origin("a.b")
			require.Equal(t, tc.source != "", ok)
			require.Equal(t, tc.source, source.Name)

			inCapitals, _ := store.View().Origin("A.B")
			require.Equal(t, source, inCapitals)
		})
	}
}
