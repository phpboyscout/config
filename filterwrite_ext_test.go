package config_test

import (
	"context"
	"strings"
	"testing"

	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config"
)

const filteredBody = "db:\n  host: h\n  password: p\nport: 1\n"

func filteredFiles(t *testing.T) config.FS {
	t.Helper()

	fsys, err := config.Dir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for name, body := range map[string]string{"base.yaml": "a: 1\n", "top.yaml": filteredBody} {
		if err := fsys.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return fsys
}

func denied(fsys config.FS) config.StoreOption {
	return config.WithBackend(config.Filtered(config.NewFileBackend(fsys, "top.yaml"), config.Deny("db.password")))
}

func body(t *testing.T, fsys config.FS, name string) string {
	t.Helper()

	data, err := fsys.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestFiltered_AWriteKeepsDeniedKeysHidden(t *testing.T) {
	t.Parallel()

	for name, wrap := range map[string]func(config.StoreOption) config.StoreOption{
		"on its own": func(o config.StoreOption) config.StoreOption { return o },
		"in a nested store": func(o config.StoreOption) config.StoreOption {
			return config.WithBackend(config.Nested(guardStore(t, o), "inner", config.NestedPromotable))
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := guardStore(t, wrap(denied(filteredFiles(t))))

			snap, err := store.Apply(context.Background(), config.Set("port", 2, config.To("top.yaml")))
			if err != nil {
				t.Fatal(err)
			}

			if snap.Has("db.password") || store.View().Has("db.password") {
				t.Error("the write published a key the filter denies")
			}

			if !snap.Has("db.host") {
				t.Error("the write hid a permitted key")
			}
		})
	}
}

func TestFiltered_AWriteToADeniedKeyGoesPast(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]config.Change{
		"the key":     config.Set("db.password", "new"),
		"in caps":     config.Set("DB.Password", "new"),
		"its section": config.Set("db", map[string]any{"password": "new"}),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := filteredFiles(t)
			store := guardStore(t, config.WithFiles(fsys, "base.yaml"), denied(fsys))

			plan, err := store.Plan(change)
			if err != nil {
				t.Fatal(err)
			}

			if got := plan.Operations[0].Target.Name; got != "base.yaml" {
				t.Errorf("planned for %s, want base.yaml", got)
			}

			if _, err := store.Apply(context.Background(), change); err != nil {
				t.Fatal(err)
			}

			if got := body(t, fsys, "top.yaml"); got != filteredBody {
				t.Errorf("the filtered file is now %q", got)
			}

			if got := body(t, fsys, "base.yaml"); got == "a: 1\n" {
				t.Error("nothing was written to the layer beneath")
			}
		})
	}
}

func TestFiltered_AWriteToADeniedKeyIsRefusedWithNowhereElseToGo(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		change config.Change
		want   error
	}{
		"routed":         {config.Set("db.password", "new"), config.ErrNoWritableLayer},
		"pinned":         {config.Set("db.password", "new", config.To("top.yaml")), config.ErrInvalidTarget},
		"removed":        {config.Remove("db.password"), config.ErrNoWritableLayer},
		"pinned removal": {config.Remove("db.password", config.To("top.yaml")), config.ErrInvalidTarget},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := filteredFiles(t)

			if _, err := guardStore(t, denied(fsys)).Apply(context.Background(), tc.change); !errors.Is(err, tc.want) {
				t.Errorf("Apply() err = %v, want %v", err, tc.want)
			}

			if got := body(t, fsys, "top.yaml"); got != filteredBody {
				t.Errorf("the filtered file is now %q", got)
			}
		})
	}

	for name, change := range map[string]config.Change{
		"nested, pinned":         config.Set("db.password", "new", config.To("top.yaml")),
		"nested, pinned removal": config.Remove("db.password", config.To("top.yaml")),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := filteredFiles(t)
			inner := guardStore(t, denied(fsys))
			store := guardStore(t, config.WithBackend(config.Nested(inner, "inner", config.NestedPromotable)))

			if _, err := store.Apply(context.Background(), change); !errors.Is(err, config.ErrInvalidTarget) {
				t.Errorf("Apply() err = %v, want ErrInvalidTarget", err)
			}

			if got := body(t, fsys, "top.yaml"); got != filteredBody {
				t.Errorf("the filtered file is now %q", got)
			}
		})
	}
}

