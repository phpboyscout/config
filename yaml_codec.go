package config

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"gitlab.com/phpboyscout/go/errors"
	"gitlab.com/phpboyscout/go/yamldoc"
	yaml "go.yaml.in/yaml/v4"
)

// NewFileBackend returns a backend reading YAML from a path on the given
// filesystem.
//
// YAML is the module's built-in format: it is the default, and the
// comment-preserving write path — the module's headline feature — is built on
// yamldoc. Every other format ships as a sibling module supplying its own codec
// to [NewCodecBackend]; this is that call with the YAML codec.
func NewFileBackend(filesystem FS, path string) Backend {
	return NewCodecBackend(filesystem, path, YAMLCodec{})
}

// YAMLCodec reads and edits YAML configuration. It is what [NewFileBackend] and
// [WithFiles] use, and it is exported so a backend adapter can reuse it as a
// value decoder — a Consul or etcd key whose value is a YAML document, decoded
// into a subtree via that adapter's WithValueCodec option. It is a [Codec] (and
// an [EditingCodec]); the sibling format adapters export theirs as `Codec`, but
// the plain name is the interface here, so this one carries the format.
//
// It reads the file twice, deliberately. Values are decoded by the YAML value
// parser, while document structure — comments, positions, and whether the file
// can be edited safely at all — comes from yamldoc. The two disagree about
// scalar types (`8080` decodes as int in one and uint64 in the other, and large
// integers survive in one and are destroyed in the other), so the boundary
// between documents and values must not be crossed. Values never come from
// yamldoc; documents never come from the value parser.
type YAMLCodec struct{}

// PreservesComments reports that YAML edits retain comments and formatting,
// which is what backs the file backend's PreservesComments capability. It
// satisfies [CommentPreservingCodec].
func (YAMLCodec) PreservesComments() bool { return true }

// Decode decodes every YAML document in a source into its own map.
//
// An empty document is a nil entry rather than an omission, so the documents
// that follow it keep their index — which is how routing, precedence and
// provenance treat documents and files uniformly, and it fixes a defect in the
// incumbent, which reads the first document of a multi-document file and
// silently discards the rest.
func (YAMLCodec) Decode(path string, src []byte) ([]map[string]any, error) {
	dec := yaml.NewDecoder(bytes.NewReader(src))

	var docs []map[string]any

	for index := 0; ; index++ {
		var values map[string]any

		err := dec.Decode(&values)
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, fmt.Errorf("%w: %s document %d: %w", ErrBackendParse, path, index, yamlProblem(err))
		}

		docs = append(docs, values)
	}

	return docs, nil
}

// Check reports whether a source can be edited without risking corruption.
//
// The judgement is this module's; the detection is yamldoc's. Bytes that are
// not YAML fail to parse. A document that parses but does not mean anything
// under its schema, such as one with a dangling alias or two keys that are the
// same value, is reported by validation, and every edit that depended on the
// broken part would be refused; refusing the whole file up front is the policy
// applied to that report.
func (YAMLCodec) Check(path string, src []byte) error {
	file, err := yamldoc.Parse(src, yamldoc.Options{})
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrBackendParse, path, err)
	}

	if report, err := file.Snapshot().Validate(yamldoc.ValidationOptions{}); err != nil {
		return unsafeDocument(path, report, err)
	}

	return nil
}

// unsafeDocument names what is wrong and where, one diagnostic per problem
// with its line and column, so a user can go to the alias or the duplicate
// rather than to a sentinel.
func unsafeDocument(path string, report yamldoc.ValidationReport, cause error) error {
	where := make([]string, 0, len(report.Diagnostics))
	for _, d := range report.Diagnostics {
		where = append(where, fmt.Sprintf("%d:%d %s", d.Location.Start.Line, d.Location.Start.Column, d.Message))
	}

	if len(where) == 0 {
		return fmt.Errorf("%w: %s: %w", ErrBackendUnsafe, path, cause)
	}

	return fmt.Errorf("%w: %s: %s: %w", ErrBackendUnsafe, path, strings.Join(where, "; "), cause)
}

// Empty returns the content of a new, empty YAML document.
//
// A YAML file created from nothing needs no preamble — an empty file is a valid
// empty document. The create-a-file path seeds a mapping to edit into from
// within Apply, so nothing here has to.
func (YAMLCodec) Empty() []byte { return nil }

