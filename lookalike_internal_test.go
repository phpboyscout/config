package config

import (
	"io/fs"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWithoutGroup(t *testing.T) {
	t.Parallel()

	for given, want := range map[fs.FileMode]fs.FileMode{
		0o660: 0o600,
		0o640: 0o600,
		0o664: 0o644,
		0o666: 0o666,
		0o604: 0o604,
		0o600: 0o600,
	} {
		require.Equal(t, want, withoutGroup(given), "%o", given)
	}
}
