package config_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config"
)

type refusingWrites struct {
	config.FS

	dir     string
	renamed []string
}

func (r *refusingWrites) WriteFile(name string, data []byte, perm fs.FileMode) error {
	if filepath.Dir(name) == r.dir {
		return fs.ErrPermission
	}

	return r.FS.WriteFile(name, data, perm)
}

func (r *refusingWrites) Rename(from, to string) error {
	r.renamed = append(r.renamed, to)

	return r.FS.Rename(from, to)
}

func twoDirectories(t *testing.T) (string, string) {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "b"), 0o700))

	first, second := filepath.Join(dir, "a.yaml"), filepath.Join(dir, "b", "b.yaml")
	require.NoError(t, os.WriteFile(first, []byte("a: 1\n"), 0o600))
	require.NoError(t, os.WriteFile(second, []byte("b: 1\n"), 0o600))

	return first, second
}

func leftovers(t *testing.T, dirs ...string) []string {
	t.Helper()

	var found []string

	for _, dir := range dirs {
		names, err := filepath.Glob(filepath.Join(dir, "*yamldoc-tmp"))
		require.NoError(t, err)

		found = append(found, names...)
	}

	return found
}

func TestApply_AFileThatCannotBeStagedStopsTheWriteBeforeAnyIsReplaced(t *testing.T) {
	t.Parallel()

	first, second := twoDirectories(t)

	for name, wrap := range map[string]func(config.Backend) config.Backend{
		"plain":    func(b config.Backend) config.Backend { return b },
		"filtered": func(b config.Backend) config.Backend { return config.Filtered(b, config.Allow("a", "b")) },
		"nested": func(b config.Backend) config.Backend {
			inner, err := config.NewStore(t.Context(), config.WithBackend(b))
			require.NoError(t, err)

			return config.Nested(inner, "inner "+b.ID(), config.NestedPromotable)
		},
	} {
		t.Run(name, func(t *testing.T) {
			fsys := &refusingWrites{FS: config.OS(), dir: filepath.Dir(second)}

			store, err := config.NewStore(t.Context(),
				config.WithBackend(wrap(config.NewCodecBackend(fsys, first, config.YAMLCodec{}))),
				config.WithBackend(wrap(config.NewCodecBackend(fsys, second, config.YAMLCodec{}))))
			require.NoError(t, err)

			_, err = store.Apply(t.Context(),
				config.Set("a", 2, config.To(first)), config.Set("b", 2, config.To(second)))
			require.ErrorIs(t, err, fs.ErrPermission)
			require.NotErrorIs(t, err, config.ErrPartialCommit)
			require.Empty(t, fsys.renamed)
			require.Empty(t, leftovers(t, filepath.Dir(first), filepath.Dir(second)))
		})
	}
}

type refusingRename struct {
	config.FS

	target string
}

func (r refusingRename) Rename(from, to string) error {
	if to == r.target {
		return fs.ErrPermission
	}

	return r.FS.Rename(from, to)
}

func TestApply_UndoReplacesTheFileInOneStep(t *testing.T) {
	t.Parallel()

	first, second := twoDirectories(t)

	store, err := config.NewStore(t.Context(), config.WithFiles(refusingRename{config.OS(), second}, first, second))
	require.NoError(t, err)

	// Rename needs only the directory, so a read-only file can be written, and
	// has to be put back the same way.
	require.NoError(t, os.Chmod(first, 0o400))

	_, err = store.Apply(t.Context(), config.Set("a", 2), config.Set("b", 2))
	require.ErrorIs(t, err, fs.ErrPermission)
	require.NotErrorIs(t, err, config.ErrPartialCommit)

	raw, err := os.ReadFile(first)
	require.NoError(t, err)
	require.Equal(t, "a: 1\n", string(raw))

	info, err := os.Stat(first)
	require.NoError(t, err)
	require.Equal(t, fs.FileMode(0o400), info.Mode())
	require.Empty(t, leftovers(t, filepath.Dir(first), filepath.Dir(second)))
}