func TestFiltered_AnAllowListTakesTheKeysItShows(t *testing.T) {
	t.Parallel()

	fsys := filteredFiles(t)
	store := guardStore(t, config.WithBackend(
		config.Filtered(config.NewFileBackend(fsys, "top.yaml"), config.Allow("db.*"))))

	if _, err := store.Apply(context.Background(), config.Set("db", map[string]any{"host": "h2"})); err != nil {
		t.Errorf("Set of a section holding only a permitted key: %v", err)
	}

	if _, err := store.Apply(context.Background(), config.Remove("db")); err != nil {
		t.Errorf("Remove of a section the store shows: %v", err)
	}
}

func TestFiltered_ASectionHidingKeysIsNotReplacedOrRemoved(t *testing.T) {
	t.Parallel()

	plain := func(o config.StoreOption) config.StoreOption { return o }
	nested := func(o config.StoreOption) config.StoreOption {
		return config.WithBackend(config.Nested(guardStore(t, o), "inner", config.NestedPromotable))
	}
	host := map[string]any{"host": "x"}

	for name, tt := range map[string]struct {
		change config.Change
		wrap   func(config.StoreOption) config.StoreOption
	}{
		"replaced":                   {config.Set("db", host), plain},
		"replaced, in caps":          {config.Set("DB", host), plain},
		"replaced by a scalar":       {config.Set("db", "x"), plain},
		"replaced, pinned":           {config.Set("db", host, config.To("top.yaml")), plain},
		"removed":                    {config.Remove("db"), plain},
		"replaced in a nested store": {config.Set("db", host, config.To("top.yaml")), nested},
	} {
		t.Run(name, func(t *testing.T) {
			fsys := filteredFiles(t)
			store := guardStore(t, tt.wrap(denied(fsys)))

			_, err := store.Apply(context.Background(), tt.change)
			if !errors.Is(err, config.ErrInvalidTarget) {
				t.Fatalf("Apply() err = %v, want ErrInvalidTarget", err)
			}

			if strings.Contains(strings.ToLower(err.Error()), "password") {
				t.Errorf("the error names the hidden key: %v", err)
			}

			if got := body(t, fsys, "top.yaml"); got != filteredBody {
				t.Errorf("the file is now %q", got)
			}
		})
	}
}

func TestFiltered_ASectionHeldEntirelyOutOfSightIsKept(t *testing.T) {
	t.Parallel()

	fsys := filteredFiles(t)
	store := guardStore(t, config.WithBackend(config.Filtered(
		config.NewFileBackend(fsys, "top.yaml"), config.Deny("db.password", "db.host"))))

	_, err := store.Apply(context.Background(), config.Set("db", map[string]any{"name": "x"}))
	if !errors.Is(err, config.ErrInvalidTarget) {
		t.Fatalf("Apply() err = %v, want ErrInvalidTarget", err)
	}

	if got := body(t, fsys, "top.yaml"); got != filteredBody {
		t.Errorf("the file is now %q", got)
	}
}

func TestFiltered_VisibleKeysBesideAHiddenOneStayWritable(t *testing.T) {
	t.Parallel()

	fsys := filteredFiles(t)
	store := guardStore(t, denied(fsys))

	for _, change := range []config.Change{
		config.Set("db.host", "x"),
		config.Set("db.replica", map[string]any{"host": "y"}),
		config.Remove("db.replica"),
		config.Remove("db.host"),
	} {
		if _, err := store.Apply(context.Background(), change); err != nil {
			t.Fatalf("%s: %v", change.Path, err)
		}
	}

	if got, want := body(t, fsys, "top.yaml"), "db:\n  password: p\nport: 1\n"; got != want {
		t.Errorf("the file is %q, want %q", got, want)
	}
}

func TestFiltered_AKeyHiddenInOneDocumentLeavesTheOthersWritable(t *testing.T) {
	t.Parallel()

	fsys := filteredFiles(t)
	if err := fsys.WriteFile("top.yaml", []byte("db:\n  password: p\n---\ndb:\n  host: h\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	store := guardStore(t, denied(fsys))
	section := map[string]any{"host": "x"}

	if _, err := store.Apply(context.Background(), config.Set("db", section, config.ToDocument("top.yaml", 1))); err != nil {
		t.Fatal(err)
	}

	if got, want := body(t, fsys, "top.yaml"), "db:\n  password: p\n---\ndb:\n  host: x\n"; got != want {
		t.Errorf("the file is %q, want %q", got, want)
	}

	_, err := store.Apply(context.Background(), config.Set("db", section, config.ToDocument("top.yaml", 0)))
	if !errors.Is(err, config.ErrInvalidTarget) {
		t.Errorf("Apply() err = %v, want ErrInvalidTarget", err)
	}
}
