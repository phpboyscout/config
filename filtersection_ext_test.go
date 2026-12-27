package config_test

import (
	"context"
	"strings"
	"testing"

	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config"
)

// secretFile is a file that says what it holds is secret.
type secretFile struct{ config.WritableBackend }

func (secretFile) Capabilities() config.Capabilities {
	return config.Capabilities{Sensitive: true}
}

// sectionStore is a plain file beneath an empty secret store.
func sectionStore(t *testing.T, plain string, wrap func(config.Backend) config.Backend) (*config.Store, config.FS) {
	t.Helper()

	fsys, err := config.Dir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for name, content := range map[string]string{"plain.yaml": plain, "secret.yaml": "z: 1\n"} {
		if err := fsys.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	secret, ok := config.NewFileBackend(fsys, "secret.yaml").(config.WritableBackend)
	if !ok {
		t.Fatal("a file backend is no longer writable")
	}

	return guardStore(t, config.WithFiles(fsys, "plain.yaml"), config.WithBackend(wrap(secretFile{secret}))), fsys
}

func filterWith(opts ...config.FilterOption) func(config.Backend) config.Backend {
	return func(b config.Backend) config.Backend { return config.Filtered(b, opts...) }
}

func TestFiltered_AWriteHoldingAPermittedSecretKeyIsRefused(t *testing.T) {
	t.Parallel()

	section := config.Set("db", map[string]any{"password": "s3cret", "user": "me"})

	for name, tc := range map[string]struct {
		wrap   func(config.Backend) config.Backend
		change config.Change
	}{
		"section, one key denied":  {filterWith(config.Deny("db.user")), section},
		"section, one key allowed": {filterWith(config.Allow("db.password")), section},
		"section, in caps": {
			filterWith(config.Allow("db.password")),
			config.Set("DB", map[string]any{"PASSWORD": "s3cret", "user": "me"}),
		},
		"map at an allowed key": {
			filterWith(config.Allow("db.password")),
			config.Set("db.password", map[string]any{"value": "s3cret"}),
		},
		"map at an allowed key, in a section": {
			filterWith(config.Allow("db.password")),
			config.Set("db", map[string]any{"password": map[string]any{"value": "s3cret"}}),
		},
		"filter in a filter": {
			func(b config.Backend) config.Backend {
				return config.Filtered(config.Filtered(b, config.Deny("db.user")), config.Allow("db.**"))
			}, section,
		},
		"filter in a constraint": {
			func(b config.Backend) config.Backend {
				return config.Constrained(config.Filtered(b, config.Deny("db.user")), config.Forbid("x"))
			}, section,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store, fsys := sectionStore(t, "a: 1\n", tc.wrap)

			_, err := store.Apply(context.Background(), tc.change)
			if !errors.Is(err, config.ErrSensitiveLeak) {
				t.Fatalf("Apply() err = %v, want ErrSensitiveLeak", err)
			}

			if !strings.Contains(err.Error(), `"db.password"`) || strings.Contains(err.Error(), "s3cret") {
				t.Errorf("the error should name the key and not its value: %v", err)
			}

			if got := body(t, fsys, "plain.yaml"); got != "a: 1\n" {
				t.Errorf("the plain file is now %q", got)
			}

			if got := body(t, fsys, "secret.yaml"); got != "z: 1\n" {
				t.Errorf("the secret file is now %q", got)
			}
		})
	}
}

func TestFiltered_AWriteHoldingNoPermittedSecretKeyGoesPast(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		wrap   func(config.Backend) config.Backend
		change config.Change
	}{
		"section, all denied":   {filterWith(config.Deny("log.*")), config.Set("log", map[string]any{"level": "info"})},
		"section, none allowed": {filterWith(config.Allow("db.password")), config.Set("log", map[string]any{"level": "info"})},
		"map holding a denied key": {
			filterWith(config.Allow("log"), config.Deny("log.level")),
			config.Set("log", map[string]any{"level": "info"}),
		},
		"no key in common to both filters": {
			func(b config.Backend) config.Backend {
				return config.Filtered(config.Filtered(b, config.Allow("log.level")), config.Allow("log.file"))
			}, config.Set("log", map[string]any{"level": "info", "file": "f"}),
		},
		"deeper than a one-segment pattern": {filterWith(config.Allow("log.*")), config.Set("log.a.b", "info")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store, fsys := sectionStore(t, "a: 1\n", tc.wrap)

			if _, err := store.Apply(context.Background(), tc.change); err != nil {
				t.Fatal(err)
			}

			if got := body(t, fsys, "plain.yaml"); !strings.Contains(got, "info") {
				t.Errorf("the plain file is %q", got)
			}
		})
	}
}

