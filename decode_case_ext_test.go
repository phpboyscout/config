package config_test

import (
	"context"
	"testing"

	"github.com/spf13/pflag"

	"gitlab.com/phpboyscout/go/config"
	"gitlab.com/phpboyscout/go/config/cliflags"
)

// longSKey equals "secret" under Unicode case folding and differs from it under
// lower-casing, which is how the Store compares keys.
const longSKey = "ſecret"

type decodedSection struct{ Secret string }

func decodeSection(t *testing.T, opts ...config.StoreOption) (string, *config.View) {
	t.Helper()

	store, err := config.NewStore(context.Background(), opts...)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	var got decodedSection
	if err := store.View().UnmarshalKey("srv", &got); err != nil {
		t.Fatalf("UnmarshalKey: %v", err)
	}

	return got.Secret, store.View()
}

func sectionBackend(key string) config.Backend {
	return config.NewReaderBackend("planted.yaml", []byte("srv:\n  "+key+": planted\n"))
}

func TestDecode_AFieldIsFilledOnlyByAKeyTheStoreCallsTheSame(t *testing.T) {
	t.Parallel()

	for key, want := range map[string]string{"secret": "planted", "SECRET": "planted", longSKey: ""} {
		got, view := decodeSection(t, config.WithBackend(sectionBackend(key)))
		if got != want {
			t.Errorf("key %q: decoded %q, want %q", key, got, want)
		}

		if read := view.GetString("srv.secret"); read != got {
			t.Errorf("key %q: decoded %q but GetString reads %q", key, got, read)
		}
	}
}

func TestDecode_ABoundedSourceCannotFillTheBoundedField(t *testing.T) { //nolint:paralleltest // t.Setenv
	t.Setenv("DECODECASE_SRV_"+longSKey, "planted")

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.String("srv-"+longSKey, "", "")

	if err := flags.Parse([]string{"--srv-" + longSKey + "=planted"}); err != nil {
		t.Fatalf("Parse: %v", err)
	}

	deny := config.Deny("srv.secret")

	for name, backend := range map[string]config.Backend{
		"file behind Deny":   config.Filtered(sectionBackend(longSKey), deny),
		"env behind Deny":    config.Filtered(config.NewEnvBackend("DECODECASE"), deny),
		"flag behind Deny":   config.Filtered(cliflags.NewBackend(flags), deny),
		"file behind Forbid": config.Constrained(sectionBackend(longSKey), config.Forbid("srv.secret")),
	} {
		if got, _ := decodeSection(t, config.WithBackend(backend)); got != "" {
			t.Errorf("%s: decoded %q, want nothing", name, got)
		}

		base := config.WithBackend(config.NewReaderBackend("base.yaml", []byte("srv:\n  secret: real\n")))
		if got, _ := decodeSection(t, base, config.WithBackend(backend)); got != "real" {
			t.Errorf("%s over a base layer: decoded %q, want the base's value", name, got)
		}
	}
}
