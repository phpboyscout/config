package config_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

const printed = "held-config-value"

type printedSection struct{ Token string }

func printStore(t *testing.T) *config.Store {
	t.Helper()

	store, err := config.NewStore(t.Context(),
		config.WithReaders(config.NamedSource{Name: "one", Content: []byte("server:\n  token: " + printed + "\n")}),
		config.WithReaders(config.NamedSource{Name: "two", Content: []byte("a: 1\nb: 2\n")}))
	require.NoError(t, err)

	return store
}

func printedBytes() []string {
	b := []byte(printed)

	return []string{
		printed, fmt.Sprintf("%x", b), fmt.Sprintf("%X", b), fmt.Sprintf("% x", b),
		strings.Trim(fmt.Sprintf("%d", b), "[]"), strings.Trim(fmt.Sprintf("%o", b), "[]"), strings.Trim(fmt.Sprintf("%c", b), "[]"),
	}
}

func formats() []string {
	var out []string

	for _, verb := range "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ" {
		if strings.ContainsRune("Tpw", verb) {
			continue
		}

		for _, flags := range []string{"", "+", "#", " ", "0", "+#"} {
			out = append(out, "%"+flags+string(verb))
		}
	}

	return out
}

func logged(v any) (text, js string) {
	var tb, jb bytes.Buffer

	strip := &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == "held" {
			return a
		}

		return slog.Attr{}
	}}
	slog.New(slog.NewTextHandler(&tb, strip)).Info("", "held", v)
	slog.New(slog.NewJSONHandler(&jb, strip)).Info("", "held", v)

	return tb.String(), jb.String()
}

func TestPrint_EachTypeSaysWhatItIs(t *testing.T) {
	t.Parallel()

	store := printStore(t)
	file := config.Source{Kind: config.SourceFile, Name: "config.yaml"}
	other := config.Source{Kind: config.SourceEnv, Name: "APP_X"}
	set := config.Change{Path: "server.port", Value: printed}
	op := config.Operation{Change: set, Target: file, Creates: true, ShadowedBy: []config.Source{other}}
	plan := config.Plan{Operations: []config.Operation{op, {Change: config.Remove("a"), Target: file}}}
	layer := config.Layer{Source: file, Values: map[string]any{"a": printed, "b": map[string]any{"c": printed}}}
	section := config.Section[printedSection]{Value: printedSection{printed}, Exists: true}
	change := config.SectionChange[printedSection]{Current: section, Version: 3}
	named := config.NamedSource{Name: "embedded", Content: []byte(printed)}
	edit := config.Edit{Path: "server.port", Value: printed, Remove: true}
	opText := "set server.port → config.yaml (new key) — shadowed by " + other.String()

	observed, err := config.ObserveSection[printedSection](store, "server")
	require.NoError(t, err)
	require.Equal(t, printed, observed.Value().Token)

	for _, tc := range []struct {
		want string
		in   []any
	}{
		{"config store, 2 layers", []any{store}},
		{"config snapshot, version 1, 2 layers", []any{store.Snapshot()}},
		{"config view", []any{store.View()}},
		{"config view of server", []any{store.View().Sub("server")}},
		{"observed config section, version 1", []any{observed}},
		{"config.yaml, 2 keys", []any{layer, &layer}},
		{"set server.port", []any{set, &set}},
		{"remove server.port", []any{edit, &edit}},
		{opText, []any{op, &op}},
		{plan.String(), []any{plan, &plan}},
		{"embedded", []any{named, &named}},
		{"config section, present", []any{section, &section}},
		{"config section, absent", []any{config.Section[printedSection]{}}},
		{"config section change, version 3", []any{change, &change}},
		{"config store, 0 layers", []any{new(config.Store)}},
		{"config snapshot, version 0, 0 layers", []any{new(config.Snapshot)}},
		{"config view", []any{new(config.View)}},
		{"observed config section, version 0", []any{new(config.ObservedSection[int])}},
	} {
		for _, v := range tc.in {
			for _, format := range formats() {
				require.Equal(t, tc.want, fmt.Sprintf(format, v), "%T %s", v, format)
			}

			text, js := logged(v)

			var record map[string]string

			require.NoError(t, json.Unmarshal([]byte(js), &record), "%T", v)
			assert.Equal(t, map[string]string{"held": tc.want}, record, "%T", v)
			assert.Contains(t, []string{"held=" + tc.want, "held=" + strconv.Quote(tc.want)}, strings.TrimSpace(text), "%T", v)
		}
	}
}