func TestFiltered_ASectionTheFileHoldsIsStillSavedThere(t *testing.T) {
	t.Parallel()

	store, fsys := sectionStore(t, "db:\n  user: old\n", filterWith(config.Deny("db.user")))

	if _, err := store.Apply(context.Background(),
		config.Set("db", map[string]any{"host": "h", "user": "me"})); err != nil {
		t.Fatal(err)
	}

	if got := body(t, fsys, "plain.yaml"); !strings.Contains(got, "user: me") {
		t.Errorf("the plain file is %q", got)
	}
}

func TestFiltered_APinnedSecretGoesToItsStoreWhateverTheFileHolds(t *testing.T) {
	t.Parallel()

	for name, plain := range map[string]string{
		"its section": "db:\n  user: old\n",
		"the key":     "db:\n  password: old\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store, fsys := sectionStore(t, plain, filterWith(config.Allow("db.password")))

			_, err := store.Apply(context.Background(), config.Set("db.password", "s3cret", config.To("secret.yaml")))
			if err != nil {
				t.Fatal(err)
			}

			if got := body(t, fsys, "plain.yaml"); got != plain {
				t.Errorf("the plain file is now %q", got)
			}

			if got := store.View().GetString("db.password"); got != "s3cret" {
				t.Errorf("db.password reads as %q", got)
			}
		})
	}
}

func TestFiltered_ASectionPassesOverToTheNextLayer(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		beneath, top func(config.WritableBackend) config.Backend
	}{
		"from a source that isn't secret": {
			beneath: func(b config.WritableBackend) config.Backend { return b },
			top:     func(b config.WritableBackend) config.Backend { return b },
		},
		"to another secret source": {
			beneath: func(b config.WritableBackend) config.Backend { return secretFile{b} },
			top:     func(b config.WritableBackend) config.Backend { return secretFile{b} },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := filteredFiles(t)
			if err := fsys.WriteFile("top.yaml", []byte("z: 1\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			file := func(name string) config.WritableBackend {
				b, ok := config.NewFileBackend(fsys, name).(config.WritableBackend)
				if !ok {
					t.Fatal("a file backend is no longer writable")
				}

				return b
			}

			store := guardStore(t, config.WithBackend(tc.beneath(file("base.yaml"))),
				config.WithBackend(config.Filtered(tc.top(file("top.yaml")), config.Allow("db.password"))))

			if _, err := store.Apply(context.Background(),
				config.Set("db", map[string]any{"password": "s3cret", "user": "me"})); err != nil {
				t.Fatal(err)
			}

			if got := body(t, fsys, "base.yaml"); !strings.Contains(got, "s3cret") {
				t.Errorf("the layer beneath is %q", got)
			}

			if got := body(t, fsys, "top.yaml"); got != "z: 1\n" {
				t.Errorf("the filtered file is now %q", got)
			}
		})
	}
}

func TestFiltered_AKeyBeneathAnAllowedOneNeedsItsOwnPattern(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		allow []string
		in    string
	}{
		"the key alone":            {[]string{"db.password"}, "plain.yaml"},
		"the key and what's below": {[]string{"db.password", "db.password.**"}, "secret.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store, fsys := sectionStore(t, "a: 1\n", filterWith(config.Allow(tc.allow...)))

			if _, err := store.Apply(context.Background(), config.Set("db.password.value", "s3cret")); err != nil {
				t.Fatal(err)
			}

			if got := body(t, fsys, tc.in); !strings.Contains(got, "s3cret") {
				t.Errorf("%s is %q", tc.in, got)
			}
		})
	}
}

func TestFiltered_AnySecretSourcePassedOverKeepsItsKey(t *testing.T) {
	t.Parallel()

	for name, allow := range map[string][2]string{
		"the higher one": {"other", "db.password"},
		"the lower one":  {"db.password", "other"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := filteredFiles(t)
			opts := []config.StoreOption{config.WithFiles(fsys, "base.yaml")}

			for i, file := range []string{"one.yaml", "two.yaml"} {
				b, ok := config.NewFileBackend(fsys, file).(config.WritableBackend)
				if !ok {
					t.Fatal("a file backend is no longer writable")
				}

				opts = append(opts, config.WithBackend(config.Filtered(secretFile{b}, config.Allow(allow[i]))))
			}

			_, err := guardStore(t, opts...).Apply(context.Background(),
				config.Set("db", map[string]any{"password": "s3cret", "user": "me"}))
			if !errors.Is(err, config.ErrSensitiveLeak) {
				t.Errorf("Apply() err = %v, want ErrSensitiveLeak", err)
			}

			if got := body(t, fsys, "base.yaml"); got != "a: 1\n" {
				t.Errorf("the plain file is now %q", got)
			}
		})
	}
}
