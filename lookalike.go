package config

import (
	"io/fs"
	"os"

	"gitlab.com/phpboyscout/go/errors"
)

// lookalikeWriter is an [FS] that can create a file with another one's mode and
// owner. WriteFile can't: the umask takes bits off its mode, and it can't say who
// owns the file.
type lookalikeWriter interface {
	writeLike(name string, data []byte, like fs.FileInfo) error
}

const stagingFlags = os.O_WRONLY | os.O_CREATE | os.O_EXCL

func (osFS) writeLike(name string, data []byte, like fs.FileInfo) error {
	file, err := os.OpenFile(name, stagingFlags, configFileMode)
	if err != nil {
		return err
	}

	return fillLike(file, data, like)
}

func (r rootFS) writeLike(name string, data []byte, like fs.FileInfo) error {
	return r.with(func(root *os.Root) error {
		file, err := root.OpenFile(name, stagingFlags, configFileMode)
		if err != nil {
			return err
		}

		return fillLike(file, data, like)
	})
}

// fillLike opens the file up only once it belongs to the right group, so nobody
// else can read it in between.
func fillLike(file *os.File, data []byte, like fs.FileInfo) error {
	_, err := file.Write(data)
	if err == nil {
		err = matchMode(file, like)
	}

	return errors.Join(err, file.Close())
}

func matchMode(file *os.File, like fs.FileInfo) error {
	mode := like.Mode().Perm()
	if !matchOwner(file, like) {
		mode = withoutGroup(mode)
	}

	// Some filesystems fix the mode of every file and refuse to change it.
	if got, err := file.Stat(); err == nil && got.Mode().Perm() == mode {
		return nil
	}

	return file.Chmod(mode)
}

// withoutGroup leaves the group only what everybody has, for a file that ended up
// in a group its owner didn't choose.
func withoutGroup(mode fs.FileMode) fs.FileMode {
	const group, others, shift = 0o070, 0o007, 3

	return mode &^ (group &^ ((mode & others) << shift))
}
