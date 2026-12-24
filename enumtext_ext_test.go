package config_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

func TestStructSchema_AnEnumFailureSaysWhatIsAllowedOnly(t *testing.T) {
	t.Parallel()

	fsys, err := config.Dir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, fsys.WriteFile("app.yaml", []byte("mode: medium\n"), 0o600))

	schema, err := config.NewSchema(config.WithStructSchema(struct {
		Mode string `config:"mode" enum:"fast,slow"`
	}{}))
	require.NoError(t, err)

	_, err = config.NewStore(context.Background(), config.WithFiles(fsys, "app.yaml"), config.WithSchema(schema))
	require.ErrorContains(t, err, "mode: this value is not allowed (hint: allowed values: fast, slow)")
	require.NotContains(t, err.Error(), "medium")
}
