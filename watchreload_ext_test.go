package config_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

var errSealed = errors.New("sealed")

var _ config.WatchableBackend = (*flaky)(nil)

// flaky is a source that can be made to fail, and counts its loads.
type flaky struct {
	mu    sync.Mutex
	value string
	err   error
	loads int
}

func (*flaky) ID() string                        { return "flaky" }
func (*flaky) Capabilities() config.Capabilities { return config.Capabilities{} }

// Watch makes it watchable; the tests report its changes by hand.
func (*flaky) Watch(context.Context, time.Duration, func()) (func(), error) { return func() {}, nil }

func (f *flaky) Load(context.Context, []config.Layer) ([]config.Layer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.loads++

	if f.err != nil {
		return nil, f.err
	}

	return []config.Layer{{
		Source: config.Source{Kind: config.SourceKind("test"), Name: "flaky"},
		Values: map[string]any{"password": f.value},
	}}, nil
}

func (f *flaky) set(value string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.value, f.err = value, err
}

func (f *flaky) loaded() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.loads
}

type watchedFlaky struct {
	source  *flaky
	store   *config.Store
	watcher *manualWatcher
	stop    func()
	errs    []string
}

func watchFlaky(t *testing.T) *watchedFlaky {
	t.Helper()

	w := &watchedFlaky{source: &flaky{value: "old"}, watcher: &manualWatcher{}}

	var err error

	w.store, err = config.NewStore(t.Context(), config.WithBackend(w.source),
		config.WithReaders(config.NamedSource{Name: "defaults.yaml", Content: []byte("a: 1\n")}))
	require.NoError(t, err)

	w.store.OnReloadError(func(err error) { w.errs = append(w.errs, err.Error()) })

	w.stop, err = w.store.Watch(t.Context(), config.WithWatcher(w.watcher))
	require.NoError(t, err)

	w.source.loads = 0

	return w
}

// after lets time pass and everything due in it finish.
func after(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

type watchKey struct{}

// remembers is a source that notes what its last load's context carried.
type remembers struct {
	*flaky

	carried any
}

func (r *remembers) Load(ctx context.Context, below []config.Layer) ([]config.Layer, error) {
	r.carried = ctx.Value(watchKey{})

	return r.flaky.Load(ctx, below)
}

func TestWatch_ReloadsUnderTheWatchsOwnContext(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		source, watcher := &remembers{flaky: &flaky{value: "old"}}, &manualWatcher{}

		store, err := config.NewStore(t.Context(), config.WithBackend(source))
		require.NoError(t, err)

		stop, err := store.Watch(context.WithValue(t.Context(), watchKey{}, "the watch"), config.WithWatcher(watcher))
		require.NoError(t, err)

		defer stop()

		source.set("new", nil)
		watcher.fire()
		after(time.Second)
		require.Equal(t, "the watch", source.carried)
	})
}

func TestWatch_RetriesAFailedReloadUntilItSucceeds(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		w := watchFlaky(t)
		defer w.stop()

		w.source.set("new", errSealed)
		w.watcher.fire()
		after(4 * time.Second) // tried at 0, 1 and 3 seconds

		assert.Equal(t, 3, w.source.loaded())
		assert.Equal(t, "old", w.store.View().GetString("password"))
		assert.Equal(t, []string{"sealed"}, w.errs, "the same failure is reported once")

		w.source.set("new", nil)
		after(4 * time.Second)
		assert.Equal(t, "new", w.store.View().GetString("password"))

		loads := w.source.loaded()
		after(time.Hour)
		assert.Equal(t, loads, w.source.loaded(), "still retrying after a success")
	})
}

func TestWatch_RetriesAtMostAMinuteApart(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		w := watchFlaky(t)
		defer w.stop()

		w.source.set("old", errSealed)
		w.watcher.fire()
		after(time.Hour)

		loads := w.source.loaded()
		after(10 * time.Minute)
		assert.Equal(t, 10, w.source.loaded()-loads)
	})
}

