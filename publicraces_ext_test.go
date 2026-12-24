package config_test

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config"
)

// during calls quick over and over until slow has run a number of times, for the
// race detector.
func during(times int, slow func(i int), quick ...func(i int)) {
	var (
		wg   sync.WaitGroup
		done atomic.Bool
	)

	for _, call := range quick {
		wg.Go(func() {
			for i := 0; !done.Load(); i++ {
				call(i)
				time.Sleep(10 * time.Microsecond)
			}
		})
	}

	for i := range times {
		slow(i)
	}

	done.Store(true)
	wg.Wait()
}

// beside runs call in a goroutine and gives it time to finish. It doesn't wait for
// it, because that would put the two in order and hide a race.
func beside(wg *sync.WaitGroup, call func()) {
	wg.Go(call)
	time.Sleep(10 * time.Millisecond)
}

func TestStore_ErrorCallbacksCanBeAddedWhileOneIsReported(t *testing.T) {
	t.Parallel()

	fsys, err := config.Dir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, fsys.WriteFile("a.yaml", []byte("a: 1\n"), 0o600))

	store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "a.yaml"))
	require.NoError(t, err)

	var wg sync.WaitGroup
	defer wg.Wait()

	store.AddObserverFunc(func(config.Observed) error {
		beside(&wg, func() { store.OnObserverError(func(error) {}) })

		return errors.New("no")
	})

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	beside(&wg, func() { store.OnReloadError(func(error) {}) })
	require.Error(t, store.Reload(cancelled))

	_, err = store.Apply(t.Context(), config.Set("a", 2))
	require.NoError(t, err)
}

func TestStore_CanBeClosedWhileAWatchStarts(t *testing.T) {
	t.Parallel()

	fsys, err := config.Dir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, fsys.WriteFile("a.yaml", []byte("a: 1\n"), 0o600))

	store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "a.yaml"))
	require.NoError(t, err)

	var wg sync.WaitGroup
	defer wg.Wait()

	beside(&wg, func() { _, _ = store.Watch(t.Context()) })
	require.NoError(t, store.Close())
}

func TestNested_AnOuterStoreReloadsWhileTheInnerOneGainsALayer(t *testing.T) {
	t.Parallel()

	inner, err := config.NewStore(t.Context(), config.WithReaders(config.NamedSource{Name: "in", Content: []byte("a: 1\n")}))
	require.NoError(t, err)

	fsys, err := config.Dir(t.TempDir())
	require.NoError(t, err)

	outer, err := config.NewStore(t.Context(), config.WithBackend(config.Nested(inner, "inner")), config.WithFiles(fsys, "a.yaml"))
	require.NoError(t, err)

	during(50,
		func(i int) {
			_ = inner.AddLayer(t.Context(), "extra "+strconv.Itoa(i), strings.NewReader("b: 1\n"))
		},
		func(int) { _ = outer.Reload(t.Context()) },
		func(int) { _ = inner.Validate() },
	)
}

func TestNested_AnOuterStoreIsBuiltWhileTheInnerOneGainsALayer(t *testing.T) {
	t.Parallel()

	inner, err := config.NewStore(t.Context(), config.WithReaders(config.NamedSource{Name: "in", Content: []byte("a: 1\n")}))
	require.NoError(t, err)

	var wg sync.WaitGroup
	defer wg.Wait()

	beside(&wg, func() { _ = inner.AddLayer(t.Context(), "extra", strings.NewReader("b: 1\n")) })

	_, err = config.NewStore(t.Context(), config.WithBackend(config.Nested(inner, "inner")))
	require.NoError(t, err)
}

func TestStore_StopsAWatchOnceWhoeverStopsIt(t *testing.T) {
	t.Parallel()

	fsys, err := config.Dir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, fsys.WriteFile("a.yaml", []byte("a: 1\n"), 0o600))

	store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "a.yaml"))
	require.NoError(t, err)

	var stops countsStops

	stop, err := store.Watch(t.Context(), config.WithWatcher(&stops))
	require.NoError(t, err)
	require.NoError(t, store.Close())
	stop()
	require.EqualValues(t, 1, stops.Load())
}

type countsStops struct{ atomic.Int64 }

func (c *countsStops) Watch(context.Context, []string, func()) (func(), error) {
	return func() { c.Add(1) }, nil
}
