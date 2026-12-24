package config_test

import (
	"math"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

func TestGetSizeInBytes_AtTheLimits(t *testing.T) {
	t.Parallel()

	whole := strconv.FormatUint(math.MaxUint, 10)

	for text, want := range map[string]uint{
		"inf":           0,
		"+Inf":          0,
		"infinity kb":   0,
		"nan":           0,
		"nanb":          0,
		"-1":            0,
		"99999999999tb": 0,
		"1e30":          0,
		whole:           math.MaxUint,
		whole + "0":     0,
		"16777216tb":    0,
		"16777217tb":    0,
		"1.5kb":         1536,

		"18446744073709551616": 0,
		"0":                    0,
	} {
		store, err := config.NewStore(t.Context(), config.WithReaders(
			config.NamedSource{Name: "in", Content: []byte("size: '" + text + "'\n")}))
		require.NoError(t, err)

		require.Equal(t, want, store.View().GetSizeInBytes("size"), "size %q", text)
	}
}

func TestGetSizeInBytes_IsExactWithASpaceBeforeTheUnit(t *testing.T) {
	t.Parallel()

	if math.MaxUint == math.MaxUint32 {
		t.Skip("needs a 64-bit uint")
	}

	store, err := config.NewStore(t.Context(), config.WithReaders(
		config.NamedSource{Name: "in", Content: []byte("size: 9007199254740993 b\n")}))
	require.NoError(t, err)
	require.EqualValues(t, uint64(1<<53+1), store.View().GetSizeInBytes("size"))
}
