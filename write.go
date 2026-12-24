package config

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gitlab.com/phpboyscout/go/errors"
)

// File modes for staged and committed configuration.
//
// Configuration routinely holds credentials, so a file this module creates is
// owner-only rather than inheriting a permissive default. A file that already
// exists keeps whatever mode its owner chose — that is their decision, not
// ours.
const (
	configFileMode = 0o600
	configDirMode  = 0o750
)

// Write errors.
var (
	// ErrConflict is returned when a source changed between being read and
	// being written, so committing would silently discard someone else's work.
	ErrConflict = errors.NewSentinel("config.conflict", "config: source changed since it was read")

	// ErrNotWritable is returned when a change is routed at a backend that
	// cannot persist.
	ErrNotWritable = errors.NewSentinel("config.not_writable", "config: backend is not writable")

	// ErrPartialCommit is returned when a multi-source commit fails partway
	// and could not be fully rolled back. It always names what is in which
	// state: a caller must never be left guessing.
	ErrPartialCommit = errors.NewSentinel("config.partial_commit", "config: commit partially applied")
)

// asEdit renders a change as the edit a backend applies, for the internal
// bookkeeping that needs one directly.
func (c Change) asEdit() Edit {
	return Edit{Path: c.Path, Value: c.Value, Remove: c.Remove}
}

// Edit is one change addressed at a specific layer of a backend.
type Edit struct {
	// Document is the document index within the source.
	Document int
	// Target is the layer this edit was routed at.
	//
	// Almost every backend can ignore it: a backend names its layers after
	// itself, so receiving an edit at all identifies the source and Document
	// distinguishes the documents of it. A backend contributing several
	// DISTINCTLY NAMED layers cannot infer it — a store aggregate carries the
	// layers of the store it wraps — and needs to know which one a write was
	// aimed at.
	//
	// Target.Document and Document are the same value; Document predates this
	// field and is kept because backends already read it.
	Target Source
	Path   string
	Value  any
	Remove bool

	// CaseSensitive reports that the Store compares keys exactly, so Path is
	// the key as spelled and must not be matched against another spelling.
	// Only a backend that matches keys in any case, such as the core YAML
	// codec, reads it. Spec 0015 D3.
	CaseSensitive bool
}

// WritableBackend is a backend that can persist changes.
//
// It is separate from Backend because reading and writing are genuinely
// different problems. A backend that can be read is not thereby able to
// handle atomicity, conflict detection or rollback, and pretending otherwise
// would make every caller check capabilities at runtime instead of the type
// system checking them once.
type WritableBackend interface {
	Backend

	// Prepare stages edits without making them visible. It must not modify
	// the source: everything it does has to be abandonable.
	Prepare(ctx context.Context, edits []Edit) (Pending, error)
}

// Pending is staged work that has not yet been made visible.
//
// The three-phase shape — prepare, verify, commit — exists so that the
// expensive and failure-prone part happens while nothing is visible, and the
// window in which a partially applied set could be observed is as short as the
// backend can make it.
type Pending interface {
	// Layers is what the backend will contribute once committed. This is what
	// lets the Store build the next snapshot directly from the content it just
	// wrote, rather than re-reading and hoping it gets the same answer.
	Layers() []Layer

	// Verify reports whether the source is still as it was when Prepare ran.
	Verify(ctx context.Context) error

	// Commit makes the staged content visible.
	Commit(ctx context.Context) error

	// Rollback restores the source to its pre-commit state. Best effort: it is
	// called when a later commit in the same batch failed.
	Rollback(ctx context.Context) error

	// Discard abandons staged work that was never committed.
	Discard(ctx context.Context) error
}

// filePending is staged content for one file.
type filePending struct{ *filePendingRef }

type filePendingRef struct{ *filePendingState }

