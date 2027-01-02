package config_test

import (
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"

	"gitlab.com/phpboyscout/go/config"
)

const sample = "sample-text"

func decodeSample[T any](text string) func(*testing.T) error {
	return func(t *testing.T) error {
		t.Helper()

		store := storeWith(t, "k: '"+text+"'\n")
		_, err := config.Value[T](store.View(), "k")

		var whole struct{ K T }

		require.ErrorContains(t, store.View().Unmarshal(&whole), "'K")

		return err
	}
}

// level is a type of the caller's own, with a message worth keeping.
type level struct{}

var errLevel = errors.New("want debug or info")

func (*level) UnmarshalText([]byte) error { return errLevel }

// when reads itself with a library that quotes what it was given.
type when struct{}

func (*when) UnmarshalText(text []byte) error {
	_, err := time.Parse(time.RFC3339, string(text))

	return err
}

// word reads itself and repeats what it was given as it is.
type word struct{}

var errWord = errors.New("no such word")

func (*word) UnmarshalText(text []byte) error { return fmt.Errorf("%w: %s", errWord, text) }

func TestDecode_SaysWhatIsWrongInItsOwnWords(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		decode func(*testing.T) error
		want   string
	}{
		"time":          {decodeSample[time.Time](sample), "isn't a valid time.Time, such as 2006-01-02T15:04:05Z"},
		"times":         {decodeSample[[]time.Time](sample), "isn't a valid time.Time"},
		"big int":       {decodeSample[big.Int](sample), "isn't a valid big.Int"},
		"big float":     {decodeSample[big.Float](sample), "isn't a valid big.Float"},
		"duration":      {decodeSample[time.Duration](sample), "isn't a valid time.Duration"},
		"addr port":     {decodeSample[netip.AddrPort](sample), "isn't a valid netip.AddrPort"},
		"prefix":        {decodeSample[netip.Prefix](sample), "isn't a valid netip.Prefix"},
		"network":       {decodeSample[net.IPNet](sample), "isn't a valid net.IPNet"},
		"url":           {decodeSample[*url.URL]("://" + sample), "isn't a valid *url.URL"},
		"log level":     {decodeSample[slog.Level](sample), "isn't a valid slog.Level"},
		"location":      {decodeSample[*time.Location](sample), "isn't a valid *time.Location"},
		"address":       {decodeSample[netip.Addr]("http://[" + sample), "isn't a valid netip.Addr"},
		"caller's own":  {decodeSample[level](sample), errLevel.Error()},
		"caller's time": {decodeSample[when](sample), "isn't a valid config_test.when"},
		"quoted":        {decodeSample[when](sample + `"s`), "isn't a valid config_test.when"},
		"as it is":      {decodeSample[word](`"` + sample), "isn't a valid config_test.word"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.decode(t)
			require.ErrorContains(t, err, tc.want)
			require.NotContains(t, err.Error(), "sample")
			require.Equal(t, strings.HasPrefix(name, "time"), strings.Contains(err.Error(), "such as"))
		})
	}
}

// wholeChain is err and everything a logger could reach by unwrapping it.
func wholeChain(err error) []error {
	links := []error{err}

	switch e := err.(type) { //nolint:errorlint // each link is looked at by itself
	case interface{ Unwrap() error }:
		if next := e.Unwrap(); next != nil {
			links = append(links, wholeChain(next)...)
		}
	case interface{ Unwrap() []error }:
		for _, next := range e.Unwrap() {
			links = append(links, wholeChain(next)...)
		}
	}

	return links
}

func TestDecode_TheCauseCanBeMatchedButIsNotPrinted(t *testing.T) {
	t.Parallel()

	require.ErrorIs(t, decodeSample[level](sample)(t), errLevel)

	caller := decodeSample[word](sample)(t)
	require.ErrorIs(t, caller, errWord)
	require.NotErrorIs(t, caller, errLevel)

	stamp := decodeSample[time.Time](sample)(t)

	var parse *time.ParseError

	require.ErrorAs(t, stamp, &parse)
	require.Equal(t, sample, parse.Value)

	address := decodeSample[*url.URL]("://" + sample)(t)

	var bad *url.Error

	require.ErrorAs(t, address, &bad)

	_, document := config.YAMLCodec{}.Decode("app.yaml", []byte(sample))

	var load *yaml.LoadErrors

	require.ErrorAs(t, document, &load)

	for _, err := range []error{caller, stamp, address, document} {
		for _, link := range wholeChain(err) {
			for _, verb := range []string{"%v", "%+v", "%q"} {
				require.NotContains(t, fmt.Sprintf(verb, link), "sample")
			}
		}
	}
}

func TestYAMLCodec_SaysWhatIsWrongInItsOwnWords(t *testing.T) {
	t.Parallel()

	const single = "the document is a single value, not a set of keys"

	for src, want := range map[string]string{
		sample + "\n":                                  "app.yaml document 0: line 1: " + single,
		"---\na: 1\n---\n" + sample + "\n":             "app.yaml document 1: line 4: " + single,
		"'sample `quoted` text'\n":                     single,
		"k: !!int " + sample + "\n":                    "a value isn't the !!int its tag says",
		"k: !!float 'sample `quoted` text'\n":          "a value isn't the !!float its tag says",
		"k: !!int |\n  " + sample + "\n  ` as a !!x\n": "a value isn't the !!int its tag says",
		"k: !!null " + sample + "\n":                   "a value isn't the !!null its tag says",
		"!!int " + sample + ": 1\n":                    "a value isn't the !!int its tag says",
		"a: 1\nk: *" + sample + "\n":                   "line 2: an alias names an anchor that isn't defined. Quote a value that starts with *",
		"a: 1\na: " + sample + "\n":                    "already defined at line 1",
		"k: '" + sample + "\n":                         "unexpected end of stream",
	} {
		_, err := config.YAMLCodec{}.Decode("app.yaml", []byte(src))
		require.ErrorIs(t, err, config.ErrBackendParse, src)
		require.ErrorContains(t, err, want, src)
		require.NotContains(t, err.Error(), "sample", src)
	}
}
