package config_test

import (
	"maps"
	"slices"
	"testing"

	"gitlab.com/phpboyscout/go/config"
)

type pointedAt struct {
	Port int `config:"port" validate:"required"`
}

type linked struct {
	Name string `config:"name"`
	Next *linked
	Side *struct {
		Back *linked
		Mark string `config:"mark"`
	}
}

func TestNewSchema_APointerToAStructIsASection(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		shape any
		want  []string
	}{
		"like the struct itself": {struct{ Server *pointedAt }{}, []string{"server.port"}},
		"through two pointers":   {struct{ Server **pointedAt }{}, []string{"server.port"}},
		"the same type twice":    {struct{ A, B *pointedAt }{}, []string{"a.port", "b.port"}},
		"embedded":               {struct{ *PointedAt }{}, []string{"port"}},
		"two sections deep":      {struct{ Outer *struct{ Server *pointedAt } }{}, []string{"outer.server.port"}},
		"one that leads to itself": {
			linked{}, []string{"name", "side.mark"},
		},
	} {
		schema, err := config.NewSchema(config.WithStructSchema(tc.shape))
		if err != nil {
			t.Errorf("%s: %v", name, err)

			continue
		}

		if got := slices.Sorted(maps.Keys(schema.Fields())); !slices.Equal(got, tc.want) {
			t.Errorf("%s: keys = %v, want %v", name, got, tc.want)
		}
	}

	schema, err := config.NewSchema(config.WithStructSchema(struct{ Server *pointedAt }{}))
	if err != nil {
		t.Fatal(err)
	}

	if storeWith(t, "other: 1").View().Validate(schema).Valid() {
		t.Error("a missing server.port passed")
	}
}

type PointedAt = pointedAt
