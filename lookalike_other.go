//go:build !unix

package config

import (
	"io/fs"
	"os"
)

func matchOwner(*os.File, fs.FileInfo) bool { return true }
