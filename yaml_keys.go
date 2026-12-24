package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"gitlab.com/phpboyscout/go/yamldoc"
	yaml "go.yaml.in/yaml/v4"
)

const mergeKey = "<<"

// documentStep addresses one segment of a config path as the document spells it.
//
// yamldoc matches keys literally, so the caller's spelling would write a second key
// beside "Server:" or "8080:". A segment that matches nothing is a key being
// created, and takes the module's normalised form.
func documentStep(container yamldoc.Node, seg string, keys keyCase, top bool) (yamldoc.Step, error) {
	entries, err := container.Entries()
	if err != nil {
		return yamldoc.StringStep(seg), nil //nolint:nilerr // the edit itself reports what the container is
	}

	i := findEntry(entries, seg, keys, top)
	if i < 0 {
		return yamldoc.StringStep(seg), nil
	}

	key, err := entries[i].Key.DetachedKey()
	if err != nil {
		return yamldoc.Step{}, err
	}

	return yamldoc.KeyStep(key), nil
}

// findEntry returns the index of the entry a path segment names, or -1.
//
// The value parser decides what a key is called. yamldoc's reading comes second, for
// a key such as 2024-01-01, which the value parser takes for a time.
func findEntry(entries []yamldoc.Entry, seg string, keys keyCase, top bool) int {
	asText := func(entry yamldoc.Entry) bool {
		text, err := entry.Key.String()

		return err == nil && keys.key(text) == seg
	}

	if i := slices.IndexFunc(entries, func(entry yamldoc.Entry) bool {
		return asText(entry) && !misreadsAsOther(entry.Key)
	}); i >= 0 {
		return i
	}

	if i := slices.IndexFunc(entries, func(entry yamldoc.Entry) bool {
		name, ok := loadedName(entry.Key, top)

		return ok && keys.key(name) == seg
	}); i >= 0 {
		return i
	}

	return slices.IndexFunc(entries, asText)
}

// loadedName is what a loaded layer calls a key that may not be a string. The value
// parser names one at the top of a document by its text, and one beneath by its value.
func loadedName(key yamldoc.Node, top bool) (string, bool) {
	raw, err := key.Raw()
	if err != nil {
		return "", false
	}

	// Decoding every key of a large file is slow, and few can be anything but text.
	if text, err := key.String(); err == nil && !strings.ContainsAny(text[:min(1, len(text))], "0123456789+-.") {
		return "", false
	}

	src := []byte(string(raw) + ": 0")

	if top {
		var decoded map[string]any
		if err := yaml.Unmarshal(src, &decoded); err != nil || len(decoded) != 1 {
			return "", false
		}

		return slices.Collect(maps.Keys(decoded))[0], true
	}

	var decoded any
	if err := yaml.Unmarshal(src, &decoded); err != nil {
		return "", false
	}

	named, ok := asStringMap(decoded)
	if !ok || len(named) != 1 {
		return "", false
	}

	return slices.Collect(maps.Keys(named))[0], true
}

// refuseInherited refuses an edit at a path that isn't written in container but is
// readable there through a merge key, where the edit would hide or not remove it.
func refuseInherited(tx *yamldoc.Transaction, container yamldoc.Node, edit Edit, inherited []string) error {
	entries, err := container.Entries()
	if err != nil {
		return err
	}

	if !slices.ContainsFunc(entries, func(entry yamldoc.Entry) bool {
		raw, err := entry.Key.Raw()

		return err == nil && string(raw) == mergeKey
	}) {
		return nil
	}

	held, err := loadedAt(tx, edit.Document, inherited, keyCaseOf(edit.CaseSensitive))
	if err != nil || !held {
		return err
	}

	from := strings.Join(inherited, ".")

	if edit.Remove {
		return fmt.Errorf("%w: %s comes from a merge key (<<), so there is nothing here to remove; remove it where it's defined",
			ErrInvalidTarget, from)
	}

	return fmt.Errorf("%w: %s comes from a merge key (<<), and setting part of it here would hide the rest; "+
		"set %[2]s as a whole, or change it where it's defined", ErrInvalidTarget, from)
}

// loadedAt reports whether a path reads as anything in the document as edited so far.
func loadedAt(tx *yamldoc.Transaction, document int, segs []string, keys keyCase) (bool, error) {
	snapshot, err := tx.Snapshot()
	if err != nil {
		return false, err
	}

	src, err := snapshot.Bytes()
	if err != nil {
		return false, err
	}

	docs, err := YAMLCodec{}.Decode("", src)
	if err != nil || document >= len(docs) {
		return false, err
	}

	var node any = docs[document]

	for _, seg := range segs {
		values, _ := asStringMap(node)
		found := false

		for key, value := range values {
			if keys.key(key) == seg {
				node, found = value, true
			}
		}

		if !found {
			return false, nil
		}
	}

	return true, nil
}
