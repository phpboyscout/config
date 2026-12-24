package config_test

import (
	"context"
	"os"
	"testing"

	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config"
)

// A wrapper that forgot what the one beneath it said would undo it.
func TestCompose_AnOuterWrapperKeepsTheDenialsBeneathIt(t *testing.T) {
	t.Parallel()

	for name, wrap := range map[string]func(config.Backend) config.Backend{
		"constrained": func(b config.Backend) config.Backend { return config.Constrained(b, config.Forbid("other")) },
		"filtered":    func(b config.Backend) config.Backend { return config.Filtered(b, config.Deny("other")) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := filteredFiles(t)
			hidden := config.Filtered(config.NewFileBackend(fsys, "top.yaml"), config.Deny("db.password"))
			store := guardStore(t, config.WithFiles(fsys, "base.yaml"), config.WithBackend(wrap(hidden)))

			if _, err := store.Apply(t.Context(), config.Set("db.password", "new")); err != nil {
				t.Fatal(err)
			}

			if got := body(t, fsys, "top.yaml"); got != filteredBody {
				t.Errorf("the filtered file is now %q", got)
			}
		})
	}
}

func TestCompose_AWrappedNestedStoreStillGuardsItsSecrets(t *testing.T) {
	t.Parallel()

	for name, wrap := range map[string]func(config.Backend) config.Backend{
		"constrained":              func(b config.Backend) config.Backend { return config.Constrained(b, config.Forbid("other")) },
		"filtered":                 func(b config.Backend) config.Backend { return config.Filtered(b, config.Deny("other")) },
		"filtered, hiding secrets": func(b config.Backend) config.Backend { return config.Filtered(b, config.Deny("db.password")) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := leakGuardFiles(t)
			inner := guardStore(t, config.WithFiles(fsys, "inner.yaml"), config.WithBackend(secretsBackend()))
			store := guardStore(t, config.WithFiles(fsys, "outer.yaml"),
				config.WithBackend(wrap(config.Nested(inner, "inner", config.NestedPromotable))))

			_, err := store.Apply(t.Context(), config.Set("db.password", "leaked", config.To("outer.yaml")))
			if !errors.Is(err, config.ErrSensitiveLeak) {
				t.Errorf("Apply() err = %v, want ErrSensitiveLeak", err)
			}

			if _, err := store.Apply(t.Context(), config.Set("a", 2, config.To("outer.yaml"))); err != nil {
				t.Errorf("Apply() to a key that is no secret: %v", err)
			}
		})
	}
}

func TestFiltered_HidingAPlainKeyOfANestedStoreIsNotHidingASecret(t *testing.T) {
	t.Parallel()

	fsys := leakGuardFiles(t)
	inner := guardStore(t, config.WithFiles(fsys, "inner.yaml"), config.WithBackend(secretsBackend()))
	store := guardStore(t, config.WithFiles(fsys, "outer.yaml"),
		config.WithBackend(config.Filtered(config.Nested(inner, "inner", config.NestedPromotable), config.Deny("a"))))

	if _, err := store.Apply(t.Context(), config.Set("a", 2)); err != nil {
		t.Errorf("Apply() err = %v", err)
	}
}

func TestFiltered_AnEmptySectionAtADeniedKeyGoesPast(t *testing.T) {
	t.Parallel()

	fsys := filteredFiles(t)
	store := guardStore(t, config.WithFiles(fsys, "base.yaml"), denied(fsys))

	if _, err := store.Apply(t.Context(), config.Set("db.password", map[string]any{})); err != nil {
		t.Fatal(err)
	}

	if got := body(t, fsys, "top.yaml"); got != filteredBody {
		t.Errorf("the filtered file is now %q", got)
	}
}

// prepare stages edits without a Store's routing, as another backend might.
func prepare(t *testing.T, b config.Backend, edits ...config.Edit) (config.Pending, error) {
	t.Helper()

	layers, err := b.Load(t.Context(), nil)
	must(t, err)

	writable, ok := b.(config.WritableBackend)
	if !ok {
		t.Fatal("not writable")
	}

	for i := range edits {
		if edits[i].Target.Name == "" {
			edits[i].Target = layers[0].Source
		}
	}

	pending, err := writable.Prepare(t.Context(), edits)
	if (pending == nil) != (err != nil) {
		t.Errorf("Prepare() = %v, %v", pending, err)
	}

	return pending, err
}