func TestPrint_AnOpaqueTypeHidesItsValuesHoweverItIsHeld(t *testing.T) {
	t.Parallel()

	store := printStore(t)

	observed, err := config.ObserveSection[printedSection](store, "server")
	require.NoError(t, err)

	type (
		exported   struct{ Held any }
		unexported struct{ held any }
		pointers   struct {
			store    *config.Store
			snap     *config.Snapshot
			view     *config.View
			observed *config.ObservedSection[printedSection]
		}
		values struct {
			store    config.Store
			snap     config.Snapshot
			view     config.View
			observed config.ObservedSection[printedSection]
		}
	)

	snap, view := store.Snapshot(), store.View()
	all := []any{
		pointers{store, snap, view, observed},
		values{*store, *snap, *view, *observed}, &values{*store, *snap, *view, *observed},
	}

	for _, v := range []any{store, snap, view, observed, *store, *snap, *view, *observed} {
		all = append(all, v, exported{v}, unexported{v}, []any{v}, map[string]any{"held": v}, unexported{[]any{v}})
	}

	for _, v := range all {
		for _, format := range append(formats(), "%p", "%w") {
			out := fmt.Sprintf(format, v)
			for _, spelt := range printedBytes() {
				require.NotContains(t, out, spelt, "%T %s", v, format)
			}
		}
	}
}

func TestPrint_TheCoreBackendsPrintTheirID(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	doc := []byte("token: " + printed + "\n")

	files := func() config.WritableBackend {
		fsys := config.NewMemFS()
		require.NoError(t, fsys.WriteFile("/app.yaml", doc, 0o600))

		backend, ok := config.NewFileBackend(fsys, "/app.yaml").(config.WritableBackend)
		require.True(t, ok)

		return backend
	}
	inner, err := config.NewStore(ctx, config.WithBackend(files()))
	require.NoError(t, err)

	bareFiles := bareFS{FS: config.NewMemFS(), held: printed}
	require.NoError(t, bareFiles.WriteFile("/app.yaml", doc, 0o600))

	bareInner, err := config.NewStore(ctx, config.WithBackend(bareWritable{bareBackend{token: printed}}))
	require.NoError(t, err)

	forbid, deny := config.Forbid("none"), config.Deny("none")

	for _, tc := range []struct {
		id      string
		backend config.Backend
	}{
		{"embedded", config.NewReaderBackend("embedded", doc)},
		{"env:APP", config.NewEnvBackend("APP", config.WithEnviron(func() []string { return []string{"APP_TOKEN=" + printed} }))},
		{"/app.yaml", files()},
		{"/app.yaml", config.Filtered(files(), deny)},
		{"/app.yaml", config.Constrained(files(), forbid)},
		{"nested", config.Nested(inner, "nested")},
		{"nested", config.Nested(inner, "nested", config.NestedPromotable)},
		{"embedded", config.Filtered(config.NewReaderBackend("embedded", doc), deny)},
		{"embedded", config.Constrained(config.NewReaderBackend("embedded", doc), forbid)},
		{"bare", config.Filtered(bareBackend{token: printed}, deny)},
		{"bare", config.Constrained(bareBackend{token: printed}, forbid)},
		{"/app.yaml", config.NewFileBackend(bareFiles, "/app.yaml")},
		{"/app.yaml", config.NewCodecBackend(bareFiles, "/app.yaml", readOnlyCodec{config.YAMLCodec{}})},
		{"bare", config.Filtered(bareWritable{bareBackend{token: printed}}, deny)},
		{"nested", config.Nested(bareInner, "nested", config.NestedPromotable)},
	} {
		layers, err := tc.backend.Load(ctx, nil)
		require.NoError(t, err)
		require.Len(t, layers, 1)
		requirePrintsOnly(t, tc.id, tc.backend)

		writable, ok := tc.backend.(config.WritableBackend)
		if !ok {
			continue
		}

		pending, err := writable.Prepare(ctx, []config.Edit{{Target: layers[0].Source, Path: "token", Value: printed + "-new"}})
		require.NoError(t, err)
		requirePrintsOnly(t, "write to ", pending)
		require.NoError(t, pending.Verify(ctx))
		require.NoError(t, pending.Commit(ctx))
		requirePrintsOnly(t, "write to ", pending)
	}
}

