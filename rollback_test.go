package config

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/afero"
	"gitlab.com/phpboyscout/go/errors"
)

// failingRenameFs fails the rename of a nominated path, which is how a commit
// is made to fail partway through a multi-target set. Everything else behaves
// normally, so prepare and verify succeed and the failure lands where a real
// one would: at the point of making staged content visible.
type failingRenameFs struct {
	FS

	mu       sync.Mutex
	failFor  string
	attempts int
}

var errRenameRefused = errors.New("rename refused by the test filesystem")

func (f *failingRenameFs) Rename(oldname, newname string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.attempts++

	if strings.Contains(newname, f.failFor) {
		return errRenameRefused
	}

	return f.FS.Rename(oldname, newname)
}

// AC13 — a commit that fails partway restores the targets already committed.
//
// The restore has to return the Store to its previous state too, not only the
// file. Commit advances the backend's conflict fingerprint, and the Store never
// re-reads after committing, so a rollback that leaves the fingerprint pointing
// at content no longer on disk leaves that backend permanently unusable: every
// later write to it fails as a conflict with a change nobody made.
func TestApply_RollbackRestoresTheStoreNotOnlyTheFile(t *testing.T) {
	t.Parallel()

	base := wrapAfero(afero.NewMemMapFs())
	if err := base.WriteFile("/base.yaml", []byte("onlybase: 1\n"), 0o644); err != nil {
		t.Fatalf("seed base: %v", err)
	}

	if err := base.WriteFile("/over.yaml", []byte("onlyover: 1\n"), 0o644); err != nil {
		t.Fatalf("seed over: %v", err)
	}

	filesystem := &failingRenameFs{FS: base, failFor: "over.yaml"}

	s, err := NewStore(context.Background(), WithFiles(filesystem, "/base.yaml", "/over.yaml"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Targets both files. One commit succeeds, the other is refused.
	_, err = s.Apply(context.Background(),
		Set("onlybase", 2),
		Set("onlyover", 2))
	if err == nil {
		t.Fatal("expected the apply to fail when a commit was refused")
	}

	// The committed target was restored on disk.
	if got := readFile(t, filesystem, "/base.yaml"); !strings.Contains(got, "onlybase: 1") {
		t.Errorf("the committed target was not restored:\n%s", got)
	}

	// And the Store can still write to it. This is the half that was missing:
	// the file was restored while the backend's fingerprint still described the
	// rolled-back content.
	filesystem.mu.Lock()
	filesystem.failFor = "nothing-matches-this"
	filesystem.mu.Unlock()

	if _, err := s.Apply(context.Background(), Set("onlybase", 3)); err != nil {
		t.Fatalf("a later write to the restored file failed: %v", err)
	}

	if got := s.View().GetInt("onlybase"); got != 3 {
		t.Errorf("onlybase = %d, want 3", got)
	}
}

// accountable is a source holding one key, whose commit and rollback fail on demand.
type accountable struct {
	name                   string
	commitErr, rollbackErr error
	discards               *int
}

func (a accountable) ID() string                 { return a.name }
func (a accountable) Capabilities() Capabilities { return Capabilities{} }

func (a accountable) Layers() []Layer {
	return []Layer{{
		Source: Source{Kind: "test", Name: a.name, Writable: true},
		Values: map[string]any{a.name: map[string]any{"x": 1, "y": 1}},
	}}
}

func (a accountable) Load(context.Context, []Layer) ([]Layer, error)   { return a.Layers(), nil }
func (a accountable) Prepare(context.Context, []Edit) (Pending, error) { return a, nil }
func (a accountable) Verify(context.Context) error                     { return nil }
func (a accountable) Commit(context.Context) error                     { return a.commitErr }
func (a accountable) Rollback(context.Context) error                   { return a.rollbackErr }
func (a accountable) Discard(context.Context) error                    { *a.discards++; return nil }

func TestApply_APartialCommitAccountsForEverySource(t *testing.T) {
	t.Parallel()

	refused, gone, moved := errors.New("refused"), errors.New("gone"), errors.New("moved")

	for name, tt := range map[string]struct {
		sources []accountable
		want    string
		wraps   []error
	}{
		"rollbacks fail": {
			sources: []accountable{
				{name: "a", rollbackErr: gone},
				{name: "b"},
				{name: "c", rollbackErr: moved},
				{name: "d", commitErr: refused, rollbackErr: gone}, // never asked to undo what it did not do
				{name: "e"},
			},
			want: "config: commit partially applied: writing d (d.x, d.y) failed: refused" +
				"; a (a.x, a.y) was written and could not be put back: gone" +
				"; b (b.x, b.y) was put back" +
				"; c (c.x, c.y) was written and could not be put back: moved" +
				"; e (e.x, e.y) was never written",
			wraps: []error{ErrPartialCommit, refused, gone, moved},
		},
		"the failing source could not undo itself": {
			sources: []accountable{
				{name: "a"},
				{name: "b", commitErr: fmt.Errorf("%w: b.x remains", ErrPartialCommit)},
				{name: "c"},
			},
			want: "config: commit partially applied: writing b (b.x, b.y) failed: " +
				"config: commit partially applied: b.x remains" +
				"; a (a.x, a.y) was put back; c (c.x, c.y) was never written",
			wraps: []error{ErrPartialCommit},
		},
		"everything was undone": {
			sources: []accountable{{name: "a"}, {name: "b", commitErr: refused, rollbackErr: gone}, {name: "c"}},
			want:    "refused",
			wraps:   []error{refused},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var (
				opts     []StoreOption
				changes  []Change
				discards int
			)

			for _, source := range tt.sources {
				source.discards = &discards
				opts = append(opts, WithBackend(source))
				changes = append(changes, Set(source.name+".x", 2), Set(source.name+".y", 2))
			}

			s, err := NewStore(context.Background(), opts...)
			if err != nil {
				t.Fatal(err)
			}

			_, err = s.Apply(context.Background(), changes...)
			if err == nil || err.Error() != tt.want {
				t.Errorf("Apply() err = %v\nwant %s", err, tt.want)
			}

			if discards != len(tt.sources) {
				t.Errorf("discarded %d staged writes, want %d", discards, len(tt.sources))
			}

			for _, target := range tt.wraps {
				if !errors.Is(err, target) {
					t.Errorf("the error does not wrap %v", target)
				}
			}
		})
	}
}

func TestApply_APartialCommitAccountsForANestedStoresSources(t *testing.T) {
	t.Parallel()

	refused, gone, moved := errors.New("refused"), errors.New("gone"), errors.New("moved")

	for name, tt := range map[string]struct {
		earlier []accountable
		inner   []accountable
		later   accountable
		want    string
		wraps   []error
	}{
		"a later source fails": {
			inner: []accountable{{name: "a", rollbackErr: gone}, {name: "b"}, {name: "c", rollbackErr: moved}},
			later: accountable{name: "z", commitErr: refused},
			want: "config: commit partially applied: writing z (z.x) failed: refused" +
				"; global (a.x, b.x, c.x) was written and could not be put back: " +
				"global → undoing the nested write failed" +
				"; a (a.x) was written and could not be put back: gone" +
				"; b (b.x) was put back" +
				"; c (c.x) was written and could not be put back: moved",
			wraps: []error{ErrPartialCommit, refused, gone, moved},
		},
		"an inner source fails": {
			inner: []accountable{{name: "a", rollbackErr: gone}, {name: "b", commitErr: refused}, {name: "c"}},
			later: accountable{name: "z"},
			want: "config: commit partially applied: writing global (a.x, b.x, c.x) failed: " +
				"global → config: commit partially applied: writing b (b.x) failed: refused" +
				"; a (a.x) was written and could not be put back: gone" +
				"; c (c.x) was never written" +
				"; z (z.x) was never written",
			wraps: []error{ErrPartialCommit, refused, gone},
		},
		"an inner source fails and the rest are undone": {
			inner: []accountable{{name: "a"}, {name: "b", commitErr: refused}, {name: "c"}},
			later: accountable{name: "z"},
			want:  "global → writing b (b.x) failed: refused; a (a.x) was put back; c (c.x) was never written",
			wraps: []error{refused},
		},
		"an inner source fails, the rest are undone, and an outer one can't be": {
			earlier: []accountable{{name: "y", rollbackErr: gone}},
			inner:   []accountable{{name: "a"}, {name: "b", commitErr: refused}, {name: "c"}},
			later:   accountable{name: "z"},
			want: "config: commit partially applied: writing global (a.x, b.x, c.x) failed: " +
				"global → writing b (b.x) failed: refused; a (a.x) was put back; c (c.x) was never written" +
				"; y (y.x) was written and could not be put back: gone; z (z.x) was never written",
			wraps: []error{ErrPartialCommit, refused, gone},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var (
				discards int
				opts     []StoreOption
				changes  []Change
			)

			for _, source := range tt.inner {
				source.discards = &discards
				opts = append(opts, WithBackend(source))
				changes = append(changes, Set(source.name+".x", 2, To(source.name)))
			}

			inner, err := NewStore(context.Background(), opts...)
			if err != nil {
				t.Fatal(err)
			}

			var outer []StoreOption

			for _, source := range tt.earlier {
				source.discards = &discards
				outer = append(outer, WithBackend(source))
				changes = slices.Insert(changes, 0, Set(source.name+".x", 2))
			}

			tt.later.discards = &discards

			s, err := NewStore(context.Background(),
				append(outer, WithBackend(Nested(inner, "global", NestedPromotable)), WithBackend(tt.later))...)
			if err != nil {
				t.Fatal(err)
			}

			_, err = s.Apply(context.Background(), append(changes, Set("z.x", 2))...)
			if err == nil || err.Error() != tt.want {
				t.Errorf("Apply() err = %v\nwant %s", err, tt.want)
			}

			for _, target := range tt.wraps {
				if !errors.Is(err, target) {
					t.Errorf("the error does not wrap %v", target)
				}
			}
		})
	}
}