// Apply edits the document tree and re-emits it.
//
// Editing goes through yamldoc so comments, key order, quoting and block
// styles survive, and every byte outside the edits comes back exactly. The
// batch is one transaction: a failure anywhere in it leaves nothing applied.
// Nothing here decodes values from that tree: the documents-versus-values
// boundary is what keeps the two YAML parsers from disagreeing about types.
func (YAMLCodec) Apply(path string, src []byte, edits []Edit) ([]byte, error) {
	source, edits, err := seedEmpty(path, src, edits)
	if err != nil {
		return nil, err
	}

	file, err := yamldoc.Parse(source, yamldoc.Options{})
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrBackendParse, path, err)
	}

	if report, err := file.Snapshot().Validate(yamldoc.ValidationOptions{}); err != nil {
		return nil, unsafeDocument(path, report, err)
	}

	err = file.Edit(func(tx *yamldoc.Transaction) error {
		for _, edit := range edits {
			if err := applyOne(tx, path, edit); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	out, err := file.Snapshot().Bytes()
	if err != nil {
		return nil, fmt.Errorf("config: rendering %s: %w", path, err)
	}

	return out, nil
}

// applyOne applies a single edit to the document it addresses.
//
// Every command produces a new working revision, so the document is selected
// afresh from the transaction's snapshot for each edit.
func applyOne(tx *yamldoc.Transaction, path string, edit Edit) error {
	root, err := workingRoot(tx, path, edit.Document)
	if err != nil {
		return err
	}

	if !edit.Remove {
		if err := setPath(tx, root, edit); err != nil {
			return fmt.Errorf("config: setting %s in %s: %w", edit.Path, path, err)
		}

		if err := quoteMisread(tx, path, edit); err != nil {
			return fmt.Errorf("config: quoting %s in %s: %w", edit.Path, path, err)
		}

		return nil
	}

	if err := removePath(tx, root, edit); err != nil {
		return fmt.Errorf("config: removing %s from %s: %w", edit.Path, path, err)
	}

	return nil
}

// workingRoot selects a document's root as the transaction has it now.
func workingRoot(tx *yamldoc.Transaction, path string, document int) (yamldoc.Node, error) {
	snapshot, err := tx.Snapshot()
	if err != nil {
		return yamldoc.Node{}, err
	}

	docs, err := snapshot.Documents()
	if err != nil {
		return yamldoc.Node{}, err
	}

	if document >= len(docs) {
		return yamldoc.Node{}, fmt.Errorf("%w: %s has %d document(s), edit addressed document %d",
			ErrInternal, path, len(docs), document)
	}

	return docs[document].Root()
}

// setPath writes an edit's value at its path under root, creating missing mapping
// ancestors, each addressed in the spelling the document already uses.
func setPath(tx *yamldoc.Transaction, root yamldoc.Node, edit Edit) error {
	container, step, missing, err := walk(root, edit)
	if err != nil {
		return err
	}

	if len(missing) == 0 {
		return tx.Set(container, step, edit.Value)
	}

	segs := keyCaseOf(edit.CaseSensitive).split(edit.Path)
	if err := refuseInherited(tx, container, edit, segs[:len(segs)-len(missing)]); err != nil {
		return err
	}

	nested, err := nestedMapping(missing, edit.Value)
	if err != nil {
		return err
	}

	return tx.Set(container, step, nested)
}

// removePath removes the entry at an edit's path under root. Removing something
// already absent reaches the desired end state, so it is not worth failing a
// batch over.
func removePath(tx *yamldoc.Transaction, root yamldoc.Node, edit Edit) error {
	container, step, missing, err := walk(root, edit)
	if errors.Is(err, errNotAMap) {
		return nil
	}

	if err != nil {
		return err
	}

	if _, err := container.Get(step); errors.Is(err, yamldoc.ErrNotFound) {
		return refuseInherited(tx, container, edit, keyCaseOf(edit.CaseSensitive).split(edit.Path))
	}

	if len(missing) > 0 {
		return nil
	}

	return tx.RemoveIfPresent(container, step)
}

// errNotAMap is a path that runs through something that isn't a map.
var errNotAMap = fmt.Errorf("%w: a value or a list can't have settings beneath it", ErrInvalidTarget)

// walk follows an edit's path as far as the document goes. It returns the last
// container on the way, the step to take from it, and the segments beneath that step
// when it leads nowhere yet.
func walk(root yamldoc.Node, edit Edit) (container yamldoc.Node, step yamldoc.Step, missing []string, err error) {
	keys := keyCaseOf(edit.CaseSensitive)

	segs := keys.split(edit.Path)
	if segs == nil {
		return container, step, nil, fmt.Errorf("%w: %q", ErrInvalidTarget, edit.Path)
	}

	container = root

	for i, seg := range segs {
		if step, err = documentStep(container, seg, keys, i == 0); err != nil || i == len(segs)-1 {
			break
		}

		child, err := mapAt(container, step)
		if errors.Is(err, yamldoc.ErrNotFound) {
			return container, step, segs[i+1:], nil
		}

		if err != nil {
			return container, step, nil, fmt.Errorf("%w: %s", err, strings.Join(segs[:i+1], "."))
		}

		container = child
	}

	return container, step, nil, err
}

// mapAt is the map at a step. A null is as good as absent, because it holds nothing
// a map would lose.
func mapAt(container yamldoc.Node, step yamldoc.Step) (yamldoc.Node, error) {
	child, err := container.Get(step)
	if err != nil {
		return child, err
	}

	if isNull(child) {
		return child, yamldoc.ErrNotFound
	}

	info, err := child.Syntax()
	if err == nil && (info.Kind == yamldoc.KindScalar || info.Kind == yamldoc.KindSequence) {
		return child, errNotAMap
	}

	return child, err
}

// nestedMapping wraps value in one mapping per remaining segment so a single
// Set creates the whole missing branch, keys in the module's normalised form.
func nestedMapping(segs []string, value any) (any, error) {
	for i := len(segs) - 1; i >= 0; i-- {
		key, err := yamldoc.StringKey(segs[i])
		if err != nil {
			return nil, err
		}

		value = yamldoc.MappingInput{{Key: key, Value: value}}
	}

	return value, nil
}

// seedEmpty gives every document that is about to be set into, and holds nothing,
// a mapping to edit. It returns the edits still to be applied: a removal from a
// document that holds nothing is already done.
//
// Commenting a config file out entirely is an ordinary thing to do, and it must
// not make the file permanently unwritable. What is already there is kept, and the
// first key goes beneath it.
//
// The mapping holds a placeholder rather than the first real value, because
// rendering a user's value here would mean two emitters writing the same content,
// and only yamldoc's escapes invisible and bidirectional characters. The
// placeholder is removed in the same pass.
func seedEmpty(path string, src []byte, edits []Edit) ([]byte, []Edit, error) {
	empty, count := emptyDocuments(src)
	if len(empty) == 0 {
		return src, edits, nil
	}

	set := map[int]bool{}

	for _, edit := range edits {
		if edit.Document >= count {
			return nil, nil, fmt.Errorf("%w: %s has %d document(s), so there is no document %d to write to",
				ErrInvalidTarget, path, count, edit.Document)
		}

		set[edit.Document] = set[edit.Document] || !edit.Remove
	}

	remaining := slices.DeleteFunc(slices.Clone(edits), func(edit Edit) bool {
		_, isEmpty := empty[edit.Document]

		return isEmpty && !set[edit.Document]
	})

	// Last first, so an insertion doesn't move the ones still to make.
	for _, document := range slices.Backward(slices.Sorted(maps.Keys(empty))) {
		if !set[document] {
			continue
		}

		src = seed(src, empty[document])

		remove := Remove(seedKey).asEdit()
		remove.Document = document
		remaining = append(remaining, remove)
	}

	return src, remaining, nil
}

// seed swaps a document's null for the placeholder. Everything left in the document
// after that null is comments and blank lines, and the placeholder goes beneath it
// with a line between, because a comment directly above a key is removed with it.
func seed(src []byte, null span) []byte {
	newline := "\n"
	if bytes.Contains(src, []byte("\r\n")) {
		newline = "\r\n"
	}

	before, end := src[:null.start], endOfDocument(src, null.end)
	rest := src[null.end:end]

	before = bytes.TrimRight(before, " \t")

	// Alone on its line, the null takes the line with it.
	if after, ok := bytes.CutPrefix(rest, []byte(newline)); ok && bytes.HasSuffix(before, []byte("\n")) {
		rest = after
	}

	out := slices.Concat(before, rest)

	if len(bytes.TrimSpace(out)) == 0 {
		out = nil
	}

	if len(out) > 0 {
		if out[len(out)-1] != '\n' {
			out = append(out, newline...)
		}

		out = append(out, newline...)
	}

	return slices.Concat(out, []byte(seedKey+": null"+newline), src[end:])
}

// endOfDocument is the offset in src of the marker line that ends the document from
// is in, or the end of src.
func endOfDocument(src []byte, from int) int {
	at := bytes.LastIndexByte(src[:from], '\n') + 1

	for line := range bytes.Lines(src[at:]) {
		if at >= from && (bytes.HasPrefix(line, []byte("---")) || bytes.HasPrefix(line, []byte("..."))) {
			return at
		}

		at += len(line)
	}

	return len(src)
}

// span is a range of bytes.
type span struct{ start, end int }

// emptyDocuments finds the documents that hold nothing, and where their null is
// written, and counts them all. A source with no document at all has one, empty.
func emptyDocuments(src []byte) (map[int]span, int) {
	file, err := yamldoc.Parse(src, yamldoc.Options{})
	if err != nil {
		// Left to Apply, which names the problem.
		return nil, 0
	}

	docs, err := file.Snapshot().Documents()
	if err != nil {
		return nil, 0
	}

	if len(docs) == 0 {
		return map[int]span{0: {start: 0, end: 0}}, 1
	}

	empty := map[int]span{}

	for i, doc := range docs {
		root, err := doc.Root()
		if err != nil || !isNull(root) {
			continue
		}

		if info, err := root.Syntax(); err == nil {
			empty[i] = span{start: info.Location.Span.Start, end: info.Location.Span.End}
		}
	}

	return empty, len(docs)
}

// isNull reports whether a node holds nothing, written out or not.
func isNull(node yamldoc.Node) bool {
	value, err := node.Value()

	return err == nil && value == nil
}

// seedKey is the placeholder a created file is given so the document layer has
// a mapping to edit into. It is removed in the same pass, so it never reaches
// disk.
const seedKey = "x-config-seed"
