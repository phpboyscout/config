package config_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.com/phpboyscout/go/config"
)

func TestApply_WritesWhereYAMLHoldsNothingYet(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		before string
		change config.Change
		want   string
	}{
		"beside an empty first document": {
			before: "---\n# nothing\n---\na: 1\n", change: config.Set("a", 2),
			want: "---\n# nothing\n---\na: 2\n",
		},
		"nothing but markers":           {before: "---\n---\n", change: config.Set("a", 1), want: "---\n\na: 1\n---\n"},
		"a file that says null":         {before: "null\n", change: config.Set("a", 1), want: "a: 1\n"},
		"a file that says ~":            {before: "~\n", change: config.Set("a", 1), want: "a: 1\n"},
		"null beside the marker":        {before: "--- ~\n", change: config.Set("a", 1), want: "---\n\na: 1\n"},
		"a comment under the null":      {before: "--- ~\n# c\n", change: config.Set("a", 1), want: "---\n# c\n\na: 1\n"},
		"a blank line under the marker": {before: "---\n\n# c\n", change: config.Set("a", 1), want: "---\n\n# c\n\na: 1\n"},
		"null with comments":            {before: "# top\n~ # why\n# end\n", change: config.Set("a", 1), want: "# top\n # why\n# end\n\na: 1\n"},
		"a document closed at once":     {before: "---\n...\n", change: config.Set("a", 1), want: "---\n\na: 1\n...\n"},
		"no line at the end":            {before: "# nothing", change: config.Set("a", 1), want: "# nothing\n\na: 1\n"},
		"windows line endings":          {before: "---\r\n# nothing\r\n", change: config.Set("a", 1), want: "---\r\n# nothing\r\n\r\na: 1\r\n"},
		"a section with nothing in it":  {before: "a:\nz: 1\n", change: config.Set("a.b.c", 2), want: "a: {b: {c: 2}}\nz: 1\n"},
		"a section that says null":      {before: "a: null\n", change: config.Set("a.b", 2), want: "a:\n  b: 2\n"},
		"a section all commented out":   {before: "a:\n  # b: 1\nz: 1\n", change: config.Set("a.b", 2), want: "a: {b: 2}\n  # b: 1\nz: 1\n"},
		"removing beneath nothing":      {before: "a:\nz: 1\n", change: config.Remove("a.b"), want: "a:\nz: 1\n"},
		"removing beneath a value":      {before: "a: text\nz: 1\n", change: config.Remove("a.b.c"), want: "a: text\nz: 1\n"},
		"removing beneath a list":       {before: "a: [1]\nz: 1\n", change: config.Remove("a.b"), want: "a: [1]\nz: 1\n"},
		"removing from nothing":         {before: "# nothing\n", change: config.Remove("a"), want: "# nothing\n"},
		"removing from an empty marker": {before: "---\n", change: config.Remove("a"), want: "---\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := emptyDir(t)
			write(t, fsys, "app.yaml", tc.before)

			store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "app.yaml"))
			require.NoError(t, err)

			_, err = store.Apply(t.Context(), tc.change)
			require.NoError(t, err)

			got, err := fsys.ReadFile("app.yaml")
			require.NoError(t, err)
			require.Equal(t, tc.want, string(got))

			written := store.Snapshot().Values()
			require.NoError(t, store.Reload(t.Context()))
			require.Equal(t, written, store.Snapshot().Values())
		})
	}
}

// A document that holds nothing contributes no layer, so a Store never addresses
// one beside a document that does. A caller of the codec can.
func TestYAMLCodec_WritesToAnEmptyDocumentAmongOthers(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		before string
		edits  []config.Edit
		want   string
	}{
		"first":                  {before: "---\n# nothing\n---\na: 1\n", edits: []config.Edit{{Path: "b", Value: 2}}, want: "---\n# nothing\n\nb: 2\n---\na: 1\n"},
		"null beside its marker": {before: "--- ~\n---\na: 1\n", edits: []config.Edit{{Path: "b", Value: 2}}, want: "---\n\nb: 2\n---\na: 1\n"},
		"middle":                 {before: "a: 1\n---\n---\nb: 1\n", edits: []config.Edit{{Document: 1, Path: "c", Value: 2}}, want: "a: 1\n---\n\nc: 2\n---\nb: 1\n"},
		"last":                   {before: "a: 1\n---\n# nothing\n", edits: []config.Edit{{Document: 1, Path: "b", Value: 2}}, want: "a: 1\n---\n# nothing\n\nb: 2\n"},
		"a removal beside it":    {before: "---\n---\na: 1\nb: 1\n", edits: []config.Edit{{Document: 1, Path: "b", Remove: true}}, want: "---\n---\na: 1\n"},
		"two at once": {
			before: "---\n# one\n---\n~\n",
			edits:  []config.Edit{{Path: "a", Value: 1}, {Document: 1, Path: "b", Value: 2}},
			want:   "---\n# one\n\na: 1\n---\n\nb: 2\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := config.YAMLCodec{}.Apply("app.yaml", []byte(tc.before), tc.edits)
			require.NoError(t, err)
			require.Equal(t, tc.want, string(got))
		})
	}

	_, err := config.YAMLCodec{}.Apply("app.yaml", nil, []config.Edit{{Document: 1, Path: "a", Value: 1}})
	require.ErrorIs(t, err, config.ErrInvalidTarget)
}

func TestApply_SetsNothingBeneathAValue(t *testing.T) {
	t.Parallel()

	for name, before := range map[string]string{
		"text":   "server: secret-text\n",
		"a list": "server: [secret-text]\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fsys := emptyDir(t)
			write(t, fsys, "app.yaml", before)

			store, err := config.NewStore(t.Context(), config.WithFiles(fsys, "app.yaml"))
			require.NoError(t, err)

			_, err = store.Apply(t.Context(), config.Set("server.http.port", 80))
			require.ErrorIs(t, err, config.ErrInvalidTarget)
			require.ErrorContains(t, err, "a value or a list can't have settings beneath it: server")
			require.NotContains(t, err.Error(), "secret-text")
		})
	}
}

func TestYAMLCodec_NamesTheValueInTheWay(t *testing.T) {
	t.Parallel()

	_, err := config.YAMLCodec{}.Apply("a.yaml", []byte("a:\n  b: 1\n"), []config.Edit{{Path: "a.b.c.d", Value: 1}})
	require.ErrorIs(t, err, config.ErrInvalidTarget)
	require.True(t, strings.HasSuffix(err.Error(), ": a.b"), err)
}

func TestYAMLCodec_LeavesTheCallersEditsAlone(t *testing.T) {
	t.Parallel()

	edits := func() []config.Edit {
		return []config.Edit{{Path: "a", Remove: true}, {Path: "b", Value: 1, Document: 1}}
	}
	given := edits()

	_, err := config.YAMLCodec{}.Apply("a.yaml", []byte("---\n---\nc: 1\n"), given)
	require.NoError(t, err)
	require.Equal(t, edits(), given)
}