type filePendingState struct {
	backend *codecBackend
	// original is the file's content when Prepare ran, retained so a commit
	// that fails partway through a batch can be undone.
	original []byte
	// existed records whether the file was there when this write was prepared,
	// so a rollback of a newly created file removes it rather than restoring an
	// empty one.
	existed bool
	// loadedExist records whether the file was there when the backend last
	// read it, which is what the fingerprint describes. A file absent at load
	// and created by someone else before this write has the two disagree, and
	// pairing the load-time hash with prepare-time existence would leave the
	// backend rejecting every later write.
	loadedExist bool
	// fingerprint is a hash of the original content. Comparing content rather
	// than modification time avoids depending on a filesystem's timestamp
	// granularity, which varies and is coarse on some in-memory
	// implementations.
	fingerprint [32]byte
	staged      []byte
	layers      []Layer
	// target is the path actually written: the backend's path, or whatever it
	// points at when it is a symlink.
	target   string
	tempPath string
	// was is the file being replaced, nil where there is none.
	was fs.FileInfo
	// staged on disk already, so Commit has only the rename left.
	onDisk bool
	// batch is shared by every file one Apply writes.
	batch *fileBatch
}

func (p *filePending) Layers() []Layer { return p.layers }

// nothingToRemove is a removal from a file that isn't there. It is checked for a
// conflict like any write, but creates nothing.
type nothingToRemove struct{ *filePending }

func (nothingToRemove) Commit(ctx context.Context) error { return ctx.Err() }

func (nothingToRemove) Rollback(context.Context) error { return nil }

func (nothingToRemove) Discard(context.Context) error { return nil }

// Verify re-reads the source and compares it with what Prepare saw.
//
// This is the defence against a change landing between routing and commit —
// another process, or a human with the file open. It cannot prevent the race,
// only detect it, which is the most that is portably achievable without lock
// files.
func (p *filePending) Verify(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	current, _, err := p.backend.read()
	if err != nil {
		return err
	}

	if sha256.Sum256(current) != p.fingerprint {
		return fmt.Errorf("%w: %s", ErrConflict, p.backend.path)
	}

	return nil
}

// WriteReport is what [Store.ApplyWithReport] wrote.
type WriteReport struct {
	// Snapshot is the configuration published by the write.
	Snapshot *Snapshot
	// Files has one entry per file written, in the order they were written.
	// A backend that holds something other than whole files has none.
	Files []WrittenFile
}

// WrittenFile identifies one file's content either side of a write.
//
// Each hash is the SHA-256 of the whole file. The hash of a small file can be
// reversed by guessing its content, so don't log these.
type WrittenFile struct {
	// Path is the file as the Store was given it, as in [Source].Name. A
	// symbolic link keeps its own path.
	Path string
	// Before is of the bytes the new content was built from, which is the hash
	// of no bytes where there was no file.
	Before [sha256.Size]byte
	// After is of the bytes written.
	After [sha256.Size]byte
}

// fileBatch records what one Apply has written so far.
type fileBatch struct {
	written []WrittenFile
}

// shareBatch gives every file staged in pending, however nested, one batch.
func shareBatch(pending map[string]Pending) *fileBatch {
	batch := &fileBatch{}

	for _, p := range pending {
		joinBatch(p, batch)
	}

	return batch
}

// stageFiles writes every staged file beside its target, so that a full disk or
// an unwritable directory is found while nothing has been replaced.
func stageFiles(pending map[string]Pending, order []string) error {
	for _, id := range order {
		if err := stageFile(pending[id]); err != nil {
			return err
		}
	}

	return nil
}

func stageFile(p Pending) error {
	switch staged := p.(type) {
	case *filePending:
		return staged.stage()
	case *filteredPending:
		return stageFile(staged.Pending)
	case *nestedPending:
		for i, inner := range staged.staged {
			if err := stageFile(inner); err != nil {
				return staged.wrap(i, err)
			}
		}
	}

	return nil
}

func joinBatch(p Pending, batch *fileBatch) {
	switch staged := p.(type) {
	case *filePending:
		staged.batch = batch
	case *filteredPending:
		joinBatch(staged.Pending, batch)
	case *nestedPending:
		for _, inner := range staged.staged {
			joinBatch(inner, batch)
		}
	}
}

