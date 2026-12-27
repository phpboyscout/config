package backendconformance

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gitlab.com/phpboyscout/go/config"
)

// The case brings its own values: one such as 9090 can turn up by chance in a
// printed address.
const (
	loadedMarker  = "loaded-marker-value"
	writtenMarker = "written-marker-value"
)

// printsNoValues fails if printing or logging a backend, or a write it has
// staged, shows a value it was given.
//
// NewBackend is called with the keys of Seed, each holding a string of this
// case's own.
func (s Suite) printsNoValues(t *testing.T) {
	ctx := context.Background()

	backend, _ := s.newBackend(t, markTree(s.Seed))

	layers, err := backend.Load(ctx, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if !holdsMarker(layers) {
		t.Fatalf("no value given to NewBackend came back from Load, so there is nothing to look for")
	}

	assertPrintsNoValue(t, "the loaded backend", backend)

	for name, wrapped := range s.wrappers(t) {
		if _, err := wrapped.Load(ctx, nil); err != nil {
			t.Fatalf("Load through %s: %v", name, err)
		}

		assertPrintsNoValue(t, "the backend in "+name, wrapped)
	}

	writable, ok := backend.(config.WritableBackend)
	if !ok {
		return
	}

	pending, err := writable.Prepare(ctx, []config.Edit{s.markedEdit(layers)})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	assertPrintsNoValue(t, "a pending write", pending)

	if err := pending.Verify(ctx); err != nil {
		t.Fatalf("Verify: %v", err)
	}

	if err := pending.Commit(ctx); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	assertPrintsNoValue(t, "a committed write", pending)
	assertPrintsNoValue(t, "the backend after a write", backend)
}

func (s Suite) wrappers(t *testing.T) map[string]config.Backend {
	t.Helper()

	fresh := func() config.Backend {
		backend, _ := s.newBackend(t, markTree(s.Seed))

		return backend
	}

	return map[string]config.Backend{
		"Filtered":    config.Filtered(fresh(), config.Deny("no.such.key")),
		"Constrained": config.Constrained(fresh(), config.Forbid("no.such.key")),
		"Nested":      config.Nested(s.newStore(t, config.WithBackend(fresh())), "nested", config.NestedPromotable),
	}
}

func (s Suite) markedEdit(layers []config.Layer) config.Edit {
	edit := config.Edit{Path: s.WriteKey, Value: writtenMarker, CaseSensitive: s.CaseSensitive}

	for _, l := range layers {
		if l.Source.Writable {
			edit.Target, edit.Document = l.Source, l.Source.Document
		}
	}

	return edit
}

func markTree(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))

	for k, v := range m {
		if sub, ok := v.(map[string]any); ok {
			out[k] = markTree(sub)
		} else {
			out[k] = loadedMarker
		}
	}

	return out
}

func holdsMarker(layers []config.Layer) bool {
	for _, l := range layers {
		for _, v := range l.Leaves() {
			if fmt.Sprint(v) == loadedMarker {
				return true
			}
		}
	}

	return false
}

func assertPrintsNoValue(t *testing.T, what string, v any) {
	t.Helper()

	for _, h := range heldEveryWay(v) {
		if format, found := printsMarker(h.value); found {
			t.Errorf("%s, held %s, prints a configuration value with %s. "+
				"Keep its state two pointers down and give it a Format method", what, h.how, format)

			break
		}
	}

	if handler, found := logsMarker(v); found {
		t.Errorf("%s logs a configuration value through slog's %s handler", what, handler)
	}
}

type (
	heldValue struct {
		how   string
		value any
	}
	exportedField   struct{ Held any }
	unexportedField struct{ held any }
)

// heldEveryWay covers a value fmt can't call a method on, in an unexported
// field, and one whose methods it doesn't have, when held without its pointer.
func heldEveryWay(v any) []heldValue {
	out := heldIn("by itself", v)

	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Pointer && !rv.IsNil() {
		out = append(out, heldIn("without its pointer", rv.Elem().Interface())...)
	}

	return out
}

func heldIn(how string, v any) []heldValue {
	return []heldValue{
		{how, v},
		{how + " in an exported field", exportedField{v}},
		{how + " in an unexported field", unexportedField{v}},
		{how + " in a slice", []any{v}},
		{how + " in a map", map[string]any{"held": v}},
		{how + " in a slice in an unexported field", unexportedField{[]any{v}}},
	}
}

func printsMarker(v any) (string, bool) {
	for verb := 'A'; verb <= 'z'; verb++ {
		if verb > 'Z' && verb < 'a' {
			continue
		}

		for _, flags := range []string{"", "+", "#", " ", "0", "+#", "# "} {
			format := "%" + flags + string(verb)
			if containsMarker(fmt.Sprintf(format, v)) {
				return format, true
			}
		}
	}

	return "", false
}

func logsMarker(v any) (string, bool) {
	var text, js bytes.Buffer

	slog.New(slog.NewTextHandler(&text, nil)).Info("printing", "held", v)
	slog.New(slog.NewJSONHandler(&js, nil)).Info("printing", "held", v)

	switch {
	case containsMarker(text.String()):
		return "text", true
	case containsMarker(js.String()):
		return "JSON", true
	default:
		return "", false
	}
}

// containsMarker looks for a marker as text and as each way fmt spells bytes.
func containsMarker(out string) bool {
	return slices.ContainsFunc([]string{loadedMarker, writtenMarker}, func(marker string) bool {
		if strings.Contains(out, marker) {
			return true
		}

		for _, format := range []string{"%x", "%X", "% x", "% X", "%# x", "%# X", "%d", "%o", "%#o", "%O", "%b", "%#b", "%c", "%U", "%#U"} {
			spelt := strings.Trim(fmt.Sprintf(format, []byte(marker)), "[]")
			if strings.Contains(out, spelt) {
				return true
			}
		}

		// %#v separates the bytes with commas.
		spelt := strings.TrimSuffix(strings.TrimPrefix(fmt.Sprintf("%#v", []byte(marker)), "[]byte{"), "}")

		return strings.Contains(out, spelt)
	})
}