// bareBackend is a program's own backend, with nothing done about printing.
type bareBackend struct{ token string }

func (bareBackend) ID() string                        { return "bare" }
func (bareBackend) Capabilities() config.Capabilities { return config.Capabilities{} }

func (b bareBackend) Load(context.Context, []config.Layer) ([]config.Layer, error) {
	return []config.Layer{{Source: config.Source{Name: "bare"}, Values: map[string]any{"token": b.token}}}, nil
}

// bareFS, bareWritable and barePending are held by value, so a wrapper that
// keeps one a single pointer down prints what it holds.
type bareFS struct {
	config.FS

	held string
}

type readOnlyCodec struct{ config.Codec }

type bareWritable struct{ bareBackend }

func (b bareWritable) Load(context.Context, []config.Layer) ([]config.Layer, error) {
	return barePending{b.token}.Layers(), nil
}

func (b bareWritable) Prepare(_ context.Context, edits []config.Edit) (config.Pending, error) {
	return barePending{fmt.Sprint(edits[0].Value)}, nil
}

type barePending struct{ token string }

func (barePending) Verify(context.Context) error   { return nil }
func (barePending) Commit(context.Context) error   { return nil }
func (barePending) Rollback(context.Context) error { return nil }
func (barePending) Discard(context.Context) error  { return nil }

func (b barePending) Layers() []config.Layer {
	return []config.Layer{{Source: config.Source{Name: "bare", Writable: true}, Values: map[string]any{"token": b.token}}}
}

func requirePrintsOnly(t *testing.T, want string, v any) {
	t.Helper()

	type unexported struct{ held any }

	require.Contains(t, fmt.Sprint(v), want)

	text, js := logged(v)
	require.Contains(t, text, want)
	require.Contains(t, js, want)

	for _, spelt := range printedBytes() {
		require.NotContains(t, text+js, spelt, "%T logged", v)
	}

	bare := reflect.ValueOf(v).Elem().Interface()

	for _, held := range []any{v, unexported{v}, []any{v}, bare, unexported{bare}, []any{bare}, unexported{[]any{bare}}} {
		for _, format := range append(formats(), "%p", "%w") {
			out := fmt.Sprintf(format, held)
			for _, spelt := range printedBytes() {
				require.NotContains(t, out, spelt, "%T %s", held, format)
			}
		}
	}
}

func TestPrint_ANilPointerIsLoggedWithoutStoppingTheProgram(t *testing.T) {
	t.Parallel()

	for _, v := range []any{(*config.Store)(nil), (*config.Snapshot)(nil), (*config.View)(nil), (*config.ObservedSection[int])(nil)} {
		text, js := logged(v)
		assert.Contains(t, text, "<nil>", "%T", v)
		assert.Contains(t, js, "nil", "%T", v)
		assert.Equal(t, "<nil>", fmt.Sprint(v), "%T", v)
	}

	for _, v := range []any{
		(*config.Layer)(nil), (*config.Change)(nil), (*config.Edit)(nil), (*config.Operation)(nil), (*config.Plan)(nil),
		(*config.NamedSource)(nil), (*config.Section[int])(nil), (*config.SectionChange[int])(nil),
	} {
		assert.NotPanics(t, func() { logged(v) }, "%T", v)
		assert.Equal(t, "<nil>", fmt.Sprint(v), "%T", v)
	}
}