// A rollback that fails must say precisely what is in which state. A caller
// told only "the commit failed" cannot know whether to retry, restore by hand,
// or leave well alone.
func TestApply_UnrecoverablePartialCommitNamesWhatIsWhere(t *testing.T) {
	t.Parallel()

	base := wrapAfero(afero.NewMemMapFs())
	if err := base.WriteFile("/base.yaml", []byte("onlybase: 1\n"), 0o644); err != nil {
		t.Fatalf("seed base: %v", err)
	}

	if err := base.WriteFile("/over.yaml", []byte("onlyover: 1\n"), 0o644); err != nil {
		t.Fatalf("seed over: %v", err)
	}

	// Commits base, refuses over, then refuses the write that would restore
	// base — so the set is left genuinely half-applied.
	filesystem := &hostileFs{FS: base}

	s, err := NewStore(context.Background(), WithFiles(filesystem, "/base.yaml", "/over.yaml"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	filesystem.arm()

	_, err = s.Apply(context.Background(),
		Set("onlybase", 2),
		Set("onlyover", 2))
	if err == nil {
		t.Fatal("expected the apply to fail")
	}

	if !errors.Is(err, ErrPartialCommit) {
		t.Fatalf("err = %v, want ErrPartialCommit — the set was left half applied", err)
	}

	// Both targets have to be identifiable from the message, or the caller
	// cannot tell which one needs attention.
	for _, want := range []string{"base.yaml", "over.yaml"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not name %s: %v", want, err)
		}
	}
}

// hostileFs commits the first target, refuses the second, then refuses to
// restore the first — the sequence that produces an unrecoverable partial
// commit. It stays inert until armed so that loading and staging succeed.
type hostileFs struct {
	FS

	mu      sync.Mutex
	armed   bool
	renames int
}

func (f *hostileFs) arm() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.armed = true
}

func (f *hostileFs) Rename(oldname, newname string) error {
	f.mu.Lock()

	if !f.armed {
		f.mu.Unlock()

		return f.FS.Rename(oldname, newname)
	}

	f.renames++
	first := f.renames == 1
	f.mu.Unlock()

	if first {
		return f.FS.Rename(oldname, newname)
	}

	return errRenameRefused
}

func (f *hostileFs) WriteFile(name string, data []byte, perm fs.FileMode) error {
	f.mu.Lock()
	armed, renames := f.armed, f.renames
	f.mu.Unlock()

	// Once a commit has landed, refuse the restoring write to that same file.
	if armed && renames > 0 && strings.HasSuffix(name, "base.yaml") {
		return errRenameRefused
	}

	return f.FS.WriteFile(name, data, perm)
}
