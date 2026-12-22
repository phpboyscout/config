package config

import (
	"strings"

	"gitlab.com/phpboyscout/go/errors"

	"gitlab.com/phpboyscout/go/config/internal/keypath"
)

// ErrInvalidPattern is returned by [ValidatePattern], and when loading a
// source bounded by [Filtered] or [Constrained], for a malformed pattern.
var ErrInvalidPattern = errors.NewSentinel("config.invalid_pattern", "config: invalid key pattern")

// MatchPattern reports whether key, the path of a value rather than of a
// section, matches pattern by the rule [Allow], [Deny] and [Forbid] apply.
// caseSensitive is the mode of the Store the key belongs to.
//
// The filters never test a section's own path, so a match on one does not mean
// they hold back what is inside it. A malformed pattern is not reported here:
// check it with [ValidatePattern].
func MatchPattern(pattern, key string, caseSensitive bool) bool {
	keys := keyCaseOf(caseSensitive)

	return matchPattern(pattern, keys.split(key), keys)
}

// ValidatePattern returns an error wrapping [ErrInvalidPattern] when pattern is
// not dotted key segments in which * is a whole segment and ** is the last one.
func ValidatePattern(pattern string) error {
	segs := strings.Split(pattern, ".")

	for i, seg := range segs {
		switch {
		case keypath.IsBlank(seg):
			return errors.Wrapf(ErrInvalidPattern, "%q has a blank segment", pattern)
		case seg == "**" && i < len(segs)-1:
			return errors.Wrapf(ErrInvalidPattern, "%q has ** before its last segment", pattern)
		case seg != "*" && seg != "**" && strings.Contains(seg, "*"):
			return errors.Wrapf(ErrInvalidPattern, "%q has * inside %q, where it must be a whole segment", pattern, seg)
		}
	}

	return nil
}

func validatePatterns(lists ...[]string) error {
	for _, patterns := range lists {
		for _, pattern := range patterns {
			if err := ValidatePattern(pattern); err != nil {
				return err
			}
		}
	}

	return nil
}
