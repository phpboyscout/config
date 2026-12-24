package config_test

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config"
)

type apiVersion string

func TestApply_AStringReadsBackAsTheStringGiven(t *testing.T) {
	t.Parallel()

	for _, text := range []string{
		"2022-06-28", "2024-01-01T00:00:00Z", "2001-12-14 21:59:43.10 -5",
		"1_000", "1__0", "0_1", "0b11", "0B1", "0X1", "0O7", "<<",
		"yes", "null", "~", "017", "1e3", ".inf", "12:30:45", "=", "", "a: b", "# no", "line\nline", "plain",
	} {
		for name, tt := range map[string]struct {
			value any
			read  func(v *config.View) any
			want  any
		}{
			"alone":       {text, func(v *config.View) any { return v.Get("v") }, text},
			"typed":       {apiVersion(text), func(v *config.View) any { return v.Get("v") }, text},
			"in a list":   {[]string{"x", text}, func(v *config.View) any { return v.Get("v") }, []any{"x", text}},
			"in a map":    {map[string]any{"x": text}, func(v *config.View) any { return v.Get("v.x") }, text},
			"deeper down": {[]any{map[string]any{"x": []string{text}}}, func(v *config.View) any { return v.Get("v") }, []any{map[string]any{"x": []any{text}}}},
		} {
			t.Run(fmt.Sprintf("%q %s", text, name), func(t *testing.T) {
				t.Parallel()

				fsys := config.NewMemFS()
				must(t, fsys.WriteFile("app.yaml", []byte("a: 1\n"), 0o600))

				store := guardStore(t, config.WithFiles(fsys, "app.yaml"))

				_, err := store.Apply(context.Background(), config.Set("v", tt.value))
				must(t, err)

				for range 2 {
					if got := tt.read(store.View()); !reflect.DeepEqual(got, tt.want) {
						t.Errorf("read back %#v, want %#v from\n%s", got, tt.want, body(t, fsys, "app.yaml"))
					}

					must(t, store.Reload(context.Background()))
				}
			})
		}
	}
}

func TestApply_AKeyReadsBackAsTheKeyGiven(t *testing.T) {
	t.Parallel()

	for _, key := range []string{"2022-06-28", "1_0", "0b11", "<<", "plain"} {
		for name, change := range map[string]config.Change{
			"last":     config.Set("v."+key, "x"),
			"on a way": config.Set("v."+key+".y", "x"),
			"in a map": config.Set("v", map[string]any{key: "x"}),
		} {
			t.Run(key+" "+name, func(t *testing.T) {
				t.Parallel()

				fsys := config.NewMemFS()
				must(t, fsys.WriteFile("app.yaml", []byte("v:\n  a: 1\n"), 0o600))

				store := guardStore(t, config.WithFiles(fsys, "app.yaml"))

				_, err := store.Apply(context.Background(), change)
				must(t, err)

				if !store.View().Has("v." + key) {
					t.Errorf("the key isn't there in\n%s", body(t, fsys, "app.yaml"))
				}
			})
		}
	}
}

func TestApply_QuotesOnlyWhatItWroteAndOnlyWhereNeeded(t *testing.T) {
	t.Parallel()

	fsys := config.NewMemFS()
	must(t, fsys.WriteFile("app.yaml", []byte("theirs: 2022-06-28 # kept\nid: 1_000\n"), 0o600))

	store := guardStore(t, config.WithFiles(fsys, "app.yaml"))

	_, err := store.Apply(context.Background(),
		config.Set("id", "1_000"),
		config.Set("name", "plain"),
		config.Set("when", time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)))
	must(t, err)

	got := body(t, fsys, "app.yaml")
	for _, want := range []string{"theirs: 2022-06-28 # kept\n", "id: \"1_000\"\n", "name: plain\n", "when: !<tag:yaml.org,2002:timestamp> 2024-01-02T00:00:00Z\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("the file lacks %q:\n%s", want, got)
		}
	}
}

func TestApply_QuotesEveryStringOneChangeWrites(t *testing.T) {
	t.Parallel()

	fsys := config.NewMemFS()
	must(t, fsys.WriteFile("app.yaml", []byte("a: 1\n"), 0o600))

	store := guardStore(t, config.WithFiles(fsys, "app.yaml"))

	_, err := store.Apply(context.Background(), config.Set("v", map[string]any{"0b11": []string{"1_000", "2022-06-28"}}))
	must(t, err)

	if got, want := store.View().Get("v"), any(map[string]any{"0b11": []any{"1_000", "2022-06-28"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("read back %#v, want %#v from\n%s", got, want, body(t, fsys, "app.yaml"))
	}
}

func TestApply_LeavesAKeyThatIsAlreadyAString(t *testing.T) {
	t.Parallel()

	for _, key := range []string{"'0b11'", "!!str 0b11"} {
		fsys := config.NewMemFS()
		must(t, fsys.WriteFile("app.yaml", []byte(key+":\n  x: 1\n"), 0o600))

		store := guardStore(t, config.WithFiles(fsys, "app.yaml"))

		_, err := store.Apply(context.Background(), config.Set("0b11.x", 2))
		must(t, err)

		if got, want := body(t, fsys, "app.yaml"), key+":\n  x: 2\n"; got != want {
			t.Errorf("the file is %q, want %q", got, want)
		}
	}
}

func TestYAMLCodec_QuotesInTheDocumentAndUnderTheKeysItWrote(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		body, want string
		edit       config.Edit
	}{
		"a second document": {
			"a: 1\n---\na: 1\n", "a: 1\n---\na: \"1_000\"\n",
			config.Edit{Path: "a", Value: "1_000", Document: 1},
		},
		"keys spelt in another case": {
			"Server:\n  When: x\n", "Server:\n  When: \"2022-06-28\"\n",
			config.Edit{Path: "server.when", Value: "2022-06-28"},
		},
	} {
		got, err := config.YAMLCodec{}.Apply("app.yaml", []byte(tc.body), []config.Edit{tc.edit})
		must(t, err)

		if string(got) != tc.want {
			t.Errorf("%s: the file is %q, want %q", name, got, tc.want)
		}
	}
}

func TestYAMLCodec_RefusesADocumentThatIsNotThere(t *testing.T) {
	t.Parallel()

	_, err := config.YAMLCodec{}.Apply("app.yaml", []byte("a: 1\n"), []config.Edit{{Path: "a", Value: 2, Document: 1}})
	if !errors.Is(err, config.ErrInternal) {
		t.Errorf("Apply() err = %v, want ErrInternal", err)
	}
}