// refuseSecondName refuses a file this batch has already written under another
// name, because committing would replace that write. It compares content, since
// paths cannot reveal every way two names reach one file.
func (p *filePending) refuseSecondName() error {
	if p.batch == nil || len(p.batch.written) == 0 {
		return nil
	}

	current, _, err := p.backend.read()
	if err != nil {
		return err
	}

	sum := sha256.Sum256(current)
	if sum == p.fingerprint {
		return nil
	}

	for _, other := range p.batch.written {
		if other.After == sum {
			return fmt.Errorf("%w: %s and %s are the same file, so one Apply cannot write through both",
				ErrInvalidTarget, other.Path, p.backend.path)
		}
	}

	return fmt.Errorf("%w: %s", ErrConflict, p.backend.path)
}

// Commit writes the staged content and moves it into place.
//
// Writing to a temporary file in the same directory and renaming means a
// reader never observes a half-written configuration, and a crash leaves
// either the old file or the new one rather than a truncated hybrid.
func (p *filePending) Commit(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if err := p.refuseSecondName(); err != nil {
		return err
	}

	if err := p.stage(); err != nil {
		return err
	}

	if err := p.backend.fs.Rename(p.tempPath, p.target); err != nil {
		_ = p.backend.fs.Remove(p.tempPath)

		return fmt.Errorf("config: committing %s: %w", p.target, err)
	}

	// The content just written is now what this backend knows the file to hold.
	// Advancing the fingerprint here is what distinguishes our own writes from
	// foreign ones: the Store never re-reads after committing — it builds the
	// next snapshot from the staged layers — so nothing else would ever move it
	// on, and the second write to any file would be reported as a conflict with
	// the first.
	p.backend.loaded = sha256.Sum256(p.staged)
	p.backend.loadedExist = true

	if p.batch != nil {
		p.batch.written = append(p.batch.written, WrittenFile{
			Path:   p.backend.path,
			Before: sha256.Sum256(p.original),
			After:  p.backend.loaded,
		})
	}

	return nil
}

// stage is called by the Store for every file before it commits the first, and by
// Commit for a caller that drives a Pending itself.
func (p *filePending) stage() error {
	if p.onDisk {
		return nil
	}

	// Not filepath.Dir, which would take a ".." after a linked directory from
	// the text and create a directory nobody named.
	if dir, _ := filepath.Split(p.target); dir != "" {
		if err := p.backend.fs.MkdirAll(dir, configDirMode); err != nil {
			return fmt.Errorf("config: preparing %s: %w", dir, err)
		}
	}

	// A failure leaves was nil, and the new file private.
	p.was, _ = p.backend.fs.Stat(p.target)

	if err := p.write(p.tempPath, p.staged); err != nil {
		return fmt.Errorf("config: staging %s: %w", p.backend.path, err)
	}

	p.onDisk = true

	return nil
}

// write creates a file to rename over the target, like the one it replaces.
//
// A file this module creates is owner-only, because configuration routinely
// holds credentials and inheriting a permissive default would leak them. A file
// that already exists keeps the mode, owner and group it was given, as far as
// this process may set them.
func (p *filePending) write(name string, data []byte) error {
	if p.was == nil {
		return p.backend.fs.WriteFile(name, data, configFileMode)
	}

	if lookalike, ok := p.backend.fs.(lookalikeWriter); ok {
		return lookalike.writeLike(name, data, p.was)
	}

	return p.backend.fs.WriteFile(name, data, p.was.Mode().Perm())
}

// Rollback restores what was there before the commit.
//
// Both halves of "before" matter. Commit advances the backend's record of what
// the file holds, and the Store never re-reads after committing, so restoring
// the bytes while leaving that record pointing at the rolled-back content would
// leave the backend permanently unusable: every later write would be rejected
// as a conflict with a change nobody made.
func (p *filePending) Rollback(_ context.Context) error {
	defer p.restoreFingerprint()

	if !p.existed {
		// The file is ours; removing it returns the world to how it was.
		if err := p.backend.fs.Remove(p.target); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("config: rolling back %s: %w", p.backend.path, err)
		}

		return nil
	}

	// Replaced rather than written in place, which a read-only file refuses and
	// a crash can leave half done.
	temp := stagingPath(p.target)

	err := p.write(temp, p.original)
	if err == nil {
		err = p.backend.fs.Rename(temp, p.target)
	}

	if err != nil {
		_ = p.backend.fs.Remove(temp)

		return fmt.Errorf("config: rolling back %s: %w", p.backend.path, err)
	}

	return nil
}