// readsLinks gives back what wrapping an FS hides.
type readsLinks struct{ config.FS }

func (readsLinks) Readlink(name string) (string, error) { return os.Readlink(name) }

func TestApply_UndoPutsBackWhatALinkPointsAt(t *testing.T) {
	t.Parallel()

	first, second := twoDirectories(t)
	link := filepath.Join(filepath.Dir(first), "a", "link.yaml")
	require.NoError(t, os.Mkdir(filepath.Dir(link), 0o700))
	require.NoError(t, os.Symlink(first, link))

	// Nothing may be staged beside the link, which can be on another filesystem.
	fsys := &refusingWrites{FS: config.OS(), dir: filepath.Dir(link)}

	store, err := config.NewStore(t.Context(), config.WithFiles(readsLinks{refusingRename{fsys, second}}, link, second))
	require.NoError(t, err)

	_, err = store.Apply(t.Context(), config.Set("a", 2), config.Set("b", 2))
	require.ErrorIs(t, err, fs.ErrPermission)
	require.NotErrorIs(t, err, config.ErrPartialCommit)

	require.Equal(t, []string{first, first}, fsys.renamed, "replaced, then put back")

	points, err := os.Readlink(link)
	require.NoError(t, err)
	require.Equal(t, first, points)

	raw, err := os.ReadFile(first)
	require.NoError(t, err)
	require.Equal(t, "a: 1\n", string(raw))
}

func TestApply_NamesTheNestedFileThatCannotBeStaged(t *testing.T) {
	t.Parallel()

	first, second := twoDirectories(t)
	fsys := &refusingWrites{FS: config.OS(), dir: filepath.Dir(second)}

	inner, err := config.NewStore(t.Context(), config.WithFiles(fsys, first, second))
	require.NoError(t, err)

	store, err := config.NewStore(t.Context(), config.WithBackend(config.Nested(inner, "inner", config.NestedPromotable)))
	require.NoError(t, err)

	_, err = store.Apply(t.Context(), config.Set("a", 2, config.To(first)), config.Set("b", 2, config.To(second)))
	require.ErrorIs(t, err, fs.ErrPermission)
	require.ErrorContains(t, err, "inner → "+second)
	require.NotContains(t, err.Error(), first)
}

// failingUndo refuses to replace target, and tears the next file staged after that.
type failingUndo struct {
	config.FS

	target string
	undo   bool
	staged int
}

func (f *failingUndo) WriteFile(name string, data []byte, perm fs.FileMode) error {
	if f.undo {
		_ = f.FS.WriteFile(name, data[:1], perm)

		return errDiskFull
	}

	f.staged++

	return f.FS.WriteFile(name, data, perm)
}

func (f *failingUndo) Rename(from, to string) error {
	if to == f.target {
		f.undo = true

		return fs.ErrPermission
	}

	return f.FS.Rename(from, to)
}

var errDiskFull = errors.New("disk full")

func TestApply_AnUndoThatCannotBeStagedReplacesNothing(t *testing.T) {
	t.Parallel()

	first, second := twoDirectories(t)
	fsys := &failingUndo{FS: config.OS(), target: second}

	store, err := config.NewStore(t.Context(), config.WithFiles(fsys, first, second))
	require.NoError(t, err)

	_, err = store.Apply(t.Context(), config.Set("a", 2), config.Set("b", 2))
	require.ErrorIs(t, err, config.ErrPartialCommit)
	require.ErrorIs(t, err, errDiskFull)
	require.Equal(t, 2, fsys.staged, "each file is staged once")

	raw, err := os.ReadFile(first)
	require.NoError(t, err)
	require.Equal(t, "a: 2\n", string(raw))
	require.Empty(t, leftovers(t, filepath.Dir(first), filepath.Dir(second)))
}
