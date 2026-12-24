package config_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"gitlab.com/phpboyscout/go/config"
)

// linkedDirs lays out home/app, a link to the directory dotfiles/app, and the
// real file in dotfiles/shared, with an unrelated file where taking ".." from
// the text would land.
func linkedDirs(t *testing.T, link string) string {
	t.Helper()

	root := t.TempDir()

	for _, dir := range []string{"home/shared", "dotfiles/app", "dotfiles/shared"} {
		must(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
	}

	must(t, os.WriteFile(filepath.Join(root, "dotfiles/shared/app.yaml"), []byte("port: 1\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(root, "home/shared/app.yaml"), []byte("unrelated: true\n"), 0o600))
	must(t, os.Symlink("../dotfiles/app", filepath.Join(root, "home/app")))
	must(t, os.Symlink(link, filepath.Join(root, "dotfiles/app/app.yaml")))

	return root
}

func TestApply_WritesTheFileALinkInALinkedDirectoryReaches(t *testing.T) {
	t.Parallel()

	for name, link := range map[string]string{
		"directly":            "../shared/app.yaml",
		"through another":     "./hop/../../shared/app.yaml",
		"through a link link": "next.yaml",
	} {
		for kind, open := range map[string]func(t *testing.T, root string) (config.FS, string){
			"os": func(_ *testing.T, root string) (config.FS, string) {
				return config.OS(), filepath.Join(root, "home/app/app.yaml")
			},
			"dir": func(t *testing.T, root string) (config.FS, string) {
				fsys, err := config.Dir(root)
				must(t, err)

				return fsys, "home/app/app.yaml"
			},
		} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				t.Parallel()

				root := linkedDirs(t, link)
				must(t, os.MkdirAll(filepath.Join(root, "dotfiles/app/hop"), 0o700))
				must(t, os.Symlink("../shared/app.yaml", filepath.Join(root, "dotfiles/app/next.yaml")))

				fsys, path := open(t, root)
				store := guardStore(t, config.WithFiles(fsys, path))

				_, err := store.Apply(context.Background(), config.Set("port", 2))
				must(t, err)

				for file, want := range map[string]string{
					"dotfiles/shared/app.yaml": "port: 2\n",
					"home/shared/app.yaml":     "unrelated: true\n",
				} {
					got, err := os.ReadFile(filepath.Join(root, file))
					must(t, err)

					if string(got) != want {
						t.Errorf("%s = %q, want %q", file, got, want)
					}
				}
			})
		}
	}
}

func TestApply_ANewFileBesideALinkedDirectoryMakesNoOther(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(root, "real/app"), 0o700))
	must(t, os.MkdirAll(filepath.Join(root, "home"), 0o700))
	must(t, os.Symlink("../real/app", filepath.Join(root, "home/app")))

	path := filepath.Join(root, "home/app") + "/../conf/app.yaml"
	store := guardStore(t,
		config.WithReaders(config.NamedSource{Name: "defaults", Content: []byte("port: 0\n")}),
		config.WithFiles(config.OS(), path))

	_, err := store.Apply(context.Background(), config.Set("port", 2))
	must(t, err)

	if _, err := os.Stat(filepath.Join(root, "real/conf/app.yaml")); err != nil {
		t.Errorf("the file isn't where the path leads: %v", err)
	}

	if _, err := os.Stat(filepath.Join(root, "home/conf")); err == nil {
		t.Error("a directory nobody named was created")
	}
}
