//go:build unix

package config_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

func TestWatch_SeesALinkRepointed(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ link, to, next, read string }{
		"to a directory": {link: "current", to: "one", next: "two", read: "current/app.yaml"},
		"to a file":      {link: "app.yaml", to: "one/app.yaml", next: "two/app.yaml", read: "app.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			for _, release := range []string{"one", "two"} {
				require.NoError(t, os.Mkdir(filepath.Join(dir, release), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(dir, release, "app.yaml"), []byte("v: "+release+"\n"), 0o600))
			}

			link := filepath.Join(dir, tc.link)
			require.NoError(t, os.Symlink(tc.to, link))

			store, err := config.NewStore(t.Context(), config.WithFiles(config.OS(), filepath.Join(dir, tc.read)))
			require.NoError(t, err)

			stop, err := store.Watch(t.Context(), config.WithPollInterval(20*time.Millisecond))
			require.NoError(t, err)
			t.Cleanup(stop)

			require.NoError(t, os.Symlink(tc.next, link+".new"))
			require.NoError(t, os.Rename(link+".new", link))

			require.Eventually(t, func() bool { return store.View().GetString("v") == "two" },
				3*time.Second, 10*time.Millisecond)
		})
	}
}

func TestWatch_SeesAnEditThroughALinkWithoutWaitingForAPoll(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	target := filepath.Join(dir, "one", "app.yaml")

	require.NoError(t, os.Mkdir(filepath.Dir(target), 0o700))
	require.NoError(t, os.WriteFile(target, []byte("v: before\n"), 0o600))
	require.NoError(t, os.Symlink("one", filepath.Join(dir, "current")))

	store, err := config.NewStore(t.Context(), config.WithFiles(config.OS(), filepath.Join(dir, "current", "app.yaml")))
	require.NoError(t, err)

	stop, err := store.Watch(t.Context(), config.WithPollInterval(time.Hour))
	require.NoError(t, err)
	t.Cleanup(stop)

	require.NoError(t, os.WriteFile(target, []byte("v: after\n"), 0o600))

	require.Eventually(t, func() bool { return store.View().GetString("v") == "after" },
		3*time.Second, 10*time.Millisecond)
}
