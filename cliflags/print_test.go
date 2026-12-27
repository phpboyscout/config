package cliflags_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config/cliflags"
)

func TestPrint_TheBackendPrintsItsID(t *testing.T) {
	t.Parallel()

	flags := pflag.NewFlagSet("app", pflag.ContinueOnError)
	flags.String("token", "", "")
	require.NoError(t, flags.Set("token", "held-config-value"))

	backend := cliflags.NewBackend(flags)
	layers, err := backend.Load(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, layers, 1)

	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		require.Equal(t, backend.ID(), fmt.Sprintf(format, backend))
		require.NotContains(t, fmt.Sprintf(format, struct{ held any }{backend}), "held-config-value")
	}

	var text, js bytes.Buffer

	slog.New(slog.NewTextHandler(&text, nil)).Info("", "held", backend)
	slog.New(slog.NewJSONHandler(&js, nil)).Info("", "held", backend)

	for _, out := range []string{text.String(), js.String()} {
		require.Contains(t, out, backend.ID())
		require.NotContains(t, out, "held-config-value")
	}
}
