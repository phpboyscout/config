package config_test

import (
	"errors"
	"strings"
	"testing"

	"gitlab.com/phpboyscout/go/config"
)

const inheriting = `base: &b
  port: 1
  db:
    port: 1
    host: h
prod:
  <<: *b
  own: x
`

func editYAML(src string, edits ...config.Edit) (string, error) {
	out, err := config.YAMLCodec{}.Apply("app.yaml", []byte(src), edits)

	return string(out), err
}

func TestYAML_EditsAKeyThatIsNotAString(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		src, want string
		edit      config.Edit
	}{
		"set an integer":       {"ports:\n  8080: x\n", "ports:\n  8080: y\n", config.Edit{Path: "ports.8080", Value: "y"}},
		"remove an integer":    {"ports:\n  8080: x\n  a: 1\n", "ports:\n  a: 1\n", config.Edit{Path: "ports.8080", Remove: true}},
		"beneath an integer":   {"ports:\n  8080:\n    a: 1\n", "ports:\n  8080:\n    a: 2\n", config.Edit{Path: "ports.8080.a", Value: 2}},
		"set a boolean":        {"flags:\n  true: 1\n", "flags:\n  true: 2\n", config.Edit{Path: "flags.true", Value: 2}},
		"hexadecimal":          {"m:\n  0x10: a\n", "m:\n  0x10: b\n", config.Edit{Path: "m.16", Value: "b"}},
		"at the top":           {"8080: x\n", "8080: y\n", config.Edit{Path: "8080", Value: "y"}},
		"hexadecimal, at top":  {"0x10: a\n", "0x10: b\n", config.Edit{Path: "0x10", Value: "b"}},
		"only we read as one":  {"m:\n  1_000: a\n", "m:\n  1_000: b\n", config.Edit{Path: "m.1000", Value: "b"}},
		"a date-like value":    {"ports:\n  8080: x\n", "ports:\n  8080: \"2024-01-01\"\n", config.Edit{Path: "ports.8080", Value: "2024-01-01"}},
		"beside its lookalike": {"m:\n  0B11: a\n  \"0b11\": b\n", "m:\n  0B11: a\n  \"0b11\": c\n", config.Edit{Path: "m.0b11", Value: "c"}},
		"capitals, at top":     {"0xAF: a\n", "0xAF: b\n", config.Edit{Path: "0xaf", Value: "b"}},
		"negative":             {"m:\n  -1_000: a\n", "m:\n  -1_000: b\n", config.Edit{Path: "m.-1000", Value: "b"}},
		"with a plus sign":     {"m:\n  +1_000: a\n", "m:\n  +1_000: b\n", config.Edit{Path: "m.1000", Value: "b"}},
		"binary":               {"m:\n  0b11: a\n", "m:\n  0b11: b\n", config.Edit{Path: "m.3", Value: "b"}},
		"binary, at top":       {"0B11: a\n", "0B11: b\n", config.Edit{Path: "0b11", Value: "b"}},
		"quoted, at top":       {"0x10: a\n", "0x10: \"2024-01-01\"\n", config.Edit{Path: "0x10", Value: "2024-01-01"}},
		"quoted, beneath":      {"m:\n  0x10: a\n", "m:\n  0x10: \"2024-01-01\"\n", config.Edit{Path: "m.16", Value: "2024-01-01"}},
		"new beside one":       {"ports:\n  8080: x\n", "ports:\n  8080: x\n  \"9090\": y\n", config.Edit{Path: "ports.9090", Value: "y"}},
	} {
		got, err := editYAML(tc.src, tc.edit)
		if err != nil || got != tc.want {
			t.Errorf("%s: %q, %v; want %q", name, got, err, tc.want)
		}
	}
}

