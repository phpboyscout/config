//go:build unix

package config_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

// otherGroup is one this user may give a file to, besides the default. A user
// namespace can list groups that it can't give.
func otherGroup(t *testing.T) int {
	t.Helper()

	groups, err := os.Getgroups()
	require.NoError(t, err)

	probe := filepath.Join(t.TempDir(), "probe")
	require.NoError(t, os.WriteFile(probe, nil, 0o600))

	for _, gid := range append(groups, os.Getgid()+1) {
		if gid != os.Getgid() && os.Chown(probe, -1, gid) == nil {
			return gid
		}
	}

	t.Skip("this user can't give a file to another group")

	return 0
}

func TestApply_KeepsTheModeAndGroup(t *testing.T) {
	t.Parallel()

	gid := otherGroup(t)

	for name, open := range map[string]func(dir string) (config.FS, string){
		"OS": func(dir string) (config.FS, string) { return config.OS(), filepath.Join(dir, "a.yaml") },
		"Dir": func(dir string) (config.FS, string) {
			fsys, err := config.Dir(dir)
			require.NoError(t, err)

			return fsys, "a.yaml"
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			file := filepath.Join(dir, "a.yaml")
			require.NoError(t, os.WriteFile(file, []byte("a: 1\n"), 0o600))
			require.NoError(t, os.Chown(file, -1, gid))
			require.NoError(t, os.Chmod(file, 0o666))

			fsys, path := open(dir)
			store, err := config.NewStore(t.Context(), config.WithFiles(fsys, path))
			require.NoError(t, err)

			_, err = store.Apply(t.Context(), config.Set("a", 2))
			require.NoError(t, err)

			info, err := os.Stat(file)
			require.NoError(t, err)
			require.Equal(t, fs.FileMode(0o666), info.Mode())

			owner, ok := info.Sys().(*syscall.Stat_t)
			require.True(t, ok)
			require.Equal(t, gid, int(owner.Gid))
		})
	}
}
