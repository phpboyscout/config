package config

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"gitlab.com/phpboyscout/go/errors"
)

func eventually(t *testing.T, what string, holds func() bool) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if holds() {
			return
		}
	}

	t.Fatalf("never happened: %s", what)
}

func TestWatch_CarriesOnAfterTheFileIsAwayForAWhile(t *testing.T) {
	t.Parallel()

	for name, away := range map[string]func(path string) error{
		"removed":             os.Remove,
		"renamed to a backup": func(path string) error { return os.Rename(path, path+"~") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "app.yaml")
			save := func(content string) {
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			save("a: 1\n")

			s, err := NewStore(context.Background(),
				WithReaders(NamedSource{Name: "defaults", Content: []byte("a: 0\n")}),
				WithFiles(OS(), path))
			if err != nil {
				t.Fatal(err)
			}

			stop, err := s.Watch(context.Background(), WithPollInterval(10*time.Millisecond))
			if err != nil {
				t.Fatal(err)
			}
			defer stop()

			reads := func(want int) func() bool { return func() bool { return s.View().GetInt("a") == want } }

			if err := away(path); err != nil {
				t.Fatal(err)
			}

			eventually(t, "the file's absence is noticed", reads(0))

			save("a: 2\n")
			eventually(t, "the new file is noticed", reads(2))

			save("a: 3\n")
			eventually(t, "a later save is noticed", reads(3))
		})
	}
}

// A change made between the two is seen only if polling has started first.
func TestConsumeEvents_DegradesThenReloads(t *testing.T) {
	t.Parallel()

	for name, happens := range map[string]func(watcher *fsnotify.Watcher, missing string){
		"the event queue overflows": func(watcher *fsnotify.Watcher, _ string) {
			watcher.Errors <- errors.New("queue overflow")
		},
		"the file can't be watched again": func(watcher *fsnotify.Watcher, missing string) {
			watcher.Events <- fsnotify.Event{Name: missing, Op: fsnotify.Remove}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			watcher, err := fsnotify.NewWatcher()
			if err != nil {
				t.Skipf("no native watching on %s: %v", runtime.GOOS, err)
			}
			defer func() { _ = watcher.Close() }()

			var calls []string

			missing := filepath.Join(t.TempDir(), "app.yaml")
			go happens(watcher, missing)

			degraded := consumeEvents(context.Background(), watcher, nil,
				func() { calls = append(calls, "reload") },
				func() { calls = append(calls, "degrade") })

			if !degraded || len(calls) != 2 || calls[0] != "degrade" || calls[1] != "reload" {
				t.Errorf("consumeEvents() = %v after %v, want true after degrade then reload", degraded, calls)
			}
		})
	}
}

func TestFsnotifyWatcher_StopsThePollingItDegradedTo(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "app.yaml")
	if err := os.WriteFile(path, []byte("a: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fired := make(chan struct{}, 64)

	stop, err := NewWatcher(OS(), 5*time.Millisecond).Watch(context.Background(), []string{path},
		func() { fired <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	<-fired
	stop()

	// Longer than several polls, so one still running would report the new file.
	time.Sleep(50 * time.Millisecond)

	for len(fired) > 0 {
		<-fired
	}

	if err := os.WriteFile(path, []byte("a: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	time.Sleep(100 * time.Millisecond)

	if len(fired) > 0 {
		t.Error("polling carried on after stop")
	}
}

// tellsStopped is a fallback that outlives its context, as a caller's own may.
type tellsStopped struct{ started, stopped chan struct{} }

func (w tellsStopped) Watch(context.Context, []string, func()) (func(), error) {
	close(w.started)

	return func() { close(w.stopped) }, nil
}

func TestFsnotifyWatcher_CancellingStopsWhatItDegradedTo(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "app.yaml")
	if err := os.WriteFile(path, []byte("a: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	native, ok := NewWatcher(OS(), time.Hour).(*fsnotifyWatcher)
	if !ok {
		t.Skipf("no native watching on %s", runtime.GOOS)
	}

	fallback := tellsStopped{started: make(chan struct{}), stopped: make(chan struct{})}
	native.fallback = fallback

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if _, err := native.Watch(ctx, []string{path}, func() {}); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	<-fallback.started
	cancel()

	select {
	case <-fallback.stopped:
	case <-time.After(10 * time.Second):
		t.Error("the fallback was never stopped")
	}
}