func TestYAML_RefusesToHideWhatAMergeKeyBringsIn(t *testing.T) {
	t.Parallel()

	store := storeWith(t, inheriting)
	if store.View().GetString("prod.db.host") != "h" {
		t.Fatal("the merge key brings nothing in, so this proves nothing")
	}

	for _, edit := range []config.Edit{
		{Path: "prod.db.port", Value: 2},
		{Path: "prod.db.new", Value: 2},
		{Path: "Prod.DB.Port", Value: 2},
		{Path: "prod.port", Remove: true},
		{Path: "prod.db", Remove: true},
		{Path: "prod.db.host", Remove: true},
	} {
		_, err := editYAML(inheriting, edit)
		why := map[bool]string{true: "nothing here to remove", false: "would hide the rest"}[edit.Remove]
		if !errors.Is(err, config.ErrInvalidTarget) || !strings.Contains(err.Error(), "merge key") || !strings.Contains(err.Error(), why) {
			t.Errorf("%s (remove %t): %v, want ErrInvalidTarget", edit.Path, edit.Remove, err)
		}
	}
}

func TestYAML_FindsWhatAMergeKeyBringsInWhereTheEditIs(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		src  string
		edit config.Edit
	}{
		"in a second document": {"a: 1\n---\n" + inheriting, config.Edit{Path: "prod.db.port", Value: 2, Document: 1}},
		"under capitals":       {"base: &b\n  DB: {Port: 1}\nprod:\n  <<: *b\n", config.Edit{Path: "prod.db.port", Value: 2}},
	} {
		if got, err := editYAML(tc.src, tc.edit); !errors.Is(err, config.ErrInvalidTarget) {
			t.Errorf("%s: %q, %v; want ErrInvalidTarget", name, got, err)
		}
	}
}

func TestYAML_StillEditsBesideAMergeKey(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		from, to, path string
		value          any
	}{
		"override an inherited value":   {"  own: x\n", "  own: x\n  port: 2\n", "prod.port", 2},
		"its own key":                   {"own: x", "own: y", "prod.own", "y"},
		"remove its own key":            {"  own: x\n", "", "prod.own", nil},
		"a new section":                 {"  own: x\n", "  own: x\n  log:\n    level: info\n", "prod.log.level", "info"},
		"where it is defined":           {"host: h", "host: i", "base.db.host", "i"},
		"remove what is nowhere":        {"", "", "prod.nothing", nil},
		"remove beneath what is a leaf": {"", "", "prod.port.deeper", nil},
	} {
		got, err := editYAML(inheriting, config.Edit{Path: tc.path, Value: tc.value, Remove: tc.value == nil})
		if want := strings.Replace(inheriting, tc.from, tc.to, 1); err != nil || got != want {
			t.Errorf("%s: %v\n%s\nwant\n%s", name, err, got, want)
		}
	}

	replaced, err := editYAML(inheriting, config.Edit{Path: "prod.db", Value: map[string]any{"port": 2}}, config.Edit{Path: "prod.db.port", Value: 3})
	if err != nil || !strings.Contains(replaced, "  db:\n    port: 3\n") {
		t.Errorf("a section written out in full can be edited: %v\n%s", err, replaced)
	}

	revealed, err := editYAML(inheriting+"  port: 5\n", config.Edit{Path: "prod.port", Remove: true})
	if err != nil || revealed != inheriting {
		t.Errorf("removing an override: %v\n%s", err, revealed)
	}
}

func TestYAML_AddsBesideAnAliasUsedAsAKey(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ src, path, want string }{
		{"a: &k 80\n*k : x\n", "b", "a: &k 80\n*k : x\nb: 1\n"},
		{"a: &k 80\nm:\n  *k : x\n", "m.b", "a: &k 80\nm:\n  *k : x\n  b: 1\n"},
	} {
		if got, err := editYAML(tc.src, config.Edit{Path: tc.path, Value: 1}); err != nil || got != tc.want {
			t.Errorf("%s: %q, %v; want %q", tc.path, got, err, tc.want)
		}
	}
}

func TestYAML_RefusesAnEditWithNoPath(t *testing.T) {
	t.Parallel()

	for _, edit := range []config.Edit{{Value: 2}, {Remove: true}} {
		if _, err := editYAML("a: 1\n", edit); !errors.Is(err, config.ErrInvalidTarget) {
			t.Errorf("remove %t: %v, want ErrInvalidTarget", edit.Remove, err)
		}
	}
}
