package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

// movedAfterView is a Store that changes as soon as somebody has read it.
type movedAfterView struct {
	*config.Store

	move func()
}

func (m *movedAfterView) View() *config.View {
	view := m.Store.View()

	if move := m.move; move != nil {
		m.move = nil
		move()
	}

	return view
}

func TestObserveSection_SeesAChangeMadeWhileItIsSetUp(t *testing.T) {
	t.Parallel()

	type section struct{ V string }

	for name, tc := range map[string]struct {
		value   any
		want    string
		wantErr bool
	}{
		"a good one": {value: "two", want: "two"},
		"a bad one":  {value: map[string]any{"x": 1}, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys, err := config.Dir(t.TempDir())
			require.NoError(t, err)
			require.NoError(t, fsys.WriteFile("a.yaml", []byte("s:\n  v: one\n"), 0o600))

			store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "a.yaml"))
			require.NoError(t, err)

			var applied []string

			observed, err := config.ObserveSection(&movedAfterView{Store: store, move: func() {
				_, err := store.Apply(t.Context(), config.Set("s.v", tc.value))
				require.NoError(t, err)
			}}, "s", config.WithSectionApply(func(c config.SectionChange[section]) error {
				applied = append(applied, c.Current.Value.V)

				return nil
			}))
			if tc.wantErr {
				require.Error(t, err)

				store.OnObserverError(func(err error) { t.Errorf("still reading the section: %v", err) })

				_, err = store.Apply(t.Context(), config.Set("s.v", map[string]any{"x": 2}))
				require.NoError(t, err)

				_, err = store.Apply(t.Context(), config.Set("s.v", "three"))
				require.NoError(t, err)
				require.Empty(t, applied)

				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.want, observed.Value().V)

			require.NoError(t, observed.ApplyInitial())
			require.Equal(t, []string{tc.want}, applied)
		})
	}
}

// replays is a Store that hands over the observer registered with it.
type replays struct {
	movedAfterView

	observer func(config.Observed) error
}

func (r *replays) AddObserverFunc(f func(config.Observed) error) {
	r.observer = f
	r.Store.AddObserverFunc(f)
}

func TestObserveSection_KnowsHowNewTheSectionItCaughtUpWithIs(t *testing.T) {
	t.Parallel()

	fsys, err := config.Dir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, fsys.WriteFile("a.yaml", []byte("s:\n  v: one\n"), 0o600))

	store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "a.yaml"))
	require.NoError(t, err)

	set := func(key, value string) {
		_, err := store.Apply(t.Context(), config.Set(key, value))
		require.NoError(t, err)
	}

	old := store.View()
	binder := &replays{movedAfterView: movedAfterView{Store: store, move: func() { set("s.v", "two") }}}

	observed, err := config.ObserveSection[struct{ V string }](binder, "s")
	require.NoError(t, err)

	require.NoError(t, binder.observer(old))
	require.Equal(t, "two", observed.Value().V, "an older configuration told late")

	set("s.v", "three")
	require.Equal(t, "three", observed.Value().V)
}

func TestObserveSection_AnotherKeyChangingWhileItIsSetUpIsNotAChange(t *testing.T) {
	t.Parallel()

	fsys, err := config.Dir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, fsys.WriteFile("a.yaml", []byte("s:\n  v: one\n"), 0o600))

	store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "a.yaml"))
	require.NoError(t, err)

	still, err := config.ObserveSection[struct{ V string }](store, "s")
	require.NoError(t, err)

	moved, err := config.ObserveSection[struct{ V string }](&movedAfterView{Store: store, move: func() {
		_, err := store.Apply(t.Context(), config.Set("other", 1))
		require.NoError(t, err)
	}}, "s")
	require.NoError(t, err)
	require.Equal(t, still.Version(), moved.Version())
}

// registering is a Store that runs a function in place of registering an observer.
type registering struct {
	*config.Store

	register func(func(config.Observed) error)
}

func (r registering) AddObserverFunc(f func(config.Observed) error) { r.register(f) }

func TestObserveSection_AFailedBindingDropsAChangeItWasPartWayThrough(t *testing.T) {
	t.Parallel()

	type section struct{ V string }

	fsys, err := config.Dir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, fsys.WriteFile("a.yaml", []byte("s:\n  v: one\n"), 0o600))

	store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "a.yaml"))
	require.NoError(t, err)

	set := func(value any) {
		_, err := store.Apply(t.Context(), config.Set("s.v", value))
		require.NoError(t, err)
	}

	reading, failed, told := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	applied := false

	_, err = config.ObserveSection(registering{Store: store, register: func(observer func(config.Observed) error) {
		set("two")

		view := store.View()

		go func() { told <- observer(view) }()

		<-reading
		set(map[string]any{"x": 1})
	}}, "s",
		config.WithSectionValidator(func(s section) error {
			if s.V == "two" {
				close(reading)
				<-failed
			}

			return nil
		}),
		config.WithSectionApply(func(config.SectionChange[section]) error {
			applied = true

			return nil
		}))
	require.Error(t, err)
	close(failed)

	require.NoError(t, <-told)
	require.False(t, applied)
}

func TestObserveSection_ReadsAnUnmovedSectionOnce(t *testing.T) {
	t.Parallel()

	fsys, err := config.Dir(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, fsys.WriteFile("a.yaml", []byte("s:\n  v: one\n"), 0o600))

	store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "a.yaml"))
	require.NoError(t, err)

	reads := 0

	_, err = config.ObserveSection(store, "s", config.WithSectionValidator(func(struct{ V string }) error {
		reads++

		return nil
	}))
	require.NoError(t, err)
	require.Equal(t, 1, reads)
}

func TestObserveSection_AppliesNothingUntilItIsBound(t *testing.T) {
	t.Parallel()

	type section struct{ V string }

	for name, tc := range map[string]struct {
		last    any
		wantErr bool
	}{
		"and it succeeds": {last: "three"},
		"and it fails":    {last: map[string]any{"x": 1}, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys, err := config.Dir(t.TempDir())
			require.NoError(t, err)
			require.NoError(t, fsys.WriteFile("a.yaml", []byte("s:\n  v: one\n"), 0o600))

			store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "a.yaml"))
			require.NoError(t, err)

			set := func(value any) {
				_, err := store.Apply(t.Context(), config.Set("s.v", value))
				require.NoError(t, err)
			}

			var applied []config.SectionChange[section]

			observed, err := config.ObserveSection(registering{Store: store, register: func(f func(config.Observed) error) {
				store.AddObserverFunc(f)
				set("two")
				set(tc.last)
			}}, "s", config.WithSectionApply(func(c config.SectionChange[section]) error {
				applied = append(applied, c)

				return nil
			}))
			require.Empty(t, applied)

			if tc.wantErr {
				require.Error(t, err)

				return
			}

			require.NoError(t, err)
			require.NoError(t, observed.ApplyInitial())
			require.Len(t, applied, 1)
			require.True(t, applied[0].Initial)
			require.Equal(t, "three", applied[0].Current.Value.V)

			set("four")
			require.Len(t, applied, 2)
			require.Equal(t, "three", applied[1].Previous.Value.V)
			require.Equal(t, "four", applied[1].Current.Value.V)
		})
	}
}