func TestWatch_ReportsARetryThatFailsDifferently(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		w := watchFlaky(t)
		defer w.stop()

		w.source.set("old", errSealed)
		w.watcher.fire()

		w.source.set("old", errors.New("denied"))
		after(10 * time.Second)

		w.watcher.fire()
		assert.Equal(t, []string{"sealed", "denied", "denied"}, w.errs, "each new change reports its own failure")
	})
}

func TestWatch_DoesNotRetryWhatWasReadAndRefused(t *testing.T) {
	t.Parallel()

	for _, refusal := range []error{config.ErrBackendParse, config.ErrBackendUnsafe, config.ErrInvalidConfig, config.ErrKeyCollision} {
		t.Run(refusal.Error(), func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				w := watchFlaky(t)
				defer w.stop()

				w.source.set("old", fmt.Errorf("%w: line 3", refusal))
				w.watcher.fire()
				after(time.Hour)

				assert.Equal(t, 1, w.source.loaded())
				assert.Len(t, w.errs, 1)
			})
		})
	}
}

func TestWatch_StopsRetryingWhenTheWatchEnds(t *testing.T) {
	t.Parallel()

	for name, end := range map[string]func(*watchedFlaky){
		"stopped": func(w *watchedFlaky) { w.stop() },
		"closed":  func(w *watchedFlaky) { _ = w.store.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				w := watchFlaky(t)

				w.source.set("old", errSealed)
				w.watcher.fire()
				end(w)
				after(time.Hour)

				assert.Equal(t, 1, w.source.loaded())
				assert.Len(t, w.errs, 1)
			})
		})
	}
}

func TestWatch_StopsRetryingWhenItsContextEnds(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		source, watcher := &flaky{value: "old"}, &manualWatcher{}

		store, err := config.NewStore(t.Context(), config.WithBackend(source))
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(t.Context())

		stop, err := store.Watch(ctx, config.WithWatcher(watcher))
		require.NoError(t, err)

		defer stop()

		source.set("old", errSealed)
		watcher.fire()
		cancel()
		after(time.Hour)

		assert.Equal(t, 3, source.loaded(), "the first load, the check when watching starts, and the one the change caused")
	})
}

// A change reported from inside an observer can't reload there, and used to be
// dropped.
func TestWatch_AChangeReportedInsideAnObserverIsStillLoaded(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		w := watchFlaky(t)
		defer w.stop()

		w.store.AddObserverFunc(func(config.Observed) error {
			if w.store.View().GetString("password") == "new" {
				w.source.set("newer", nil)
				w.watcher.fire()
			}

			return nil
		})

		w.source.set("new", nil)
		w.watcher.fire()
		after(time.Minute)

		assert.Equal(t, "newer", w.store.View().GetString("password"))
		assert.Empty(t, w.errs)
	})
}

func TestWatch_ANewChangeStartsTheRetriesAgain(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		w := watchFlaky(t)
		defer w.stop()

		w.source.set("old", errSealed)
		w.watcher.fire()
		after(time.Hour + 30*time.Second)

		w.source.loads = 0
		w.watcher.fire()
		after(4 * time.Second)
		assert.Equal(t, 3, w.source.loaded(), "tried at 0, 1 and 3 seconds")

		after(56 * time.Second)
		assert.Equal(t, 6, w.source.loaded(), "and at 7, 15 and 31, with none left from before")
	})
}

func TestWatch_AChangeStillSettlingWhenItsContextEndsIsNotAnError(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		source, watcher := &flaky{value: "old"}, &manualWatcher{}

		store, err := config.NewStore(t.Context(), config.WithBackend(source))
		require.NoError(t, err)
		store.OnReloadError(func(err error) { t.Errorf("reported %v", err) })

		ctx, cancel := context.WithCancel(t.Context())

		stop, err := store.Watch(ctx, config.WithWatcher(watcher), config.WithSettleInterval(time.Second))
		require.NoError(t, err)

		defer stop()

		after(time.Minute)
		watcher.fire()
		cancel()
		source.set("old", context.Canceled)
		after(time.Minute)

		assert.Equal(t, 2, source.loaded(), "the first load and the check when watching starts")
	})
}
