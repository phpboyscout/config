package config_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

type silentWatcher struct{}

func (silentWatcher) Watch(context.Context, []string, func()) (func(), error) { return func() {}, nil }

func TestWatch_NoticesAChangeMadeBeforeItStarted(t *testing.T) {
	t.Parallel()

	for name, opts := range map[string][]config.WatchOption{
		"watching the disk":     nil,
		"by a caller's watcher": {config.WithWatcher(silentWatcher{})},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys, err := config.Dir(t.TempDir())
			require.NoError(t, err)
			require.NoError(t, fsys.WriteFile("a.yaml", []byte("v: one\n"), 0o600))

			store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "a.yaml"))
			require.NoError(t, err)

			told := make(chan string, 10)

			store.AddObserverFunc(func(cfg config.Observed) error {
				told <- cfg.GetString("v")

				return nil
			})

			require.NoError(t, fsys.WriteFile("a.yaml", []byte("v: two\n"), 0o600))

			stop, err := store.Watch(t.Context(), opts...)
			require.NoError(t, err)
			t.Cleanup(stop)

			select {
			case got := <-told:
				require.Equal(t, "two", got)
			case <-time.After(3 * time.Second):
				t.Fatalf("still %q", store.View().GetString("v"))
			}
		})
	}
}

func TestWatch_TellsNobodyWhenNothingChangedBeforeIt(t *testing.T) {
	t.Parallel()

	fsys, err := config.Dir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, fsys.WriteFile("a.yaml", []byte("v: one\n"), 0o600))

	store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "a.yaml"))
	require.NoError(t, err)
	store.AddObserverFunc(func(config.Observed) error {
		t.Error("told of a change")

		return nil
	})

	before := store.Snapshot().Version()

	stop, err := store.Watch(t.Context(), config.WithWatcher(silentWatcher{}))
	require.NoError(t, err)
	stop()

	require.Greater(t, store.Snapshot().Version(), before, "never checked")
}
