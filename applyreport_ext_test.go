package config_test

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config"
)

// hashFile hashes what is on disk now, so a test never compares a report with
// something the Store computed. An absent file hashes as no bytes.
func hashFile(t *testing.T, path string) [sha256.Size]byte {
	t.Helper()

	content, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	return sha256.Sum256(content)
}

func written(t *testing.T, path, content string) string {
	t.Helper()
	writeFile(t, path, content)

	return path
}

func storeOf(t *testing.T, opts ...config.StoreOption) *config.Store {
	t.Helper()

	store, err := config.NewStore(t.Context(), opts...)
	must(t, err)

	return store
}

func nestedIn(t *testing.T, file string) config.Backend {
	t.Helper()

	return config.Nested(storeOf(t, config.WithFiles(config.OS(), file)), "shared", config.NestedPromotable)
}

func TestApplyWithReport_HashesEachFileEitherSideOfTheWrite(t *testing.T) {
	t.Parallel()

	direct := func(_ *testing.T, file string) config.StoreOption { return config.WithFiles(config.OS(), file) }
	plain := func(t *testing.T, dir string) string {
		t.Helper()

		return written(t, filepath.Join(dir, "real.yaml"), twoKeys)
	}

	cases := map[string]struct {
		file  func(t *testing.T, dir string) string
		store func(t *testing.T, file string) config.StoreOption
	}{
		"existing": {file: plain, store: direct},
		"created": {
			file:  func(_ *testing.T, dir string) string { return filepath.Join(dir, "new.yaml") },
			store: direct,
		},
		"several documents": {
			file: func(t *testing.T, dir string) string {
				t.Helper()

				return written(t, filepath.Join(dir, "docs.yaml"), "b: 1\n---\na: 1\n")
			},
			store: direct,
		},
		"symbolic link": {
			file: func(t *testing.T, dir string) string {
				t.Helper()

				return symlink(t, plain(t, dir), filepath.Join(dir, "link.yaml"))
			},
			store: direct,
		},
		"filtered": {file: plain, store: func(_ *testing.T, file string) config.StoreOption {
			return config.WithBackend(config.Filtered(config.NewFileBackend(config.OS(), file), config.Deny("secret")))
		}},
		"constrained": {file: plain, store: func(_ *testing.T, file string) config.StoreOption {
			return config.WithBackend(config.Constrained(config.NewFileBackend(config.OS(), file), config.Forbid("secret")))
		}},
		"nested": {file: plain, store: func(t *testing.T, file string) config.StoreOption {
			t.Helper()

			return config.WithBackend(nestedIn(t, file))
		}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file := tc.file(t, t.TempDir())
			store := storeOf(t, tc.store(t, file))
			change := config.Set("a", 2, config.To(file))

			plan, err := store.Plan(change)
			must(t, err)

			before := hashFile(t, file)

			report, err := store.ApplyWithReport(t.Context(), change)
			must(t, err)

			want := []config.WrittenFile{{Path: plan.Targets()[0].Name, Before: before, After: hashFile(t, file)}}
			if !slices.Equal(report.Files, want) {
				t.Errorf("Files = %+v, want %+v", report.Files, want)
			}

			if before == want[0].After {
				t.Error("the write changed nothing, so this proves nothing")
			}

			if report.Snapshot != store.Snapshot() {
				t.Error("the report's snapshot is not the one published")
			}
		})
	}
}

func TestApplyWithReport_ReportsFilesInTheOrderWritten(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	first := written(t, filepath.Join(dir, "one.yaml"), twoKeys)
	second := written(t, filepath.Join(dir, "two.yaml"), twoKeys)
	kv := newSpellingBackend(map[string]any{"c": 1})

	store := storeOf(t, config.WithFiles(config.OS(), first, second), config.WithBackend(kv))

	report, err := store.ApplyWithReport(t.Context(),
		config.Set("a", 2, config.To(second)), config.Set("c", 2, config.To("kv")), config.Set("a", 3, config.To(first)))
	must(t, err)

	original := sha256.Sum256([]byte(twoKeys))
	want := []config.WrittenFile{
		{Path: second, Before: original, After: hashFile(t, second)},
		{Path: first, Before: original, After: hashFile(t, first)},
	}

	if !slices.Equal(report.Files, want) {
		t.Errorf("Files = %+v, want %+v", report.Files, want)
	}

	report, err = store.ApplyWithReport(t.Context(), config.Set("c", 3, config.To("kv")))
	must(t, err)

	if !kv.committed() || len(report.Files) != 0 {
		t.Errorf("a write to a key-value source reported %+v", report.Files)
	}
}

