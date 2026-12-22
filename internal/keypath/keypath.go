// Package keypath holds the dotted-key rules the backends share.
package keypath

import (
	"slices"
	"strings"
)

// IsBlank reports whether a key segment has no text, which a layer is refused
// for holding (config.ErrEmptyKey).
func IsBlank(segment string) bool { return strings.TrimSpace(segment) == "" }

// HasBlankSegment reports whether a dotted key has a blank segment anywhere.
func HasBlankSegment(key string) bool {
	return slices.ContainsFunc(strings.Split(key, "."), IsBlank)
}

// Nest expands a dotted key into the nested map a layer is built from.
func Nest(key string, value any) map[string]any {
	segs := strings.Split(key, ".")

	current := value

	for i := len(segs) - 1; i > 0; i-- {
		current = map[string]any{segs[i]: current}
	}

	return map[string]any{segs[0]: current}
}