// restoreFingerprint returns the backend's record of the file to what it was
// when this write was prepared.
//
// Deferred rather than conditional: if the restore write failed, the file's
// state is unknown, and the fingerprint from prepare is still the better of the
// two answers. It describes what was last known to be there, so a genuine
// foreign change is still caught, where a fingerprint describing content that
// was never successfully written would reject everything.
func (p *filePending) restoreFingerprint() {
	p.backend.loaded = p.fingerprint
	p.backend.loadedExist = p.loadedExist
}

func (p *filePending) Discard(_ context.Context) error {
	if err := p.backend.fs.Remove(p.tempPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("config: discarding staged %s: %w", p.backend.path, err)
	}

	return nil
}

// stagingPath returns a staging path unique to this write.
//
// A fixed name derived from the target let two writers stage over each other:
// the second's content lands in the first's temporary file, and the first
// renames it into place believing it wrote its own. The conflict check cannot
// see that, because it inspects the target rather than the staging file. Random
// rather than counted, because writers in separate containers share a process ID.
func stagingPath(target string) string {
	return target + "." + rand.Text() + ".yamldoc-tmp"
}

// maxLinks bounds a walk that may be going round a loop, at Linux's own limit.
const maxLinks = 40

// resolveTarget follows a symlink to the file it points at.
//
// Committing is a rename over the target path, and rename replaces the link
// itself rather than writing through it. A configuration file managed by a
// dotfile tool is routinely a symlink into a tracked repository, so writing to
// one used to silently replace the link with a regular file and leave the real
// file untouched — the user's change absent from the repository they keep it
// in, and the link they rely on gone.
func resolveTarget(filesystem FS, path string) string {
	reader, ok := filesystem.(LinkReader)
	if !ok {
		return path
	}

	current := path

	for range maxLinks {
		dest, err := reader.Readlink(current)
		if err != nil {
			return current
		}

		dir, file := filepath.Split(current)
		target := linkedFrom(dir, dest)

		if climbs(target) {
			// Read again from where the link really is. A filesystem that can't
			// name that place has answered for the path as it was asked.
			real := followDirs(reader, dir)
			if again, err := reader.Readlink(filepath.Join(real, file)); err == nil {
				dir, file = filepath.Split(linkedFrom(real, again))
				target = filepath.Join(followDirs(reader, dir), file)
			}
		}

		current = filepath.Clean(target)
	}

	return path
}

// linkedFrom leaves any ".." in place, which filepath.Join would take from the text.
func linkedFrom(dir, dest string) string {
	if dir == "" || filepath.IsAbs(dest) {
		return dest
	}

	return dir + string(filepath.Separator) + dest
}

func climbs(path string) bool {
	return slices.Contains(strings.Split(filepath.ToSlash(path), "/"), "..")
}

// followDirs follows every link in a directory's path. The system takes ".."
// from where a linked directory really is, and the text can name another place.
func followDirs(reader LinkReader, dir string) string {
	resolved, pending := splitPath(dir)

	for links := 0; len(pending) > 0; {
		next := filepath.Join(resolved, pending[0])
		pending = pending[1:]

		dest, err := reader.Readlink(next)
		if err != nil {
			resolved = next

			continue
		}

		if links++; links > maxLinks {
			return dir
		}

		root, parts := splitPath(dest)
		if root != "" {
			resolved = root
		}

		pending = append(parts, pending...)
	}

	return resolved
}

// splitPath separates a path's root, empty for a relative path, from the names
// after it.
func splitPath(path string) (string, []string) {
	volume := filepath.VolumeName(path)
	rest := path[len(volume):]
	root := volume

	if rest != "" && os.IsPathSeparator(rest[0]) {
		root += string(filepath.Separator)
	}

	return root, slices.DeleteFunc(strings.Split(filepath.ToSlash(rest), "/"),
		func(part string) bool { return part == "" || part == "." })
}