func TestApplyWithReport_BeforeFollowsAReload(t *testing.T) {
	t.Parallel()

	file := written(t, filepath.Join(t.TempDir(), "real.yaml"), twoKeys)
	store := storeOf(t, config.WithFiles(config.OS(), file))

	writeFile(t, file, twoKeys+"foreign: 1\n")
	must(t, store.Reload(t.Context()))

	before := hashFile(t, file)

	report, err := store.ApplyWithReport(t.Context(), config.Set("a", 2))
	must(t, err)

	if report.Files[0].Before != before {
		t.Error("Before is not the hash of the reloaded file")
	}
}

// renameFS runs a hook around the numbered rename.
type renameFS struct {
	config.FS

	renames int
	hook    func(n int, rename func() error) error
}

func (f *renameFS) Rename(from, to string) error {
	f.renames++

	return f.hook(f.renames, func() error { return f.FS.Rename(from, to) })
}

func TestApplyWithReport_AfterIsWhatWasWrittenNotWhatIsThereNow(t *testing.T) {
	t.Parallel()

	file := written(t, filepath.Join(t.TempDir(), "real.yaml"), twoKeys)

	var atRename [sha256.Size]byte

	filesystem := &renameFS{FS: config.OS(), hook: func(_ int, rename func() error) error {
		if err := rename(); err != nil {
			return err
		}

		atRename = hashFile(t, file)
		writeFile(t, file, "foreign: 1\n")

		return nil
	}}

	report, err := storeOf(t, config.WithFiles(filesystem, file)).ApplyWithReport(t.Context(), config.Set("a", 2))
	must(t, err)

	if report.Files[0].After != atRename {
		t.Error("After is not the hash of the bytes written")
	}
}

func TestApplyWithReport_NoReportWhenTheWriteFails(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	first := written(t, filepath.Join(dir, "one.yaml"), twoKeys)
	second := written(t, filepath.Join(dir, "two.yaml"), twoKeys)
	errRename := errors.New("no space left")

	filesystem := &renameFS{FS: config.OS(), hook: func(n int, rename func() error) error {
		if n == 2 {
			return errRename
		}

		return rename()
	}}

	store := storeOf(t, config.WithFiles(filesystem, first, second))

	report, err := store.ApplyWithReport(t.Context(),
		config.Set("a", 2, config.To(first)), config.Set("a", 2, config.To(second)))
	if !errors.Is(err, errRename) || report != nil {
		t.Errorf("ApplyWithReport = %+v, %v; want a nil report and the rename's error", report, err)
	}

	assertRestored(t, first, true)

	reverted := &oneReadFS{FS: config.OS()}
	store = storeOf(t, config.WithFiles(reverted, first))
	reverted.content = []byte(twoKeys + "foreign: yes\n")

	report, err = store.ApplyWithReport(t.Context(), config.Set("a", 2))
	if !errors.Is(err, config.ErrConflict) || report != nil {
		t.Errorf("ApplyWithReport = %+v, %v; want a nil report and ErrConflict", report, err)
	}
}

func TestApplyWithReport_NotifiesAsApplyDoes(t *testing.T) {
	t.Parallel()

	type apply func(s *config.Store, change config.Change) (*config.Snapshot, int, error)

	for name, run := range map[string]apply{
		"Apply": func(s *config.Store, change config.Change) (*config.Snapshot, int, error) {
			snap, err := s.Apply(t.Context(), change)

			return snap, 1, err
		},
		"ApplyWithReport": func(s *config.Store, change config.Change) (*config.Snapshot, int, error) {
			report, err := s.ApplyWithReport(t.Context(), change)
			if err != nil {
				return nil, 0, err
			}

			return report.Snapshot, len(report.Files), nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file := written(t, filepath.Join(t.TempDir(), "real.yaml"), twoKeys)
			store := storeOf(t, config.WithFiles(config.OS(), file))
			notified := 0

			store.AddObserverFunc(func(config.Observed) error {
				notified++

				return nil
			})

			// The second write settles nothing new, but the file is still replaced.
			for range 2 {
				snap, files, err := run(store, config.Set("a", 2))
				must(t, err)

				if snap != store.Snapshot() || config.NewView(snap).GetInt("a") != 2 {
					t.Error("the snapshot returned is not the one published")
				}

				if files != 1 {
					t.Errorf("%d files reported, want 1", files)
				}
			}

			if notified != 1 {
				t.Errorf("notified %d times, want 1", notified)
			}
		})
	}
}
