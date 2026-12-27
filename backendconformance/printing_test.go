package backendconformance

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"testing"

	"gitlab.com/phpboyscout/go/config"
)

type leaky struct {
	id     string
	values map[string]any
}

func (l *leaky) ID() string                        { return l.id }
func (l *leaky) Capabilities() config.Capabilities { return config.Capabilities{} }
func (l *leaky) Layers() []config.Layer            { return nil }
func (l *leaky) Verify(context.Context) error      { return nil }
func (l *leaky) Commit(context.Context) error      { return nil }
func (l *leaky) Rollback(context.Context) error    { return nil }
func (l *leaky) Discard(context.Context) error     { return nil }
func (l *leaky) Load(context.Context, []config.Layer) ([]config.Layer, error) {
	return nil, nil
}

// formatOnly prints its ID but keeps its state where fmt finds it.
type formatOnly struct{ leaky }

func (l *formatOnly) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, l.id) }
func (l *formatOnly) LogValue() slog.Value       { return slog.StringValue(l.id) }

type hidden struct{ *hiddenRef }

type hiddenRef struct{ *formatOnly }

func leak(value any) leaky { return leaky{id: "id", values: map[string]any{"key": value}} }

func anyHeldPrints(v any) bool {
	for _, h := range heldEveryWay(v) {
		if _, found := printsMarker(h.value); found {
			return true
		}
	}

	return false
}

func TestPrintsNoValues_FailsABackendAndAPendingWriteThatPrintOne(t *testing.T) {
	t.Parallel()

	var (
		plain = leak(loadedMarker)
		raw   = leak([]byte(writtenMarker))
		only  = &formatOnly{leak(loadedMarker)}
	)

	for name, v := range map[string]any{
		"a backend": config.Backend(&plain), "a pending write": config.Pending(&raw),
		"a backend with only a Format method": config.Backend(only),
	} {
		if !anyHeldPrints(v) {
			t.Errorf("%s holding a value where fmt finds it was passed", name)
		}
	}

	if _, found := logsMarker(&plain); !found {
		t.Error("a backend that logs its value was passed")
	}

	safe := config.Backend(&hidden{&hiddenRef{only}})
	if _, found := logsMarker(safe); found || anyHeldPrints(safe) {
		t.Error("a backend that hides its state was failed")
	}
}

func TestHeldEveryWay_FindsWhereAValuePrints(t *testing.T) {
	t.Parallel()

	plain := leak(loadedMarker)
	bare := func(prefix string) []string {
		return []string{
			prefix, prefix + " in an exported field", prefix + " in an unexported field",
			prefix + " in a slice", prefix + " in a map", prefix + " in a slice in an unexported field",
		}
	}

	for name, tc := range map[string]struct {
		value any
		want  []string
	}{
		"a struct":  {plain, bare("by itself")},
		"a pointer": {&plain, append(bare("by itself"), bare("without its pointer")...)},
		"a pointer with a Format": {&formatOnly{plain}, append(
			[]string{"by itself", "by itself in an unexported field", "by itself in a slice in an unexported field"}, bare("without its pointer")...)},
		"a nil pointer":            {(*formatOnly)(nil), nil},
		"state two pointers below": {&hidden{&hiddenRef{&formatOnly{plain}}}, nil},
	} {
		var got []string

		for _, h := range heldEveryWay(tc.value) {
			if _, found := printsMarker(h.value); found {
				got = append(got, h.how)
			}
		}

		slices.Sort(got)
		slices.Sort(tc.want)

		if !slices.Equal(got, tc.want) {
			t.Errorf("%s prints when held %q, want %q", name, got, tc.want)
		}
	}
}

// oneFormat gives its value away to a single format.
type oneFormat string

func (o oneFormat) Format(f fmt.State, verb rune) {
	if fmt.FormatString(f, verb) == string(o) {
		_, _ = io.WriteString(f, loadedMarker)
	}
}

func TestPrintsMarker_TriesEachFormat(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"%v", "%A", "%Z", "%a", "%z", "%+v", "%#v", "% x", "%0d", "%+#v", "% #x"} {
		if _, found := printsMarker(oneFormat(format)); !found {
			t.Errorf("a value printed only by %s was passed", format)
		}
	}
}

func TestContainsMarker_KnowsHowBytesAreSpelt(t *testing.T) {
	t.Parallel()

	for _, format := range []string{
		"%s", "%v", "%#v", "%x", "%X", "% x", "% X", "%# x", "%# X",
		"%d", "%o", "%#o", "%O", "%b", "%#b", "%c", "%U", "%#U", "%q",
	} {
		for _, marker := range []string{loadedMarker, writtenMarker} {
			if out := fmt.Sprintf("{"+format+"}", []byte(marker)); !containsMarker(out) {
				t.Errorf("%s printed with %s was passed: %s", marker, format, out)
			}
		}
	}
}

// jsonOnly prints its ID, and is written to a JSON log as what it holds.
type jsonOnly struct{ Value string }

func (jsonOnly) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "id") }

func TestLogsMarker_LooksInBothHandlers(t *testing.T) {
	t.Parallel()

	plain := leak(loadedMarker)

	for want, v := range map[string]any{"text": &plain, "JSON": jsonOnly{loadedMarker}, "": jsonOnly{"other"}} {
		if handler, _ := logsMarker(v); handler != want {
			t.Errorf("%T was found in the %q log, want %q", v, handler, want)
		}
	}
}
