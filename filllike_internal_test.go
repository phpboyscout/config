//go:build unix

package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

// describedAs is a file with a mode and owner of the test's choosing.
type describedAs struct {
	fs.FileInfo

	mode fs.FileMode
	sys  any
}

func (d describedAs) Mode() fs.FileMode { return d.mode }
func (d describedAs) Sys() any          { return d.sys }

func staged(t *testing.T) *os.File {
	t.Helper()

	file, err := os.OpenFile(filepath.Join(t.TempDir(), "staged"), stagingFlags, configFileMode)
	require.NoError(t, err)

	return file
}

func TestFillLike_LeavesOutAGroupItCannotGive(t *testing.T) {
	t.Parallel()

	file := staged(t)
	require.NoError(t, fillLike(file, nil, describedAs{mode: 0o660, sys: &syscall.Stat_t{Uid: 4e9, Gid: 4e9}}))

	want := fs.FileMode(0o600)
	if os.Getuid() == 0 {
		want = 0o660
	}

	info, err := os.Stat(file.Name())
	require.NoError(t, err)
	require.Equal(t, want, info.Mode())

	if os.Getuid() == 0 {
		owner, ok := info.Sys().(*syscall.Stat_t)
		require.True(t, ok)
		require.Equal(t, uint32(4e9), owner.Uid)
	}
}

// seenAt notes the staged file's mode at the moment its owner is about to be set.
type seenAt struct {
	describedAs

	path string
	mode *fs.FileMode
}

func (s seenAt) Sys() any {
	if info, err := os.Stat(s.path); err == nil {
		*s.mode = info.Mode()
	}

	return s.describedAs.Sys()
}

func TestWriteLike(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	rooted, err := Dir(dir)
	require.NoError(t, err)

	like := describedAs{mode: 0o604, sys: &syscall.Stat_t{Uid: uint32(os.Getuid()), Gid: uint32(os.Getgid())}} //nolint:gosec // ids

	for name, tc := range map[string]struct {
		fsys FS
		path string
	}{
		"OS":  {OS(), filepath.Join(dir, "os")},
		"Dir": {rooted, "dir"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			writer, ok := tc.fsys.(lookalikeWriter)
			require.True(t, ok)

			file := filepath.Join(dir, filepath.Base(tc.path))

			var early fs.FileMode

			require.NoError(t, writer.writeLike(tc.path, []byte("a"), seenAt{like, file, &early}))
			require.Equal(t, fs.FileMode(configFileMode), early, "private until it has its owner")

			info, err := os.Stat(file)
			require.NoError(t, err)
			require.Equal(t, like.mode, info.Mode())

			require.ErrorIs(t, writer.writeLike(tc.path, []byte("b"), like), fs.ErrExist)

			held, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Equal(t, "a", string(held))
		})
	}
}

func TestFillLike_GivesTheGroupWhenItCannotGiveTheOwner(t *testing.T) {
	t.Parallel()

	groups, err := os.Getgroups()
	require.NoError(t, err)

	file := staged(t)

	other := slices.IndexFunc(groups, func(gid int) bool { return gid != os.Getgid() && file.Chown(-1, gid) == nil })
	if other < 0 || os.Getuid() == 0 {
		t.Skip("needs an ordinary user in two groups")
	}

	require.NoError(t, file.Chown(-1, os.Getgid()))
	require.NoError(t, fillLike(file, nil,
		describedAs{mode: 0o660, sys: &syscall.Stat_t{Uid: 4e9, Gid: uint32(groups[other])}})) //nolint:gosec // a group id

	info, err := os.Stat(file.Name())
	require.NoError(t, err)
	require.Equal(t, fs.FileMode(0o660), info.Mode())

	owner, ok := info.Sys().(*syscall.Stat_t)
	require.True(t, ok)
	require.Equal(t, groups[other], int(owner.Gid))
}

func TestFillLike_KeepsTheModeOfAFileWithNoOwnerToMatch(t *testing.T) {
	t.Parallel()

	like, err := fs.Stat(fstest.MapFS{"a": {Mode: 0o640}}, "a")
	require.NoError(t, err)

	file := staged(t)
	require.NoError(t, fillLike(file, nil, like))

	info, err := os.Stat(file.Name())
	require.NoError(t, err)
	require.Equal(t, fs.FileMode(0o640), info.Mode())
}

func TestFillLike_LeavesAModeThatIsAlreadyRight(t *testing.T) {
	t.Parallel()

	// Like a file on a filesystem that fixes modes, this one refuses Chmod.
	device, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	require.NoError(t, err)

	like, err := device.Stat()
	require.NoError(t, err)
	require.NoError(t, fillLike(device, []byte("a"), like))
}

func TestFillLike_ReportsAWriteThatFails(t *testing.T) {
	t.Parallel()

	name := staged(t).Name()

	like, err := os.Stat(name)
	require.NoError(t, err)

	file, err := os.Open(name)
	require.NoError(t, err)
	require.Error(t, fillLike(file, []byte("a"), like))
}

func TestMatchOwner_IsUnsureOfAFileItCannotRead(t *testing.T) {
	t.Parallel()

	file := staged(t)

	like, err := file.Stat()
	require.NoError(t, err)
	require.NoError(t, file.Close())
	require.False(t, matchOwner(file, like))
}
