package config_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"gitlab.com/phpboyscout/go/config"
)

var patternCases = []struct{ pattern, key string }{
	{"db.host", "db.host"},
	{"db.host", "db.port"},
	{"db.host", "db.host.name"},
	{"DB.Host", "db.host"},
	{"db.host", "DB.HOST"},
	{"db.*", "db.host"},
	{"db.*", "db.primary.host"},
	{"db.*.host", "db.primary.host"},
	{"db.*.host", "db.a.b.host"},
	{"*.host", "db.host"},
	{"db.**", "db.host"},
	{"db.**", "db.primary.host"},
	{"db.**", "cache.host"},
	{"**", "db"},
	{"**", "db.primary.host"},
	{"my key", "my key"},
	{"secret", longSKey},
}

// holding returns YAML in which key holds a value.
func holding(key string) []byte {
	var b strings.Builder

	for depth, seg := range strings.Split(key, ".") {
		if depth > 0 {
			b.WriteString("\n" + strings.Repeat("  ", depth))
		}

		b.WriteString(seg + ":")
	}

	return []byte(b.String() + " held\n")
}

// The oracle is a Store, not the matcher the filters call: MatchPattern calls
// that one too, so comparing the two would prove nothing.
func TestMatchPattern_AgreesWithWhatDenyHides(t *testing.T) {
	t.Parallel()

	matched := 0

	for _, exact := range []bool{false, true} {
		for _, tc := range patternCases {
			backend := config.Filtered(config.NewReaderBackend("held.yaml", holding(tc.key)), config.Deny(tc.pattern))
			opts := []config.StoreOption{config.WithBackend(backend)}

			if exact {
				opts = append(opts, config.WithCaseSensitiveKeys())
			}

			store, err := config.NewStore(context.Background(), opts...)
			if err != nil {
				t.Fatalf("NewStore with Deny(%q): %v", tc.pattern, err)
			}

			hidden := len(store.View().Keys()) == 0
			if got := config.MatchPattern(tc.pattern, tc.key, exact); got != hidden {
				t.Errorf("MatchPattern(%q, %q, %v) = %v, but Deny hides it: %v", tc.pattern, tc.key, exact, got, hidden)
			}

			if hidden {
				matched++
			}
		}
	}

	if matched == 0 || matched == 2*len(patternCases) {
		t.Fatalf("%d of %d cases matched, so the comparison cannot fail one way", matched, 2*len(patternCases))
	}
}

func TestMatchPattern_ASectionMatchesButIsNotHidden(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ pattern, section, key string }{
		{"db", "db", "db.host"},
		{"db.*", "db.primary", "db.primary.host"},
	} {
		if !config.MatchPattern(tc.pattern, tc.section, false) {
			t.Errorf("MatchPattern(%q, %q) = false, want true", tc.pattern, tc.section)
		}

		store, err := config.NewStore(context.Background(), config.WithBackend(
			config.Filtered(config.NewReaderBackend("held.yaml", holding(tc.key)), config.Deny(tc.pattern))))
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}

		if got := store.View().GetString(tc.key); got != "held" {
			t.Errorf("Deny(%q): %s = %q, want it readable", tc.pattern, tc.key, got)
		}
	}
}

func TestMatchPattern_AMalformedKeyMatchesNothing(t *testing.T) {
	t.Parallel()

	for _, key := range []string{"", " ", ".", "db.", ".db", "db..host"} {
		if config.MatchPattern("**", key, false) {
			t.Errorf("MatchPattern(%q, %q) = true, want false", "**", key)
		}
	}
}

func TestValidatePattern(t *testing.T) {
	t.Parallel()

	for _, tc := range patternCases {
		if err := config.ValidatePattern(tc.pattern); err != nil {
			t.Errorf("ValidatePattern(%q) = %v, want nil", tc.pattern, err)
		}
	}

	for pattern, rule := range malformedPatterns {
		err := config.ValidatePattern(pattern)
		if !errors.Is(err, config.ErrInvalidPattern) {
			t.Errorf("ValidatePattern(%q) = %v, want ErrInvalidPattern", pattern, err)

			continue
		}

		if !strings.Contains(err.Error(), `"`+pattern+`"`) || !strings.Contains(err.Error(), rule) {
			t.Errorf("ValidatePattern(%q) = %q, want it to name the pattern and %q", pattern, err, rule)
		}
	}
}

var malformedPatterns = map[string]string{
	"":           "blank segment",
	" ":          "blank segment",
	".db":        "blank segment",
	"db.":        "blank segment",
	"db..host":   "blank segment",
	"db.**.host": "last segment",
	"**.host":    "last segment",
	"db.pass*":   "whole segment",
	"db.***":     "whole segment",
}

func TestFilters_AMalformedPatternIsRefusedAtLoad(t *testing.T) {
	t.Parallel()

	for pattern := range malformedPatterns {
		inner := func() config.Backend { return config.NewReaderBackend("held.yaml", holding("db.password")) }

		for name, backend := range map[string]config.Backend{
			"Allow":              config.Filtered(inner(), config.Allow("db.*", pattern)),
			"Deny":               config.Filtered(inner(), config.Deny("db.*", pattern)),
			"Forbid":             config.Constrained(inner(), config.Forbid("other", pattern)),
			"Deny beneath Allow": config.Filtered(config.Filtered(inner(), config.Deny(pattern)), config.Allow("**")),
		} {
			_, err := config.NewStore(context.Background(), config.WithBackend(backend))
			if !errors.Is(err, config.ErrInvalidPattern) {
				t.Errorf("%s(%q): NewStore err = %v, want ErrInvalidPattern", name, pattern, err)
			}
		}
	}
}