func TestPrepare_RefusesWhatRoutingWouldNotHaveSent(t *testing.T) {
	t.Parallel()

	fsys := filteredFiles(t)
	file := config.NewFileBackend(fsys, "top.yaml")

	for name, tc := range map[string]struct {
		backend config.Backend
		edit    config.Edit
		want    error
	}{
		"a key the filter denies": {
			config.Filtered(file, config.Deny("db.password")),
			config.Edit{Path: "db.password", Value: "new"}, config.ErrInvalidTarget,
		},
		"a key forbidden beneath the filter": {
			config.Filtered(config.Constrained(file, config.Forbid("extra")), config.Deny("db.password")),
			config.Edit{Path: "extra", Value: "new"}, config.ErrForbiddenKey,
		},
		"a layer the nested store does not have": {
			config.Nested(guardStore(t, config.WithFiles(fsys, "base.yaml")), "inner", config.NestedPromotable),
			config.Edit{Path: "a", Value: 2, Target: config.Source{Name: "elsewhere.yaml"}}, config.ErrInvalidTarget,
		},
	} {
		if _, err := prepare(t, tc.backend, tc.edit); !errors.Is(err, tc.want) {
			t.Errorf("%s: Prepare() err = %v, want %v", name, err, tc.want)
		}
	}

	if got := body(t, fsys, "top.yaml"); got != filteredBody {
		t.Errorf("the file is now %q", got)
	}
}

// Each case has the Store see a.yaml vanish and then reject the read.
func TestStore_ASourceSeenToVanishStillConflicts(t *testing.T) {
	t.Parallel()

	for name, reject := range map[string]func(*testing.T, config.FS, *config.Store) error{
		"reload": func(t *testing.T, _ config.FS, s *config.Store) error { t.Helper(); return s.Reload(t.Context()) },
		"apply elsewhere": func(t *testing.T, _ config.FS, s *config.Store) error {
			t.Helper()

			_, err := s.Apply(t.Context(), config.Set("z", 2))

			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := twoFiles(t)
			foreignEdit(t, fsys, "c.yaml", "z: 1\n")

			store := guardStore(t, config.WithFiles(fsys, "a.yaml", "b.yaml", "c.yaml"))

			must(t, fsys.Remove("a.yaml"))
			foreignEdit(t, fsys, "b.yaml", "y: [\n")

			if err := reject(t, fsys, store); err == nil {
				t.Fatal("precondition: the read should have been rejected")
			}

			if _, err := store.Apply(t.Context(), config.Set("x", 2)); !errors.Is(err, config.ErrConflict) {
				t.Errorf("Apply() err = %v, want ErrConflict", err)
			}

			if _, err := fsys.ReadFile("a.yaml"); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a.yaml came back: %v", err)
			}
		})
	}
}

func TestStore_AReadOfOneKeyInTwoSpellingsStillConflicts(t *testing.T) {
	t.Parallel()

	fsys := twoFiles(t)
	store := guardStore(t, config.WithFiles(fsys, "a.yaml", "b.yaml"))

	const foreign = "x: 1\nX: 2\n"

	foreignEdit(t, fsys, "a.yaml", foreign)

	if err := store.Reload(t.Context()); err == nil {
		t.Fatal("precondition: the reload should fail")
	}

	if _, err := store.Apply(t.Context(), config.Set("x", "mine")); !errors.Is(err, config.ErrConflict) {
		t.Errorf("Apply() err = %v, want ErrConflict", err)
	}

	if got := body(t, fsys, "a.yaml"); got != foreign {
		t.Errorf("a.yaml is now %q", got)
	}
}

func TestStore_AnUnchangedSourceTakesAWriteOnceTheOtherIsPutBack(t *testing.T) {
	t.Parallel()

	fsys := twoFiles(t)
	foreignEdit(t, fsys, "c.yaml", "z: 1\n")

	store := guardStore(t, config.WithFiles(fsys, "a.yaml", "b.yaml", "c.yaml"))

	foreignEdit(t, fsys, "c.yaml", "z: [\n")

	if err := store.Reload(t.Context()); err == nil {
		t.Fatal("precondition: the reload should fail")
	}

	foreignEdit(t, fsys, "c.yaml", "z: 1\n")

	if _, err := store.Apply(t.Context(), config.Set("y", 2)); err != nil {
		t.Errorf("Apply() err = %v", err)
	}
}

// claimsWritable says its layer can be written, and has no way to write it.
type claimsWritable struct{ sensitiveBackend }

