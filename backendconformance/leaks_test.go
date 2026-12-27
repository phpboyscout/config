package backendconformance

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"gitlab.com/phpboyscout/go/config"
)

const leakFrom = "CONFIG_TEST_LEAK_FROM"

// spy is a backend, and the write it stages, that gives a value away in the one
// place it is told to.
type spy struct{ *spyRef }

type spyRef struct{ *spyState }

type spyState struct {
	id, text, log string
	values        map[string]any
	committed     func()
}

func newSpy(id string) spy {
	return spy{&spyRef{&spyState{id: id, text: id, log: id, committed: func() {}}}}
}

func (s spy) Format(f fmt.State, _ rune)        { _, _ = io.WriteString(f, s.text) }
func (s spy) LogValue() slog.Value              { return slog.StringValue(s.log) }
func (s spy) ID() string                        { return s.id }
func (s spy) Capabilities() config.Capabilities { return config.Capabilities{} }
func (s spy) Layers() []config.Layer            { return nil }
func (s spy) Verify(context.Context) error      { return nil }
func (s spy) Rollback(context.Context) error    { return nil }
func (s spy) Discard(context.Context) error     { return nil }

func (s spy) Commit(context.Context) error {
	s.committed()

	return nil
}

func (s spy) Load(context.Context, []config.Layer) ([]config.Layer, error) {
	return []config.Layer{{Source: config.Source{Name: s.id, Writable: true}, Values: s.values}}, nil
}

type writableSpy struct {
	spy

	pending spy
}

func (w writableSpy) Prepare(context.Context, []config.Edit) (config.Pending, error) {
	return w.pending, nil
}

func spyThatLeaks(from string) config.Backend {
	w := writableSpy{spy: newSpy("spy"), pending: newSpy("write to spy")}

	switch from {
	case "backend text":
		w.text = loadedMarker
	case "backend log":
		w.log = loadedMarker
	case "backend ID":
		w.id = loadedMarker
	case "write":
		w.pending.text = writtenMarker
	case "write, once committed":
		w.pending.committed = func() { w.pending.text = writtenMarker }
	case "backend, once written to":
		w.pending.committed = func() { w.text = writtenMarker }
	}

	return w
}

// A failing case fails the test that runs it, so each leak is run in a process of
// its own.
func TestRun_FailsABackendThatPrintsAValue(t *testing.T) {
	if from := os.Getenv(leakFrom); from != "" {
		Run(t, Suite{
			NewBackend: func(_ *testing.T, seed map[string]any) (config.Backend, Control) {
				backend := spyThatLeaks(from)
				if w, ok := backend.(writableSpy); ok && from != "a backend that ignores its seed" {
					w.values = seed
				}

				return backend, nil
			},
			Seed:       map[string]any{"key": "seeded"},
			Defines:    map[string]string{"key": "seeded"},
			WriteKey:   "key",
			WriteValue: "written",
		})

		return
	}

	t.Parallel()

	found := []string{
		"the loaded backend", "the backend in Filtered", "the backend in Constrained", "the backend in Nested",
		"a pending write", "a committed write", "the backend after a write",
		"no value given to NewBackend came back",
	}

	for from, want := range map[string][]string{
		"nowhere":      nil,
		"backend text": {"the loaded backend", "the backend after a write"},
		"backend log":  {"the loaded backend", "the backend after a write"},
		"backend ID":   {"the backend in Filtered", "the backend in Constrained"},
		"write":        {"a pending write", "a committed write"},

		"write, once committed":    {"a committed write"},
		"backend, once written to": {"the backend after a write"},

		"a backend that ignores its seed": {"no value given to NewBackend came back"},
	} {
		t.Run(from, func(t *testing.T) {
			t.Parallel()

			cmd := exec.CommandContext(t.Context(), os.Args[0], //nolint:gosec // this test binary, running this test
				"-test.run=^TestRun_FailsABackendThatPrintsAValue$/^prints_no_values$", "-test.v")
			cmd.Env = append(os.Environ(), leakFrom+"="+from)

			out, err := cmd.CombinedOutput()
			if !strings.Contains(string(out), "=== RUN   TestRun_FailsABackendThatPrintsAValue/prints_no_values") {
				t.Fatalf("the case didn't run: %v\n%s", err, out)
			}

			if failed := err != nil; failed != (len(want) > 0) {
				t.Errorf("failed is %v, want %v", failed, len(want) > 0)
			}

			for _, what := range found {
				if got := strings.Contains(string(out), what); got != slices.Contains(want, what) {
					t.Errorf("reported %s: %v, want %v\n%s", what, got, !got, out)
				}
			}
		})
	}
}

// No backend can make Nested print a value, so its place in the case is checked
// by name.
func TestWrappers_CoverEachOne(t *testing.T) {
	t.Parallel()

	suite := Suite{NewBackend: func(_ *testing.T, seed map[string]any) (config.Backend, Control) {
		w := writableSpy{spy: newSpy("spy")}
		w.values = seed

		return w, nil
	}, Seed: map[string]any{"key": "seeded"}}

	got := slices.Sorted(maps.Keys(suite.wrappers(t)))
	if want := []string{"Constrained", "Filtered", "Nested"}; !slices.Equal(got, want) {
		t.Errorf("wrapped in %v, want %v", got, want)
	}
}
