package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config"
)

// oneReadFS serves content for a single read, as if a file were edited just
// before it and put back just after.
type oneReadFS struct {
	config.FS

	content []byte
}

func (f *oneReadFS) ReadFile(name string) ([]byte, error) {
	if content := f.content; content != nil {
		f.content = nil

		return content, nil
	}

	return f.FS.ReadFile(name)
}

func TestApply_RefusesAnEditRevertedWhileItRuns(t *testing.T) {
	t.Parallel()

	for name, exists := range map[string]bool{"existing file": true, "file absent at load": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(t.TempDir(), "real.yaml")
			if exists {
				must(t, os.WriteFile(file, []byte(twoKeys), 0o600))
			}

			filesystem := &oneReadFS{FS: config.OS()}
			store, err := config.NewStore(t.Context(), config.WithFiles(filesystem, file))
			must(t, err)

			filesystem.content = []byte(twoKeys + "foreign: yes\n")

			if _, err := store.Apply(t.Context(), config.Set("a", 2)); !errors.Is(err, config.ErrConflict) {
				t.Errorf("Apply = %v, want ErrConflict", err)
			}

			assertRestored(t, file, exists)

			// Nothing changed on disk, so the next write needs no reload.
			if _, err := store.Apply(t.Context(), config.Set("a", 3)); err != nil {
				t.Errorf("a later write failed: %v", err)
			}
		})
	}
}
