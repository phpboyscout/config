package config_test

import (
	"context"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

func TestApply_RemovingFromAFileThatIsNotThereCreatesNothing(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]config.Change{
		"routed": config.Remove("gone"),
		"pinned": config.Remove("gone", config.To("new.yaml")),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := emptyDir(t)
			write(t, fsys, "base.yaml", "a: 1\n")

			store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "base.yaml", "new.yaml"))
			require.NoError(t, err)

			report, err := store.ApplyWithReport(t.Context(), change)
			require.NoError(t, err)
			require.Empty(t, report.Files)

			_, err = fsys.Stat("new.yaml")
			require.ErrorIs(t, err, fs.ErrNotExist)

			_, err = store.Apply(t.Context(), config.Set("b", 2), config.Remove("gone"))
			require.NoError(t, err)
			require.Equal(t, 2, store.View().GetInt("b"))
		})
	}
}

func TestApply_RemovingFromAFileSomebodyElseJustMadeIsAConflict(t *testing.T) {
	t.Parallel()

	fsys := emptyDir(t)

	store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "new.yaml"))
	require.NoError(t, err)

	write(t, fsys, "new.yaml", "gone: 1\n")

	_, err = store.Apply(t.Context(), config.Remove("gone"))
	require.ErrorIs(t, err, config.ErrConflict)
}

// cancelsAfterCommit is a backend whose caller gives up just after it has written.
type cancelsAfterCommit struct {
	*faraway

	cancel func()
}

func (c cancelsAfterCommit) Prepare(ctx context.Context, edits []config.Edit) (config.Pending, error) {
	p, err := c.faraway.Prepare(ctx, edits)

	return cancellingPending{p, c.cancel}, err
}

type cancellingPending struct {
	config.Pending

	cancel func()
}

func (p cancellingPending) Commit(ctx context.Context) error {
	defer p.cancel()

	return p.Pending.Commit(ctx)
}

func TestApply_RemovingFromAFileThatIsNotThereStopsWhenCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	first := &faraway{id: "a", value: 1}

	store, err := config.NewStore(t.Context(), config.WithBackend(cancelsAfterCommit{first, cancel}),
		config.WithFiles(emptyDir(t), "new.yaml"))
	require.NoError(t, err)

	_, err = store.Apply(ctx, config.Set("a", 2), config.Remove("gone", config.To("new.yaml")))
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, first.value, "undone")
}
