package config

import (
	"slices"
	"strings"

	"gitlab.com/phpboyscout/go/yamldoc"
	yaml "go.yaml.in/yaml/v4"
)

// misreadString locates a string the value parser would read as another type.
type misreadString struct {
	steps []yamldoc.Step
	// key names a key of the mapping the steps lead to. Without isKey it is the
	// value there that is misread.
	key   string
	isKey bool
}

// quoteMisread quotes the strings an edit has just written plain that would not
// be read back as strings.
//
// yamldoc writes a string plain where YAML 1.2 calls it one, but values are
// decoded by yaml/v4, which also reads dates, "1_000", "0b11" and "<<".
func quoteMisread(tx *yamldoc.Transaction, path string, edit Edit) error {
	root, err := workingRoot(tx, path, edit.Document)
	if err != nil {
		return err
	}

	found, err := misreadAlong(root, edit.Path, keyCaseOf(edit.CaseSensitive))
	if err != nil {
		return err
	}

	for _, misread := range found {
		// Every change makes a new revision, which earlier nodes don't belong to.
		root, err := workingRoot(tx, path, edit.Document)
		if err != nil {
			return err
		}

		node, err := misread.node(root)
		if err != nil {
			return err
		}

		quoted := yamldoc.Presentation{Style: yamldoc.UseStyle(yamldoc.StyleDoubleQuoted)}
		if err := tx.ChangePresentation(node, quoted); err != nil {
			return err
		}
	}

	return nil
}

func (m misreadString) node(root yamldoc.Node) (yamldoc.Node, error) {
	node, err := root.Get(m.steps...)
	if err != nil || !m.isKey {
		return node, err
	}

	entries, err := node.Entries()
	if err != nil {
		return yamldoc.Node{}, err
	}

	for _, entry := range entries {
		if key, err := entry.Key.String(); err == nil && key == m.key {
			return entry.Key, nil
		}
	}

	return yamldoc.Node{}, yamldoc.ErrNotFound
}

// misreadAlong looks at each key on the way to a path, and everything beneath it.
func misreadAlong(root yamldoc.Node, path string, keys keyCase) ([]misreadString, error) {
	var (
		found []misreadString
		steps []yamldoc.Step
	)

	node := root

	for depth, seg := range keys.split(path) {
		entries, err := node.Entries()
		if err != nil {
			return nil, err
		}

		i := findEntry(entries, seg, keys, depth == 0)
		if i < 0 {
			return found, nil
		}

		var misread []misreadString
		if misread, steps, err = misreadKey(found, entries[i], steps); err != nil {
			return nil, err
		}

		// A key that already loads under this name keeps its spelling.
		if name, ok := loadedName(entries[i].Key, depth == 0); !ok || keys.key(name) != seg {
			found = misread
		}

		node = entries[i].Value
	}

	return misreadBeneath(found, node, steps)
}

func misreadBeneath(found []misreadString, node yamldoc.Node, steps []yamldoc.Step) ([]misreadString, error) {
	syntax, err := node.Syntax()
	if err != nil {
		return nil, err
	}

	switch syntax.Kind {
	case yamldoc.KindSequence:
		return misreadItems(found, node, steps)
	case yamldoc.KindMapping:
		return misreadEntries(found, node, steps)
	case yamldoc.KindScalar, yamldoc.KindAlias:
	}

	if misreadsAsOther(node) {
		found = append(found, misreadString{steps: slices.Clone(steps)})
	}

	return found, nil
}

func misreadItems(found []misreadString, node yamldoc.Node, steps []yamldoc.Step) ([]misreadString, error) {
	items, err := node.Items()
	if err != nil {
		return nil, err
	}

	for i, item := range items {
		if found, err = misreadBeneath(found, item, append(slices.Clone(steps), yamldoc.IndexStep(i))); err != nil {
			return nil, err
		}
	}

	return found, nil
}

func misreadEntries(found []misreadString, node yamldoc.Node, steps []yamldoc.Step) ([]misreadString, error) {
	entries, err := node.Entries()
	if err != nil {
		return nil, err
	}

	for _, entry := range entries {
		var at []yamldoc.Step

		if found, at, err = misreadKey(found, entry, steps); err != nil {
			return nil, err
		}

		if found, err = misreadBeneath(found, entry.Value, at); err != nil {
			return nil, err
		}
	}

	return found, nil
}

// misreadKey records an entry's key if it is misread, and returns the steps to
// the entry's value.
func misreadKey(found []misreadString, entry yamldoc.Entry, steps []yamldoc.Step) (
	[]misreadString, []yamldoc.Step, error,
) {
	if misreadsAsOther(entry.Key) {
		name, err := entry.Key.String()
		if err != nil {
			return nil, nil, err
		}

		found = append(found, misreadString{steps: slices.Clone(steps), key: name, isKey: true})
	}

	key, err := entry.Key.DetachedKey()
	if err != nil {
		return nil, nil, err
	}

	return found, append(slices.Clone(steps), yamldoc.KeyStep(key)), nil
}

// misreadsAsOther reports whether a node is a string to yamldoc and something
// else to the value parser.
func misreadsAsOther(node yamldoc.Node) bool {
	syntax, err := node.Syntax()
	if err != nil || syntax.Kind != yamldoc.KindScalar || syntax.Style != yamldoc.StylePlain || syntax.Tag != "" {
		return false
	}

	text, err := node.String()
	if err != nil || strings.Contains(text, "\n") {
		return false
	}

	var decoded map[string]any

	return yaml.Unmarshal([]byte("v: "+text), &decoded) != nil || decoded["v"] != any(text)
}
