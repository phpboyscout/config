package config

import (
	"reflect"
	"slices"
)

// Section is the result of unmarshalling an optional configuration section.
type Section[T any] struct {
	Value  T
	Exists bool
}

// UnmarshalSection decodes the section at key into a T. Exists is false, with
// no error, when neither the section nor any of T's fields resolve under key.
//
// A Reader that does not implement [KeyCaseReporter] is probed for T's fields
// as folded, so a wrapper around a View from a [WithCaseSensitiveKeys] Store
// must forward CaseSensitiveKeys for the probe to match exactly.
func UnmarshalSection[T any](cfg Reader, key string) (Section[T], error) {
	var out T

	if cfg == nil {
		return Section[T]{}, nil
	}

	exists := cfg.SectionExists(key) || targetHasResolvedFields(cfg, key, reflect.TypeOf(out), readerKeyCase(cfg))
	if !exists {
		return Section[T]{}, nil
	}

	if err := cfg.UnmarshalKey(key, &out); err != nil {
		return Section[T]{}, err
	}

	return Section[T]{Value: out, Exists: true}, nil
}

// MustUnmarshalSection decodes key into T and panics if decoding fails.
func MustUnmarshalSection[T any](cfg Reader, key string) Section[T] {
	section, err := UnmarshalSection[T](cfg, key)
	if err != nil {
		panic(err)
	}

	return section
}

// targetHasResolvedFields reports whether anything of type typ is configured at
// prefix. walking holds the structs on the way here, so one that holds itself ends.
func targetHasResolvedFields(cfg Reader, prefix string, typ reflect.Type, keys keyCase, walking ...reflect.Type) bool {
	if typ == nil {
		return false
	}

	typ = deref(typ)

	if typ.Kind() != reflect.Struct {
		return cfg.IsSet(prefix)
	}

	if slices.Contains(walking, typ) {
		return false
	}

	walking = append(walking, typ)

	return slices.ContainsFunc(structFields(typ, keys), func(f structField) bool {
		return f.isResolved(cfg, prefix, keys, walking)
	})
}

// isResolved reports whether a field has a value under any key the decoder would
// read it from.
func (f structField) isResolved(cfg Reader, prefix string, keys keyCase, walking []reflect.Type) bool {
	if f.flattened {
		return targetHasResolvedFields(cfg, prefix, f.typ, keys, walking...)
	}

	return slices.ContainsFunc(f.names, func(name string) bool {
		key := joinPath(prefix, name)

		return cfg.IsSet(key) || targetHasResolvedFields(cfg, key, f.typ, keys, walking...)
	})
}