func (b claimsWritable) Capabilities() config.Capabilities { return config.Capabilities{} }

func (b claimsWritable) Load(context.Context, []config.Layer) ([]config.Layer, error) {
	return []config.Layer{{Source: config.Source{Kind: "claims", Name: b.name, Writable: true}, Values: b.values}}, nil
}

func TestApply_DiscardsWhatItStagedWhenALaterSourceIsRefused(t *testing.T) {
	t.Parallel()

	fsys := twoFiles(t)

	file, ok := config.NewFileBackend(fsys, "a.yaml").(config.WritableBackend)
	if !ok {
		t.Fatal("not writable")
	}

	counted := &countsDiscards{WritableBackend: file}
	store := guardStore(t, config.WithBackend(counted), config.WithFiles(fsys, "b.yaml"),
		config.WithBackend(claimsWritable{sensitiveBackend{name: "claims", values: map[string]any{"z": 1}}}))

	if _, err := store.Apply(t.Context(), config.Set("x", 2), config.Set("z", 2)); !errors.Is(err, config.ErrNotWritable) {
		t.Fatalf("Apply() err = %v, want ErrNotWritable", err)
	}

	foreignEdit(t, fsys, "b.yaml", "y: 1\nY: 2\n")

	if err := store.Reload(t.Context()); err == nil {
		t.Fatal("precondition: the reload should fail")
	}

	if _, err := store.Apply(t.Context(), config.Set("x", 2), config.Set("y", 2)); !errors.Is(err, config.ErrConflict) {
		t.Fatalf("Apply() err = %v, want ErrConflict", err)
	}

	if counted.discards != 2 {
		t.Errorf("discarded %d staged writes, want 2", counted.discards)
	}
}

type countsDiscards struct {
	config.WritableBackend

	discards int
}

func (b *countsDiscards) Prepare(ctx context.Context, edits []config.Edit) (config.Pending, error) {
	pending, err := b.WritableBackend.Prepare(ctx, edits)

	return countedPending{Pending: pending, backend: b}, err
}

type countedPending struct {
	config.Pending

	backend *countsDiscards
}

func (p countedPending) Discard(ctx context.Context) error {
	p.backend.discards++

	return p.Pending.Discard(ctx)
}

func TestFileBackend_CommitsWithoutAStore(t *testing.T) {
	t.Parallel()

	fsys := twoFiles(t)
	pending, err := prepare(t, config.NewFileBackend(fsys, "a.yaml"), config.Edit{Path: "x", Value: 2})
	must(t, err)
	must(t, pending.Verify(t.Context()))
	must(t, pending.Commit(t.Context()))

	if got := body(t, fsys, "a.yaml"); got != "x: 2\n" {
		t.Errorf("a.yaml is now %q", got)
	}
}

// unreadable fails every read of one file once it is told to.
type unreadable struct {
	config.FS

	name string
	err  error
}

func (f *unreadable) ReadFile(name string) ([]byte, error) {
	if name == f.name && f.err != nil {
		return nil, f.err
	}

	return f.FS.ReadFile(name)
}

func TestApply_SaysWhyTheSecondFileOfABatchWasNotWritten(t *testing.T) {
	t.Parallel()

	failure := errors.New("disk on fire")

	for name, tc := range map[string]struct {
		interfere func(*testing.T, *unreadable)
		want      error
	}{
		"edited by somebody else": {func(t *testing.T, f *unreadable) { t.Helper(); foreignEdit(t, f, "b.yaml", "y: foreign\n") }, config.ErrConflict},
		"cannot be read":          {func(_ *testing.T, f *unreadable) { f.err = failure }, failure},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			files := &unreadable{FS: twoFiles(t), name: "b.yaml"}
			fsys := &renameFS{FS: files, hook: func(n int, rename func() error) error {
				err := rename()
				if n == 1 {
					tc.interfere(t, files)
				}

				return err
			}}

			store := guardStore(t, config.WithFiles(fsys, "a.yaml", "b.yaml"))

			_, err := store.Apply(t.Context(), config.Set("x", 2), config.Set("y", 2))
			if !errors.Is(err, tc.want) || errors.Is(err, config.ErrInvalidTarget) {
				t.Errorf("Apply() err = %v, want %v", err, tc.want)
			}

			if got := body(t, files, "a.yaml"); got != "x: 1\n" {
				t.Errorf("a.yaml was not put back: %q", got)
			}
		})
	}
}
