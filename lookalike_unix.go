//go:build unix

package config

import (
	"io/fs"
	"os"
	"syscall"
)

// matchOwner gives file the owner and group of like as far as this user may, and
// reports whether the group is right. Only root can give a file to another owner.
func matchOwner(file *os.File, like fs.FileInfo) bool {
	want, ok := like.Sys().(*syscall.Stat_t)
	if !ok {
		return true
	}

	if file.Chown(int(want.Uid), int(want.Gid)) != nil {
		_ = file.Chown(-1, int(want.Gid))
	}

	info, err := file.Stat()
	if err != nil {
		return false
	}

	got, ok := info.Sys().(*syscall.Stat_t)

	return ok && got.Gid == want.Gid
}
