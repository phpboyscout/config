package config_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

// faraway is a backend whose every step needs a live context, as one across a
// network does.
type faraway struct {
	id     string
	value  any
	stage  func() error
	commit func()
	undo   func(ctx context.Context) error
	tidied bool
}

func (r *faraway) ID() string                        { return r.id }
func (r *faraway) Capabilities() config.Capabilities { return config.Capabilities{} }

func (r *faraway) Load(context.Context, []config.Layer) ([]config.Layer, error) {
	return r.layers(r.value), nil
}

func (r *faraway) layers(value any) []config.Layer {
	return []config.Layer{{
		Source: config.Source{Kind: "faraway", Name: r.id, Writable: true},
		Values: map[string]any{r.id: value},
	}}
}

func (r *faraway) Prepare(_ context.Context, edits []config.Edit) (config.Pending, error) {
	if r.stage != nil {
		return nil, r.stage()
	}

	return &undoPending{faraway: r, before: r.value, after: edits[0].Value}, nil
}

type undoPending struct {
	*faraway

	before, after any
}

func (p *undoPending) Layers() []config.Layer           { return p.layers(p.after) }
func (p *undoPending) Verify(ctx context.Context) error { return ctx.Err() }

func (p *undoPending) Commit(ctx context.Context) error {
	if p.commit != nil {
		p.commit()
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}

	p.value = p.after

	return nil
}

func (p *undoPending) Rollback(ctx context.Context) error {
	if p.undo != nil {
		return p.undo(ctx)
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}

	p.value = p.before

	return nil
}

func (p *undoPending) Discard(ctx context.Context) error {
	p.tidied = ctx.Err() == nil

	return ctx.Err()
}

func TestApply_UndoesAWriteTheCallerCancelledPartWay(t *testing.T) {
	t.Parallel()

	for name, nested := range map[string]bool{"side by side": false, "behind one store": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			first, second := &faraway{id: "a", value: 1}, &faraway{id: "b", value: 1, commit: cancel}

			store, err := config.NewStore(t.Context(), config.WithBackend(first), config.WithBackend(second))
			require.NoError(t, err)

			if nested {
				store, err = config.NewStore(t.Context(), config.WithBackend(config.Nested(store, "inner", config.NestedPromotable)))
				require.NoError(t, err)
			}

			_, err = store.Apply(ctx, config.Set("a", 2, config.To("a")), config.Set("b", 2, config.To("b")))
			require.ErrorIs(t, err, context.Canceled)
			require.NotErrorIs(t, err, config.ErrPartialCommit)
			require.Equal(t, 1, first.value)
			require.True(t, second.tidied)
		})
	}
}

func TestApply_AnUndoThatNeverEndsIsGivenUpOn(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		first := &faraway{id: "a", value: 1, undo: func(ctx context.Context) error {
			<-ctx.Done()

			return ctx.Err()
		}}
		second := &faraway{id: "b", value: 1, commit: cancel}

		store, err := config.NewStore(t.Context(), config.WithBackend(first), config.WithBackend(second))
		require.NoError(t, err)

		start := time.Now()
		_, err = store.Apply(ctx, config.Set("a", 2), config.Set("b", 2))
		require.ErrorIs(t, err, config.ErrPartialCommit)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, 10*time.Second, time.Since(start))
	})
}

func TestApply_DiscardsWhatItStagedAfterTheCallerCancels(t *testing.T) {
	t.Parallel()

	for name, nested := range map[string]bool{"side by side": false, "behind one store": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			first := &faraway{id: "a", value: 1}
			second := &faraway{id: "b", value: 1, stage: func() error {
				cancel()

				return context.Canceled
			}}

			store, err := config.NewStore(t.Context(), config.WithBackend(first), config.WithBackend(second))
			require.NoError(t, err)

			if nested {
				store, err = config.NewStore(t.Context(), config.WithBackend(config.Nested(store, "inner", config.NestedPromotable)))
				require.NoError(t, err)
			}

			_, err = store.Apply(ctx, config.Set("a", 2, config.To("a")), config.Set("b", 2, config.To("b")))
			require.ErrorIs(t, err, context.Canceled)
			require.True(t, first.tidied)
		})
	}
}

type undoKey struct{}

func TestApply_AnUndoKeepsWhatTheCallersContextCarries(t *testing.T) {
	t.Parallel()

	var carried any

	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), undoKey{}, "a trace"))
	first := &faraway{id: "a", value: 1, undo: func(ctx context.Context) error {
		carried = ctx.Value(undoKey{})

		return nil
	}}
	second := &faraway{id: "b", value: 1, commit: cancel}

	store, err := config.NewStore(t.Context(), config.WithBackend(first), config.WithBackend(second))
	require.NoError(t, err)

	_, err = store.Apply(ctx, config.Set("a", 2), config.Set("b", 2))
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, "a trace", carried)
}