func TestPrint_CopiesShareOneState(t *testing.T) {
	t.Parallel()

	store := printStore(t)
	duplicate := *store

	require.NoError(t, duplicate.AddLayer(t.Context(), "added", strings.NewReader("added: yes-it-is\n")))
	assert.Equal(t, "yes-it-is", store.View().GetString("added"))

	_, err := config.NewStore(t.Context(),
		config.WithBackend(config.Nested(store, "one")), config.WithBackend(config.Nested(&duplicate, "two")))
	require.ErrorIs(t, err, config.ErrCyclicStore)

	observed, err := config.ObserveSection[printedSection](store, "server")
	require.NoError(t, err)

	copied := *observed

	require.NoError(t, store.AddLayer(t.Context(), "moved", strings.NewReader("server:\n  token: moved\n")))
	require.Equal(t, "moved", observed.Value().Token)
	require.Equal(t, "moved", copied.Value().Token)
}

func TestZeroStore_IsUsableFromSeveralGoroutines(t *testing.T) {
	t.Parallel()

	store := new(config.Store)
	done := make(chan struct{})

	const observers = 8

	for range observers {
		go func() {
			store.AddObserverFunc(func(config.Observed) error { return nil })
			done <- struct{}{}
		}()
	}

	for range observers {
		<-done
	}

	assert.Len(t, store.Observers(), observers)
	require.NoError(t, store.AddLayer(context.Background(), "layer", strings.NewReader("a: 1\n")))
	assert.Equal(t, 1, store.View().GetInt("a"))
}

func TestZeroValues_ReadAsEmpty(t *testing.T) {
	t.Parallel()

	var (
		ctx      = context.Background()
		store    = new(config.Store)
		snap     = new(config.Snapshot)
		view     = new(config.View)
		observed = new(config.ObservedSection[int])
	)

	assert.Nil(t, store.Snapshot())
	assert.NotNil(t, store.View())
	assert.Empty(t, store.Sources())
	assert.Nil(t, store.WritableTargets())
	assert.Nil(t, store.Observers())
	require.NoError(t, store.Reload(ctx))
	require.NoError(t, store.With(func(*config.View) error { return nil }))
	assert.True(t, new(config.Store).Validate().Valid())

	_, err := store.Plan()
	require.ErrorIs(t, err, config.ErrNoChanges)
	_, err = store.Apply(ctx)
	require.ErrorIs(t, err, config.ErrNoChanges)
	_, err = store.ApplyWithReport(ctx)
	require.ErrorIs(t, err, config.ErrNoChanges)
	_, err = store.Watch(ctx)
	require.ErrorIs(t, err, config.ErrWatchUnavailable)
	require.NoError(t, store.Close())

	assert.Zero(t, snap.Version())
	assert.False(t, snap.Has("a"))
	assert.False(t, snap.CaseSensitiveKeys())
	assert.Equal(t, []string{}, snap.Keys())
	assert.Equal(t, []config.Layer{}, snap.Layers())
	assert.Equal(t, map[string]any{}, snap.Values())
	assert.Nil(t, snap.DefinedIn("a"))
	assert.Nil(t, snap.Shadows())
	_, ok := snap.Origin("a")
	assert.False(t, ok)

	assert.Nil(t, view.Get("a"))
	assert.Nil(t, view.Sub("a"))
	assert.Nil(t, view.Keys())
	assert.Nil(t, view.Snapshot())
	assert.Nil(t, view.Shadows())
	assert.False(t, view.SectionExists("a"))
	assert.Equal(t, "a is not set", view.Explain("a"))
	require.NoError(t, view.UnmarshalKey("a", &struct{}{}))

	assert.Zero(t, observed.Value())
	assert.Zero(t, observed.Version())
	assert.Nil(t, observed.Current())
	assert.False(t, observed.Exists())
	require.NoError(t, observed.ApplyInitial())
}
