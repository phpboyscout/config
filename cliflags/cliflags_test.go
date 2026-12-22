package cliflags_test

import (
	"context"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"gitlab.com/phpboyscout/go/config"
	"gitlab.com/phpboyscout/go/config/cliflags"
)

func dirFS(t *testing.T, files map[string]string) config.FS {
	t.Helper()

	filesystem, err := config.Dir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for path, content := range files {
		if err := filesystem.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("seed %s: %v", path, err)
		}
	}

	return filesystem
}

func environ(vars ...string) func() []string {
	return func() []string { return vars }
}

// Binding a flag that the user did not set means its default silently masks
// configuration — the file says one thing, nothing was passed, and the flag
// default wins.
func TestFlags_OnlyChangedFlagsContribute(t *testing.T) {
	t.Parallel()

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.Int("port", 8080, "port")
	flags.String("host", "default-host", "host")

	if err := flags.Parse([]string{"--port", "7070"}); err != nil {
		t.Fatalf("parse: %v", err)
	}

	s, err := config.NewStore(context.Background(),
		config.WithFiles(dirFS(t, map[string]string{
			"app.yaml": "port: 9090\nhost: file-host\n",
		}), "app.yaml"),
		cliflags.With(flags))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	v := s.View()

	if got := v.GetInt("port"); got != 7070 {
		t.Errorf("port = %d, want the explicitly passed flag to win", got)
	}

	// host was never passed, so its default must not mask the file.
	if got := v.GetString("host"); got != "file-host" {
		t.Errorf("host = %q, want the file value — an unset flag must not clobber it", got)
	}

	src, _ := v.Origin("port")
	if src.String() != "flag:--port" {
		t.Errorf("provenance = %q, want flag:--port", src.String())
	}
}

func TestFlags_NameMapping(t *testing.T) {
	t.Parallel()

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.String("log-level", "info", "level")
	flags.String("listen", "", "address")

	if err := flags.Parse([]string{"--log-level", "debug", "--listen", ":9000"}); err != nil {
		t.Fatalf("parse: %v", err)
	}

	s, err := config.NewStore(context.Background(),
		config.WithFiles(dirFS(t, map[string]string{"app.yaml": "a: 1\n"}), "app.yaml"),
		cliflags.With(flags, cliflags.Bind("listen", "server.address")))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	v := s.View()

	// A dashed flag name becomes a dotted key by default.
	if got := v.GetString("log.level"); got != "debug" {
		t.Errorf("log.level = %q, want debug", got)
	}

	// An explicit binding wins over the default mapping.
	if got := v.GetString("server.address"); got != ":9000" {
		t.Errorf("server.address = %q, want :9000", got)
	}
}

// Precedence runs file, then environment, then flags — least deliberate to
// most.
func TestPrecedence_FileThenEnvThenFlag(t *testing.T) {
	t.Parallel()

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.String("host", "", "host")

	if err := flags.Parse([]string{"--host", "flag-host"}); err != nil {
		t.Fatalf("parse: %v", err)
	}

	s, err := config.NewStore(context.Background(),
		config.WithFiles(dirFS(t, map[string]string{
			"app.yaml": "host: file-host\nfromfile: yes\nenvbeatsfile: file\n",
		}), "app.yaml"),
		config.WithEnv("APP", config.WithEnviron(environ("APP_ENVBEATSFILE=env", "APP_HOST=env-host"))),
		cliflags.With(flags))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	v := s.View()

	cases := []struct {
		path, want, why string
	}{
		{"host", "flag-host", "a flag is the most deliberate input"},
		{"envbeatsfile", "env", "the environment outranks the file"},
		{"fromfile", "yes", "the file is used when nothing overrides it"},
	}

	for _, c := range cases {
		if got := v.GetString(c.path); got != c.want {
			t.Errorf("%s = %q, want %q — %s", c.path, got, c.want, c.why)
		}
	}

	explained := v.Explain("host")
	if !strings.Contains(explained, "flag:--host") || !strings.Contains(explained, "also defined in") {
		t.Errorf("Explain does not describe the full chain:\n%s", explained)
	}
}

func TestValidate_AcceptsTypedValuesSuppliedByFlags(t *testing.T) {
	t.Parallel()

	schema, err := config.NewSchema(config.WithStructSchema(struct {
		Port int `config:"server.port"`
	}{}))
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.Int("server-port", 0, "port")

	if err := flags.Parse([]string{"--server-port", "7070"}); err != nil {
		t.Fatalf("parse: %v", err)
	}

	s, err := config.NewStore(context.Background(),
		config.WithFiles(dirFS(t, map[string]string{"app.yaml": "server:\n  port: 8080\n"}), "app.yaml"),
		cliflags.With(flags),
		config.WithSchema(schema))
	if err != nil {
		t.Fatalf("a schema rejected a value supplied by a flag: %v", err)
	}

	if got := s.View().GetInt("server.port"); got != 7070 {
		t.Errorf("server.port = %d, want 7070", got)
	}
}

// A repeatable flag is a list. String() renders one for display as "[a,b]", so
// storing that gave a single garbage element instead of the values passed.
func TestFlags_ARepeatableFlagStaysAList(t *testing.T) {
	t.Parallel()

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.StringSlice("tag", nil, "tags")

	if err := flags.Parse([]string{"--tag", "a", "--tag", "b"}); err != nil {
		t.Fatalf("parse: %v", err)
	}

	s, err := config.NewStore(context.Background(),
		config.WithFiles(dirFS(t, map[string]string{"app.yaml": "x: 1\n"}), "app.yaml"),
		cliflags.With(flags))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	got := s.View().GetStringSlice("tag")
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("tag = %#v, want [a b]", got)
	}
}
