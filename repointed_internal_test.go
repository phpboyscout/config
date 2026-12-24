package config

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/require"
)

type neverAsked struct{ t *testing.T }

func (n neverAsked) Watch(_ context.Context, paths []string, _ func()) (func(), error) {
	n.t.Errorf("polling %v", paths)

	return func() {}, nil
}

func nativeWatcher(t *testing.T) (*fsnotifyWatcher, string) {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	path := filepath.Join(dir, "app.yaml")
	require.NoError(t, os.WriteFile(path, []byte("a: 1\n"), 0o600))

	resolve, ok := realPathResolver(OS())
	require.True(t, ok)

	return &fsnotifyWatcher{fs: OS(), resolve: resolve, fallback: neverAsked{t}}, path
}

func TestWatch_AFileReachedThroughNoLinkIsNotPolled(t *testing.T) {
	t.Parallel()

	w, path := nativeWatcher(t)

	stop, err := w.Watch(t.Context(), []string{path}, func() {})
	require.NoError(t, err)
	stop()
}

func TestRegister_PollsWhatTheSystemWillNotWatch(t *testing.T) {
	t.Parallel()

	w, path := nativeWatcher(t)

	closed, err := fsnotify.NewWatcher()
	require.NoError(t, err)
	require.NoError(t, closed.Close())

	watched, polled := w.register(closed, []string{path})
	require.Zero(t, watched)
	require.Equal(t, []string{path}, polled)
}

func TestWatch_AFileInADirFSIsNotPolled(t *testing.T) {
	t.Parallel()

	w, path := nativeWatcher(t)

	fsys, err := Dir(filepath.Dir(path))
	require.NoError(t, err)

	resolve, ok := realPathResolver(fsys)
	require.True(t, ok)

	w.fs, w.resolve = fsys, resolve

	stop, err := w.Watch(t.Context(), []string{filepath.Base(path)}, func() {})
	require.NoError(t, err)
	stop()
}

func TestThroughLink(t *testing.T) {
	t.Parallel()

	_, path := nativeWatcher(t)
	dir, name := filepath.Split(path)

	for path, want := range map[string]bool{
		path:                     false,
		dir + "./" + name:        false,
		filepath.Join(dir, "no"): true,
	} {
		require.Equal(t, want, throughLink(path), path)
	}
}
